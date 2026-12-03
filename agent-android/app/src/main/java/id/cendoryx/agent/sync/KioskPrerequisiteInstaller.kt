package id.cendoryx.agent.sync

import android.content.Context
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.Build
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.ApkDownloader
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.KioskPrerequisitePlanner
import id.cendoryx.agent.core.KioskPrerequisiteRelease
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.ParsedRules
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.store.AgentStore
import java.io.File
import java.security.MessageDigest

data class ArchiveInspectResult(
    val packageName: String,
    val versionCode: Long,
    val minSdk: Int?,
    val signingCertSha256List: List<String>,
)

data class PrerequisiteRunSummary(
    val shouldConverge: Boolean = false,
    val retryDelayMs: Long? = null,
    val installedAny: Boolean = false,
    val permanentFailure: String? = null,
)

/**
 * Kiosk Stage 3 Phases C & D executor: downloads, verifies pre-commit APK manifest/signing
 * certificate, silently installs via [PackageInstaller], validates post-install launchability,
 * and signals whether policy convergence and heartbeat refresh should run immediately.
 */
class KioskPrerequisiteInstaller(
    private val context: Context,
    private val store: AgentStore,
    private val appendOutboxEvent: (kind: String, payload: Map<String, Any?>, occurredAtMs: Long) -> Unit,
    private val downloader: ApkDownloader,
    private val installApk: (packageName: String, apk: File, expectedVersionCode: Long) -> ExecutionResult,
    private val inspectArchive: (File) -> ArchiveInspectResult? = { file -> defaultInspectArchive(context, file) },
    private val installedVersionProvider: (String) -> Long? = { pkg -> defaultInstalledVersion(context, pkg) },
    private val isLaunchableProvider: (String) -> Boolean = { pkg ->
        context.packageManager.getLaunchIntentForPackage(pkg) != null
    },
    private val nowMs: () -> Long = System::currentTimeMillis,
) {
    fun runIfWaiting(): PrerequisiteRunSummary {
        val applyResult = store.policyApplyResult() ?: return PrerequisiteRunSummary()
        val kioskOutcome = applyResult.outcomes.firstOrNull { it.rule == "kiosk" }
        if (kioskOutcome?.state != RuleApplyState.WAITING) {
            return PrerequisiteRunSummary()
        }
        val snapshotRaw = store.policySnapshot() ?: return PrerequisiteRunSummary()
        val snapshotObj = runCatching { Json.parseObject(snapshotRaw) }.getOrNull() ?: return PrerequisiteRunSummary()
        val snapshotVersion = (snapshotObj["version"] as? Long)
            ?: (snapshotObj["version"] as? Int)?.toLong()
            ?: return PrerequisiteRunSummary()
        if (snapshotVersion != applyResult.version) {
            return PrerequisiteRunSummary()
        }
        val rawRules = snapshotObj["rules"] as? Map<*, *> ?: return PrerequisiteRunSummary()
        val rulesMap = LinkedHashMap<String, Any?>(rawRules.size)
        for ((k, v) in rawRules) if (k is String) rulesMap[k] = v

        val parsed: ParsedRules = PolicyRules.parse(rulesMap)
        val kioskRule = parsed.rules.filterIsInstance<KioskRule>().firstOrNull()
            ?: return PrerequisiteRunSummary()
        if (kioskRule.prerequisites.isEmpty()) {
            return PrerequisiteRunSummary()
        }
        val blockedPackages = parsed.rules
            .filterIsInstance<id.cendoryx.agent.core.AppsRule>()
            .firstOrNull()?.blocked?.toSet() ?: emptySet()
        val hydrated = store.policyKioskPrerequisites()
        val installed = KioskCategoryMatcher.collect(context)

        val plan = KioskPrerequisitePlanner.plan(
            rule = kioskRule,
            blockedPackages = blockedPackages,
            manufacturer = Build.MANUFACTURER ?: "",
            model = Build.MODEL ?: "",
            installedApps = installed,
            agentPackage = context.packageName,
            hydratedPrerequisites = hydrated,
            attemptState = { relId -> store.prereqAttemptState(snapshotVersion, relId) },
        )

        return when (plan) {
            is KioskPrerequisitePlanner.Outcome.Satisfied ->
                PrerequisiteRunSummary(shouldConverge = true)
            is KioskPrerequisitePlanner.Outcome.Failed ->
                PrerequisiteRunSummary(shouldConverge = true, permanentFailure = plan.reason)
            is KioskPrerequisitePlanner.Outcome.Waiting ->
                processPending(snapshotVersion, plan.pending)
        }
    }

    private fun processPending(
        policyVersion: Long,
        pending: List<KioskPrerequisiteRelease>,
    ): PrerequisiteRunSummary {
        var installedAny = false
        var minRetryDelayMs: Long? = null
        var permanentFailure: String? = null
        val stagingDir = File(context.filesDir, STAGING_DIR)
        if (!stagingDir.exists()) stagingDir.mkdirs()

        for (prereq in pending) {
            val now = nowMs()
            if (!prereq.approved) {
                val reason = "prereq_release_revoked"
                store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                permanentFailure = reason
                break
            }
            val currentRec = store.prereqAttemptState(policyVersion, prereq.releaseId)
            if (!KioskPrerequisitePlanner.isDueForRetry(currentRec, now)) {
                val delay = KioskPrerequisitePlanner.remainingBackoffMs(currentRec, now)
                if (delay > 0L) {
                    minRetryDelayMs = minRetryDelayMs?.let { minOf(it, delay) } ?: delay
                }
                continue
            }

            if (!isValidAgentApkUrl(prereq.url)) {
                val reason = "invalid prerequisite url"
                store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                permanentFailure = reason
                break
            }
            if (prereq.sizeBytes <= 0L || prereq.sha256.length != 64 || prereq.signingCertSha256.length != 64) {
                val reason = "incomplete prerequisite integrity metadata"
                store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                permanentFailure = reason
                break
            }

            val dest = File(stagingDir, "${prereq.releaseId}.apk")
            if (dest.exists()) dest.delete()
            try {
                val action = CommandAction.InstallApp(
                    releaseId = prereq.releaseId,
                    packageName = prereq.packageName,
                    versionCode = prereq.versionCode,
                    sha256 = prereq.sha256,
                    sizeBytes = prereq.sizeBytes,
                    url = prereq.url,
                )
                when (val dl = downloader.download(action, dest)) {
                    is AgentResponse.Success -> {
                        if (!dest.exists() || dest.length() != prereq.sizeBytes) {
                            val reason = "downloaded apk size mismatch"
                            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                            emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                            permanentFailure = reason
                            break
                        }
                    }
                    is AgentResponse.Rejected -> {
                        val msg = dl.reason.ifBlank { "download rejected (HTTP ${dl.status})" }
                        val perm = isPermanentDownloadRejection(dl.status, msg)
                        if (perm) {
                            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, msg)
                            emitEvent(EVENT_FAILED, policyVersion, prereq, msg)
                            permanentFailure = msg
                            break
                        } else {
                            val nextDelay = recordTransientFailure(policyVersion, prereq, now, msg)
                            if (nextDelay < 0L) {
                                permanentFailure = msg
                                break
                            }
                            minRetryDelayMs = minRetryDelayMs?.let { minOf(it, nextDelay) } ?: nextDelay
                            continue
                        }
                    }
                    is AgentResponse.Unauthorized -> {
                        val reason = "download unauthorized (HTTP ${dl.status})"
                        val nextDelay = recordTransientFailure(policyVersion, prereq, now, reason)
                        if (nextDelay < 0L) {
                            permanentFailure = reason
                            break
                        }
                        minRetryDelayMs = minRetryDelayMs?.let { minOf(it, nextDelay) } ?: nextDelay
                        continue
                    }
                    is AgentResponse.Retryable -> {
                        val reason = dl.reason.ifBlank { "download retryable (HTTP ${dl.status})" }
                        val nextDelay = recordTransientFailure(policyVersion, prereq, now, reason)
                        if (nextDelay < 0L) {
                            permanentFailure = reason
                            break
                        }
                        minRetryDelayMs = minRetryDelayMs?.let { minOf(it, nextDelay) } ?: nextDelay
                        continue
                    }
                }

                // Pre-commit archive inspection (manifest + signing cert + minSdk)
                val preCommitError = verifyArchivePreCommit(dest, prereq)
                if (preCommitError != null) {
                    store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, preCommitError)
                    emitEvent(EVENT_FAILED, policyVersion, prereq, preCommitError)
                    permanentFailure = preCommitError
                    break
                }

                // Commit install via Device Owner PackageInstaller session
                when (val exec = installApk(prereq.packageName, dest, prereq.versionCode)) {
                    is ExecutionResult.Succeeded -> {
                        val installedVer = installedVersionProvider(prereq.packageName)
                        if (installedVer == null || installedVer < prereq.versionCode) {
                            val reason = "post-install version mismatch"
                            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                            emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                            permanentFailure = reason
                            break
                        }
                        if (!isLaunchableProvider(prereq.packageName)) {
                            val reason = "installed package is not launchable"
                            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
                            emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
                            permanentFailure = reason
                            break
                        }
                        emitEvent(EVENT_INSTALLED, policyVersion, prereq, null)
                        installedAny = true
                    }
                    is ExecutionResult.Failed -> {
                        if (isPermanentInstallFailure(exec.reason)) {
                            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, exec.reason)
                            emitEvent(EVENT_FAILED, policyVersion, prereq, exec.reason)
                            permanentFailure = exec.reason
                            break
                        }
                        val nextDelay = recordTransientFailure(policyVersion, prereq, now, exec.reason)
                        if (nextDelay < 0L) {
                            permanentFailure = exec.reason
                            break
                        }
                        minRetryDelayMs = minRetryDelayMs?.let { minOf(it, nextDelay) } ?: nextDelay
                    }
                }
            } finally {
                dest.delete()
            }
        }

        val shouldConverge = installedAny || permanentFailure != null
        return PrerequisiteRunSummary(
            shouldConverge = shouldConverge,
            retryDelayMs = minRetryDelayMs,
            installedAny = installedAny,
            permanentFailure = permanentFailure,
        )
    }

    private fun verifyArchivePreCommit(
        apkFile: File,
        prereq: KioskPrerequisiteRelease,
    ): String? {
        val info = inspectArchive(apkFile) ?: return "invalid apk archive"
        if (info.packageName != prereq.packageName) {
            return "apk package mismatch (${info.packageName})"
        }
        if (info.versionCode != prereq.versionCode) {
            return "apk version mismatch (${info.versionCode})"
        }
        val archiveMinSdk = info.minSdk
        if (archiveMinSdk != null && archiveMinSdk > Build.VERSION.SDK_INT) {
            return "incompatible_sdk: requires API $archiveMinSdk"
        }
        val expectedCert = prereq.signingCertSha256.lowercase()
        if (info.signingCertSha256List.none { it.equals(expectedCert, ignoreCase = true) }) {
            return "signing certificate mismatch"
        }
        return null
    }

    /** Records one transient failure; returns next backoff ms or `-1L` when retry cap was hit. */
    private fun recordTransientFailure(
        policyVersion: Long,
        prereq: KioskPrerequisiteRelease,
        now: Long,
        reason: String,
    ): Long {
        val prevAttempts = store.prereqAttemptState(policyVersion, prereq.releaseId)?.attempts ?: 0
        val nextAttempts = prevAttempts + 1
        return if (nextAttempts >= KioskPrerequisitePlanner.MAX_ATTEMPTS) {
            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, reason)
            emitEvent(EVENT_FAILED, policyVersion, prereq, reason)
            -1L
        } else {
            store.recordPrereqAttempt(policyVersion, prereq.releaseId, now, permanentFailure = null)
            KioskPrerequisitePlanner.backoffMsForNextAttempt(nextAttempts)
        }
    }

    private fun emitEvent(
        kind: String,
        policyVersion: Long,
        prereq: KioskPrerequisiteRelease,
        reason: String?,
    ) {
        val payload = linkedMapOf<String, Any?>(
            "policy_version" to policyVersion,
            "release_id" to prereq.releaseId,
            "package" to prereq.packageName,
        )
        if (!reason.isNullOrBlank()) {
            payload["reason"] = reason.take(200)
        }
        runCatching { appendOutboxEvent(kind, payload, nowMs()) }
    }

    companion object {
        const val EVENT_INSTALLED = "kiosk_prereq_installed"
        const val EVENT_FAILED = "kiosk_prereq_failed"
        private const val STAGING_DIR = "kiosk-prereq"
        private val AGENT_APK_URL_REGEX = Regex("^/v1/agent/apps/[0-9a-fA-F-]+/apk$")

        private val PERMANENT_INSTALL_MARKERS = listOf(
            "INSTALL_FAILED_UPDATE_INCOMPATIBLE",
            "INSTALL_FAILED_OLDER_SDK",
            "INSTALL_FAILED_NO_MATCHING_ABIS",
            "INSTALL_FAILED_VERSION_DOWNGRADE",
            "INSTALL_FAILED_INVALID_APK",
            "INSTALL_PARSE_FAILED_",
            "INSTALL_FAILED_MISSING_SPLIT",
            "INSTALL_FAILED_CONFLICTING_PROVIDER",
            "INSTALL_FAILED_PERMISSION_MODEL_DOWNGRADE",
            "installer rejected",
        )

        fun isValidAgentApkUrl(url: String): Boolean = AGENT_APK_URL_REGEX.matches(url.trim())

        fun isPermanentInstallFailure(reason: String): Boolean =
            PERMANENT_INSTALL_MARKERS.any { marker -> reason.contains(marker, ignoreCase = true) }

        fun isPermanentDownloadRejection(status: Int, reason: String): Boolean {
            if (status in listOf(403, 404, 410, 422)) return true
            return reason.contains("hash mismatch", ignoreCase = true) ||
                reason.contains("empty apk", ignoreCase = true)
        }

        private fun defaultInspectArchive(context: Context, file: File): ArchiveInspectResult? {
            val pm = context.packageManager
            val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                PackageManager.GET_SIGNING_CERTIFICATES
            } else {
                @Suppress("DEPRECATION")
                PackageManager.GET_SIGNATURES
            }
            @Suppress("DEPRECATION")
            val pkgInfo: PackageInfo = pm.getPackageArchiveInfo(file.absolutePath, flags) ?: return null
            val pkg = pkgInfo.packageName?.trim()?.takeIf { it.isNotEmpty() } ?: return null
            val verCode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                pkgInfo.longVersionCode
            } else {
                @Suppress("DEPRECATION")
                pkgInfo.versionCode.toLong()
            }
            val minSdk = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                pkgInfo.applicationInfo?.minSdkVersion?.takeIf { it > 0 }
            } else {
                null
            }
            val certs = extractCertDigests(pkgInfo)
            return ArchiveInspectResult(
                packageName = pkg,
                versionCode = verCode,
                minSdk = minSdk,
                signingCertSha256List = certs,
            )
        }

        private fun extractCertDigests(pkgInfo: PackageInfo): List<String> {
            val signatures = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                val info = pkgInfo.signingInfo
                val modern = if (info != null) {
                    if (info.hasMultipleSigners()) info.apkContentsSigners else info.signingCertificateHistory
                } else null
                @Suppress("DEPRECATION")
                modern ?: pkgInfo.signatures
            } else {
                @Suppress("DEPRECATION")
                pkgInfo.signatures
            } ?: return emptyList()

            return signatures.map { sig ->
                val digest = MessageDigest.getInstance("SHA-256").digest(sig.toByteArray())
                digest.joinToString("") { "%02x".format(it) }
            }
        }

        private fun defaultInstalledVersion(context: Context, packageName: String): Long? = try {
            @Suppress("DEPRECATION")
            val info = context.packageManager.getPackageInfo(packageName, 0)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) info.longVersionCode
            else @Suppress("DEPRECATION") info.versionCode.toLong()
        } catch (_: PackageManager.NameNotFoundException) {
            null
        }
    }
}
