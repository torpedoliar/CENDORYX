package id.cendoryx.agent.sync

import android.app.Application
import android.os.Build
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.ApkDownloader
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.KioskPrerequisiteRelease
import id.cendoryx.agent.core.PolicyApplyResult
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.RuleOutcome
import id.cendoryx.agent.store.AgentStore
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class KioskPrerequisiteInstallerTest {

    private lateinit var app: Application
    private lateinit var store: AgentStore
    private val releaseId = "11111111-1111-4111-8111-111111111111"
    private val certSha = "b".repeat(64)
    private val apkSha = "a".repeat(64)

    @Before fun setUp() {
        app = RuntimeEnvironment.getApplication()
        store = AgentStore(app)
    }

    private fun seedWaitingPolicy(
        url: String = "/v1/agent/apps/$releaseId/apk",
        approved: Boolean = true,
        minSdk: Int = 26,
        sizeBytes: Long = 16L,
    ) {
        val rel = KioskPrerequisiteRelease(
            releaseId = releaseId,
            forType = "package",
            packageName = "com.sli.qc",
            category = "",
            versionCode = 42L,
            sha256 = apkSha,
            sizeBytes = sizeBytes,
            signingCertSha256 = certSha,
            minSdk = minSdk,
            url = url,
            approved = approved,
        )
        val pol = PublishedAgentPolicy(
            policyId = "pol-1",
            version = 10L,
            publishedAt = "2026-12-03T00:00:00Z",
            rules = mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                    "prerequisites" to listOf(
                        mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to releaseId),
                    ),
                ),
            ),
            kioskPrerequisites = listOf(rel),
        )
        assertTrue(store.savePolicy(pol))
        assertTrue(
            store.savePolicyApply(
                PolicyApplyResult(10L, listOf(RuleOutcome("kiosk", RuleApplyState.WAITING, "waiting_prereq: com.sli.qc (attempt 1/3)"))),
            ),
        )
    }

    @Test fun rejectsExternalUrlPermanentlyWithoutDownloading() {
        seedWaitingPolicy(url = "https://evil.example/evil.apk")
        var downloaded = false
        val events = mutableListOf<Triple<String, Map<String, Any?>, Long>>()
        val installer = KioskPrerequisiteInstaller(
            context = app,
            store = store,
            appendOutboxEvent = { kind, payload, at -> events.add(Triple(kind, payload, at)) },
            downloader = ApkDownloader { _, _ ->
                downloaded = true
                AgentResponse.Success(Unit)
            },
            installApk = { _, _, _ -> ExecutionResult.Succeeded },
            nowMs = { 100_000L },
        )
        val summary = installer.runIfWaiting()
        assertFalse(downloaded)
        assertTrue(summary.shouldConverge)
        assertNotNull(summary.permanentFailure)
        assertEquals(KioskPrerequisiteInstaller.EVENT_FAILED, events.single().first)
    }

    @Test fun signingCertMismatchMarksPermanentAndCleansStagingFile() {
        seedWaitingPolicy(sizeBytes = 12L)
        val events = mutableListOf<String>()
        var stagedFile: File? = null
        var installCalled = false
        val installer = KioskPrerequisiteInstaller(
            context = app,
            store = store,
            appendOutboxEvent = { kind, _, _ -> events.add(kind) },
            downloader = ApkDownloader { _, dest ->
                stagedFile = dest
                dest.writeBytes(ByteArray(12))
                AgentResponse.Success(Unit)
            },
            installApk = { _, _, _ ->
                installCalled = true
                ExecutionResult.Succeeded
            },
            inspectArchive = {
                ArchiveInspectResult(
                    packageName = "com.sli.qc",
                    versionCode = 42L,
                    minSdk = 26,
                    signingCertSha256List = listOf("f".repeat(64)),
                )
            },
            nowMs = { 200_000L },
        )
        val summary = installer.runIfWaiting()
        assertFalse(installCalled)
        assertTrue(summary.shouldConverge)
        assertTrue(summary.permanentFailure!!.contains("signing certificate mismatch"))
        assertFalse(stagedFile!!.exists())
        assertEquals(listOf(KioskPrerequisiteInstaller.EVENT_FAILED), events)
        assertNotNull(store.prereqAttemptState(10L, releaseId)?.permanentFailure)
    }

    @Test fun permanentInstallErrorMarksPermanentImmediatelyWithoutRetries() {
        seedWaitingPolicy(sizeBytes = 8L)
        val events = mutableListOf<String>()
        val installer = KioskPrerequisiteInstaller(
            context = app,
            store = store,
            appendOutboxEvent = { kind, _, _ -> events.add(kind) },
            downloader = ApkDownloader { _, dest ->
                dest.writeBytes(ByteArray(8))
                AgentResponse.Success(Unit)
            },
            installApk = { _, _, _ ->
                ExecutionResult.Failed("install failed: INSTALL_FAILED_UPDATE_INCOMPATIBLE")
            },
            inspectArchive = {
                ArchiveInspectResult("com.sli.qc", 42L, 26, listOf(certSha))
            },
            nowMs = { 300_000L },
        )
        val summary = installer.runIfWaiting()
        assertTrue(summary.shouldConverge)
        assertTrue(summary.permanentFailure!!.contains("INSTALL_FAILED_UPDATE_INCOMPATIBLE"))
        val state = store.prereqAttemptState(10L, releaseId)
        assertEquals(1, state?.attempts)
        assertNotNull(state?.permanentFailure)
        assertEquals(listOf(KioskPrerequisiteInstaller.EVENT_FAILED), events)
    }

    @Test fun transientNetworkFailuresEnforceBackoffAndCapAtThreeAttempts() {
        seedWaitingPolicy(sizeBytes = 8L)
        var clock = 1_000_000L
        var downloads = 0
        val events = mutableListOf<String>()
        val installer = KioskPrerequisiteInstaller(
            context = app,
            store = store,
            appendOutboxEvent = { kind, _, _ -> events.add(kind) },
            downloader = ApkDownloader { _, _ ->
                downloads++
                AgentResponse.Retryable(503, "network drop")
            },
            installApk = { _, _, _ -> ExecutionResult.Succeeded },
            nowMs = { clock },
        )

        // Attempt 1 fails transiently -> 5 minute backoff scheduled, not permanent yet.
        val s1 = installer.runIfWaiting()
        assertFalse(s1.shouldConverge)
        assertNull(s1.permanentFailure)
        assertEquals(5L * 60_000L, s1.retryDelayMs)
        assertEquals(1, downloads)
        assertTrue(events.isEmpty())

        // Calling again 1 minute later respects backoff and does NOT hit network.
        clock += 60_000L
        val deferred = installer.runIfWaiting()
        assertEquals(1, downloads)
        assertEquals(4L * 60_000L, deferred.retryDelayMs)

        // Attempt 2 at +5m -> 15 minute backoff.
        clock += 4L * 60_000L
        val s2 = installer.runIfWaiting()
        assertFalse(s2.shouldConverge)
        assertEquals(2, downloads)
        assertEquals(15L * 60_000L, s2.retryDelayMs)

        // Attempt 3 at +15m -> permanent failure after 3rd attempt.
        clock += 15L * 60_000L
        val s3 = installer.runIfWaiting()
        assertTrue(s3.shouldConverge)
        assertNotNull(s3.permanentFailure)
        assertEquals(3, downloads)
        assertEquals(listOf(KioskPrerequisiteInstaller.EVENT_FAILED), events)
    }

    @Test fun happyPathInstallsVerifiesLaunchableAndEmitsInstalledEvent() {
        seedWaitingPolicy(sizeBytes = 10L)
        val events = mutableListOf<Pair<String, Map<String, Any?>>>()
        var stagedFile: File? = null
        val installer = KioskPrerequisiteInstaller(
            context = app,
            store = store,
            appendOutboxEvent = { kind, payload, _ -> events.add(kind to payload) },
            downloader = ApkDownloader { _, dest ->
                stagedFile = dest
                dest.writeBytes(ByteArray(10))
                AgentResponse.Success(Unit)
            },
            installApk = { pkg, _, ver ->
                assertEquals("com.sli.qc", pkg)
                assertEquals(42L, ver)
                ExecutionResult.Succeeded
            },
            inspectArchive = {
                ArchiveInspectResult("com.sli.qc", 42L, minSdk = Build.VERSION.SDK_INT, signingCertSha256List = listOf(certSha))
            },
            installedVersionProvider = { 42L },
            isLaunchableProvider = { true },
            nowMs = { 500_000L },
        )
        val summary = installer.runIfWaiting()
        assertTrue(summary.shouldConverge)
        assertTrue(summary.installedAny)
        assertNull(summary.permanentFailure)
        assertFalse(stagedFile!!.exists())
        assertEquals(KioskPrerequisiteInstaller.EVENT_INSTALLED, events.single().first)
        assertEquals("com.sli.qc", events.single().second["package"])
        assertEquals(releaseId, events.single().second["release_id"])
    }
}
