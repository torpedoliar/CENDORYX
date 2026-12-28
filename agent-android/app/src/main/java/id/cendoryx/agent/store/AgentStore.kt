package id.cendoryx.agent.store

import android.content.Context
import id.cendoryx.agent.core.AckLedger
import id.cendoryx.agent.core.AckOutcome
import id.cendoryx.agent.core.AgentCommand
import id.cendoryx.agent.core.AgentCredential
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.PolicyApplyResult
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.AgentState
import id.cendoryx.agent.core.AgentStateMachine
import id.cendoryx.agent.core.DeviceKey
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.KeyAliases
import id.cendoryx.agent.core.KioskPrerequisiteRelease
import id.cendoryx.agent.core.PrereqAttemptRecord
import id.cendoryx.agent.core.WipeIntent
import id.cendoryx.agent.core.WipeIntentState
import id.cendoryx.agent.core.WipeIntentStore

/** Result of the most recent sync, shown on the status screen and never containing secrets. */
data class RunInfo(val outcome: String, val detail: String?, val atEpochMs: Long)

/**
 * The agent's persistent memory. Two kinds of data, two places:
 *  - non-secret bookkeeping (server URL, phase, device/tenant ids, ack ids,
 *    last run) in app-private SharedPreferences;
 *  - the enrollment token and the device credential in [SecureStore] (Keystore AES-GCM).
 *
 * Nothing here is ever logged. `allowBackup=false` + `data_extraction_rules` keep both files
 * out of backups and device-to-device transfer.
 */
class AgentStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val secure = SecureStore(context)

    // ---- provisioning ----------------------------------------------------------------

    /**
     * Applies QR material. A live credential is kept when the server did not change, so a
     * second provisioning pass (Android 10+ can deliver both the broadcast and the activity)
     * cannot strand an enrolled device behind an already-spent token.
     *
     * @return true when an existing credential was kept, false when the agent must enroll.
     */
    @Synchronized
    fun applyConfig(config: EnrollmentConfig): Boolean {
        val sameServer = prefs.getString(KEY_SERVER, null) == config.serverUrl
        prefs.edit().putString(KEY_SERVER, config.serverUrl).remove(KEY_CONFIG_ERROR).apply()
        // Pins are public key anchors, not secrets; the newest QR always wins so a
        // pre-rotated spare anchor can be pushed by re-provisioning (ADR 0032 §4).
        prefs.edit().putString(KEY_SERVER_PINS, Json.encode(config.pins)).apply()
        val current = state()
        val keep = sameServer && current.phase == AgentPhase.ENROLLED && current.credential != null
        if (keep) {
            // The device is enrolled: a fresh one-time token is not needed and keeping it
            // would leave an unused secret on disk.
            secure.remove(KEY_TOKEN)
        } else {
            secure.put(KEY_TOKEN, config.token)
            secure.remove(KEY_CREDENTIAL)
            prefs.edit()
                .remove(KEY_DEVICE_ID)
                .remove(KEY_TENANT_ID)
                .remove(KEY_GROUP_ID)
                .remove(KEY_CREDENTIAL_EXPIRES_AT)
                .remove(KEY_PENDING_WIPE_ID)
                .remove(KEY_PENDING_WIPE_DEVICE)
                .remove(KEY_PENDING_WIPE_AT)
                .remove(KEY_PENDING_WIPE_EXPIRES_AT)
                .remove(KEY_PENDING_WIPE_STATE)
                .remove(KEY_PENDING_WIPE_REASON)
                .remove(KEY_CLIENT_CERT)
                .remove(KEY_CLIENT_CERT_EXPIRES)
                .remove(KEY_FORCE_RENEW)
                .remove(KEY_DOORBELL_CURSOR)
                .remove(KEY_INVENTORY_HASH)
                .remove(KEY_INVENTORY_AT)
                .remove(KEY_SHIFT_EMPLOYEE)
                .remove(KEY_SHIFT_EVENT)
                .remove(KEY_SHIFT_SYNC_STATE)
                .remove(KEY_SHIFT_REJECT_REASON)
                .remove(KEY_DEVICE_MODE)
                .remove(KEY_DEVICE_KEY_ALIAS)
                .remove(KEY_KIOSK_PREREQ_STATE)
                .remove(KEY_ACK_PENDING)
                .remove(KEY_ACK_SELF_UPDATES)
                .remove(KEY_DEVICE_RELEASED)
                .apply()
            saveState(AgentStateMachine.Initial)
        }
        return keep
    }

    fun serverUrl(): String? = prefs.getString(KEY_SERVER, null)?.takeIf { it.isNotBlank() }

    /** PEM client certificate the server issued at enrollment, or null before issuing. */
    fun clientCertificate(): String? = prefs.getString(KEY_CLIENT_CERT, null)?.takeIf { it.isNotBlank() }

    fun clientCertificateExpiresAtEpochMs(): Long? =
        prefs.getLong(KEY_CLIENT_CERT_EXPIRES, 0L).takeIf { it > 0L }

    /** The mTLS client certificate is a public credential; store it and its expiry. */
    @Synchronized
    fun saveDeviceCertificate(certPEM: String?, expiresAtEpochMs: Long?) {
        val ed = prefs.edit()
        if (certPEM.isNullOrBlank()) {
            ed.remove(KEY_CLIENT_CERT).remove(KEY_CLIENT_CERT_EXPIRES)
        } else {
            ed.putString(KEY_CLIENT_CERT, certPEM)
            if (expiresAtEpochMs != null && expiresAtEpochMs > 0) ed.putLong(KEY_CLIENT_CERT_EXPIRES, expiresAtEpochMs)
            else ed.remove(KEY_CLIENT_CERT_EXPIRES)
        }
        ed.apply()
    }

    /**
     * Debug-only seam: ask the next sync pass to rekey even though the certificate is not
     * near expiry. Only the debug broadcast receiver sets it; release builds never do.
     */
    fun requestForcedRenewal() {
        prefs.edit().putBoolean(KEY_FORCE_RENEW, true).apply()
    }

    /** Reads and clears the forced-renewal request; true exactly once. */
    @Synchronized
    fun consumeForcedRenewal(): Boolean {
        if (!prefs.getBoolean(KEY_FORCE_RENEW, false)) return false
        prefs.edit().putBoolean(KEY_FORCE_RENEW, false).apply()
        return true
    }

    // ---- doorbell long-poll state (agent-v1 §5) --------------------------------------

    fun doorbellHoldSeconds(): Int = prefs.getInt(KEY_DOORBELL_HOLD, 0).takeIf { it > 0 } ?: 60
    fun doorbellLastGoodSeconds(): Int = prefs.getInt(KEY_DOORBELL_LAST_GOOD, 0).takeIf { it > 0 } ?: 60
    fun doorbellLockedUntil(): Long = prefs.getLong(KEY_DOORBELL_LOCKED_UNTIL, 0L)
    fun doorbellCursor(): String? = prefs.getString(KEY_DOORBELL_CURSOR, null)?.takeIf { it.isNotBlank() }

    // ---- shift custody (ADR 0009) -----------------------------------------------------

    /**
     * The device group's custody mode as the last heartbeat reported it (ADR 0009): named
     * Check In is offered only on shared_login. Null until a heartbeat names it — the
     * operator screen stays closed until then.
     */
    fun deviceMode(): String? = prefs.getString(KEY_DEVICE_MODE, null)?.takeIf { it.isNotBlank() }

    @Synchronized
    fun saveDeviceMode(mode: String?) {
        val normalized = mode?.takeIf { it.isNotBlank() }
        val previous = prefs.getString(KEY_DEVICE_MODE, null)?.takeIf { it.isNotBlank() }
        val ed = prefs.edit()
        if (normalized == null) ed.remove(KEY_DEVICE_MODE) else ed.putString(KEY_DEVICE_MODE, normalized)
        if (previous != normalized || normalized != "shared_login") ed.remove(KEY_SHIFT_REJECT_REASON)
        ed.apply()
    }

    /** The login event id is what a later logout must reference. */
    fun activeShift(): Pair<String, String>? {
        val employee = prefs.getString(KEY_SHIFT_EMPLOYEE, null)?.takeIf { it.isNotBlank() } ?: return null
        val eventId = prefs.getString(KEY_SHIFT_EVENT, null)?.takeIf { it.isNotBlank() } ?: return null
        return employee to eventId
    }

    /**
     * Durable (synchronous) shift marker: the login's client_event_id is what a later
     * logout must reference, so it must be on disk before the outbox append that follows.
     * Returns whether the commit actually landed; false means the shift is NOT durably
     * checked in and the caller must treat the login as failed.
     */
    fun saveActiveShift(employeeId: String, loginEventId: String): Boolean =
        prefs.edit()
            .putString(KEY_SHIFT_EMPLOYEE, employeeId)
            .putString(KEY_SHIFT_EVENT, loginEventId)
            .putString(KEY_SHIFT_SYNC_STATE, SHIFT_STATE_QUEUED)
            .remove(KEY_SHIFT_REJECT_REASON)
            .commit()

    /** Durable removal: a queued logout must not leave a half-cleared marker on crash. */
    fun clearActiveShift() {
        prefs.edit()
            .remove(KEY_SHIFT_EMPLOYEE)
            .remove(KEY_SHIFT_EVENT)
            .remove(KEY_SHIFT_SYNC_STATE)
            .remove(KEY_SHIFT_REJECT_REASON)
            .commit()
    }

    /** Server confirmed the active check-in (ACCEPTED or DUPLICATE). */
    fun saveShiftAccepted(): Boolean = prefs.edit()
        .putString(KEY_SHIFT_SYNC_STATE, SHIFT_STATE_ACCEPTED)
        .remove(KEY_SHIFT_REJECT_REASON)
        .commit()

    /** Server rejected the active check-in: clear the active marker and keep the reason for UI. */
    fun saveShiftRejected(reason: String?): Boolean = prefs.edit()
        .remove(KEY_SHIFT_EMPLOYEE)
        .remove(KEY_SHIFT_EVENT)
        .remove(KEY_SHIFT_SYNC_STATE)
        .putString(KEY_SHIFT_REJECT_REASON, reason?.takeIf { it.isNotBlank() } ?: "rejected")
        .commit()

    fun shiftSyncState(): String = prefs.getString(KEY_SHIFT_SYNC_STATE, SHIFT_STATE_QUEUED) ?: SHIFT_STATE_QUEUED

    fun shiftRejectReason(): String? = prefs.getString(KEY_SHIFT_REJECT_REASON, null)?.takeIf { it.isNotBlank() }

    fun registerChangeListener(listener: android.content.SharedPreferences.OnSharedPreferenceChangeListener) {
        prefs.registerOnSharedPreferenceChangeListener(listener)
    }

    fun unregisterChangeListener(listener: android.content.SharedPreferences.OnSharedPreferenceChangeListener) {
        prefs.unregisterOnSharedPreferenceChangeListener(listener)
    }

    // ---- application inventory (roadmap Fase 1) --------------------------------------

    fun inventoryReportedAt(): Long? = prefs.getLong(KEY_INVENTORY_AT, 0L).takeIf { it > 0L }
    fun inventoryHash(): String? = prefs.getString(KEY_INVENTORY_HASH, null)?.takeIf { it.isNotBlank() }

    fun saveInventoryReport(hash: String, atEpochMs: Long) {
        prefs.edit().putString(KEY_INVENTORY_HASH, hash).putLong(KEY_INVENTORY_AT, atEpochMs).apply()
    }

    /** Persists one round of the adaptive hold: the next hold, its last-good value and any revert lock. */
    @Synchronized
    fun saveDoorbell(holdSeconds: Int, lastGoodSeconds: Int, lockedUntilEpochMs: Long) {
        prefs.edit()
            .putInt(KEY_DOORBELL_HOLD, holdSeconds)
            .putInt(KEY_DOORBELL_LAST_GOOD, lastGoodSeconds)
            .putLong(KEY_DOORBELL_LOCKED_UNTIL, lockedUntilEpochMs)
            .apply()
    }

    fun saveDoorbellCursor(cursor: String) {
        prefs.edit().putString(KEY_DOORBELL_CURSOR, cursor).apply()
    }

    /** Pinned SPKI anchors for the agent transport (base64 SHA-256); empty for dev http. */
    fun serverPins(): List<String> = try {
        (Json.parse(prefs.getString(KEY_SERVER_PINS, null) ?: "[]") as? List<*>)
            ?.mapNotNull { it as? String }
            ?: emptyList()
    } catch (e: JsonException) {
        emptyList()
    }

    /** Server + token, only while a token still exists. */
    fun config(): EnrollmentConfig? {
        val server = serverUrl() ?: return null
        val token = enrollmentToken() ?: return null
        return EnrollmentConfig(server, token)
    }

    fun saveConfigError(code: String) {
        prefs.edit().putString(KEY_CONFIG_ERROR, code).apply()
    }

    fun configError(): String? = prefs.getString(KEY_CONFIG_ERROR, null)

    fun enrollmentToken(): String? = secure.get(KEY_TOKEN)

    fun clearEnrollmentToken() = secure.remove(KEY_TOKEN)

    // ---- enrollment state ------------------------------------------------------------

    @Synchronized
    fun state(): AgentState {
        val phase = runCatching { AgentPhase.valueOf(prefs.getString(KEY_PHASE, null) ?: AgentPhase.UNENROLLED.name) }
            .getOrDefault(AgentPhase.UNENROLLED)
        val credential = readCredential()
        return AgentStateMachine.normalize(
            AgentState(phase, credential, prefs.getString(KEY_LAST_ERROR, null)),
        )
    }

    @Synchronized
    fun saveState(state: AgentState) {
        // Capture released marker BEFORE clearing KEY_POLICY_APPLY: only when the last applied
        // policy is the empty sentinel AND fully applied (not partial/failed). On subsequent 401
        // writes after KEY_POLICY_APPLY is already wiped, keep the marker until phase changes.
        val lastApply = policyApplyResult()
        val released = when {
            state.phase != AgentPhase.REENROLL_REQUIRED -> false
            lastApply != null -> lastApply.version == NO_POLICY_VERSION && lastApply.level() == "applied"
            else -> prefs.getBoolean(KEY_DEVICE_RELEASED, false)
        }
        val editor = prefs.edit()
            .putString(KEY_PHASE, state.phase.name)
        if (released) editor.putBoolean(KEY_DEVICE_RELEASED, true) else editor.remove(KEY_DEVICE_RELEASED)
        if (state.lastError == null) editor.remove(KEY_LAST_ERROR) else editor.putString(KEY_LAST_ERROR, state.lastError)
        val credential = state.credential
        if (credential == null) {
            secure.remove(KEY_CREDENTIAL)
            editor
                .remove(KEY_DEVICE_ID)
                .remove(KEY_TENANT_ID)
                .remove(KEY_GROUP_ID)
                .remove(KEY_CREDENTIAL_EXPIRES_AT)
                .remove(KEY_POLICY_VERSION_SEEN)
                .remove(KEY_POLICY_SNAPSHOT)
                .remove(KEY_POLICY_APPLY)
                .remove(KEY_APPLIED_POLICY_VERSION)
                .remove(KEY_CLIENT_CERT)
                .remove(KEY_CLIENT_CERT_EXPIRES)
                .remove(KEY_FORCE_RENEW)
                .remove(KEY_DOORBELL_CURSOR)
                .remove(KEY_INVENTORY_HASH)
                .remove(KEY_INVENTORY_AT)
                .remove(KEY_SHIFT_EMPLOYEE)
                .remove(KEY_SHIFT_EVENT)
                .remove(KEY_SHIFT_SYNC_STATE)
                .remove(KEY_SHIFT_REJECT_REASON)
                .remove(KEY_DEVICE_MODE)
                .remove(KEY_DEVICE_KEY_ALIAS)
                .remove(KEY_KIOSK_PREREQ_STATE)
                .remove(KEY_ACK_PENDING)
                .remove(KEY_ACK_SELF_UPDATES)
        } else {
            writeCredential(credential)
        }
        editor.commit()
    }

    /** True after the server revoked credentials on a device whose last policy was empty and applied. */
    fun isDeviceReleased(): Boolean = prefs.getBoolean(KEY_DEVICE_RELEASED, false)

    fun deviceId(): String? = prefs.getString(KEY_DEVICE_ID, null)

    /** Which Keystore alias currently holds the device identity (rekey alternates two). */
    fun deviceKeyAlias(): String =
        prefs.getString(KEY_DEVICE_KEY_ALIAS, null)?.takeIf { it.isNotBlank() } ?: KeyAliases.DEFAULT

    @Synchronized
    fun setDeviceKeyAlias(alias: String) {
        prefs.edit().putString(KEY_DEVICE_KEY_ALIAS, alias).apply()
    }

    fun credentialExpiresAtEpochMs(): Long? =
        prefs.getLong(KEY_CREDENTIAL_EXPIRES_AT, 0L).takeIf { it > 0L }

    fun tenantId(): String? = prefs.getString(KEY_TENANT_ID, null)

    /** Latest policy version fetched and retained; does NOT assert that its rules are enforced. */
    fun policyVersionSeen(): Long? = prefs.getLong(KEY_POLICY_VERSION_SEEN, -1L).takeIf { it >= 0L }

    /** Store the fetched snapshot so a future policy applier can consume it. */
    @Synchronized
    fun savePolicy(policy: PublishedAgentPolicy): Boolean {
        val snapshot = linkedMapOf<String, Any?>(
            "policy_id" to policy.policyId,
            "version" to policy.version,
            "published_at" to policy.publishedAt,
            "rules" to policy.rules,
        )
        if (policy.kioskPrerequisites.isNotEmpty()) {
            snapshot["kiosk_prerequisites"] = policy.kioskPrerequisites.map { rel ->
                linkedMapOf<String, Any?>(
                    "release_id" to rel.releaseId,
                    "for_type" to rel.forType,
                    "package" to rel.packageName,
                    "category" to rel.category,
                    "version_code" to rel.versionCode,
                    "sha256" to rel.sha256,
                    "size_bytes" to rel.sizeBytes,
                    "signing_cert_sha256" to rel.signingCertSha256,
                    "min_sdk" to rel.minSdk,
                    "url" to rel.url,
                    "approved" to rel.approved,
                )
            }
        }
        val body = Json.encode(snapshot)
        // Apply the snapshot and the version marker in one durable transaction. The server
        // must only hear about a version after commit has confirmed the local write.
        return prefs.edit()
            .putString(KEY_POLICY_SNAPSHOT, body)
            .putLong(KEY_POLICY_VERSION_SEEN, policy.version)
            .commit()
    }

    fun policySnapshot(): String? = prefs.getString(KEY_POLICY_SNAPSHOT, null)

    fun policyKioskPrerequisites(): List<KioskPrerequisiteRelease> {
        val raw = prefs.getString(KEY_POLICY_SNAPSHOT, null) ?: return emptyList()
        return try {
            val obj = Json.parseObject(raw)
            val list = obj["kiosk_prerequisites"] as? List<*> ?: return emptyList()
            list.mapNotNull { entry ->
                val map = entry as? Map<*, *> ?: return@mapNotNull null
                val releaseId = (map["release_id"] as? String)?.trim().orEmpty()
                val forType = (map["for_type"] as? String)?.trim().orEmpty()
                val pkg = (map["package"] as? String)?.trim().orEmpty()
                val category = (map["category"] as? String)?.trim().orEmpty()
                val versionCode = (map["version_code"] as? Long) ?: (map["version_code"] as? Int)?.toLong() ?: 0L
                if (releaseId.isEmpty() || pkg.isEmpty() || versionCode <= 0L) return@mapNotNull null
                KioskPrerequisiteRelease(
                    releaseId = releaseId,
                    forType = forType,
                    packageName = pkg,
                    category = category,
                    versionCode = versionCode,
                    sha256 = (map["sha256"] as? String)?.trim()?.lowercase().orEmpty(),
                    sizeBytes = (map["size_bytes"] as? Long) ?: (map["size_bytes"] as? Int)?.toLong() ?: 0L,
                    signingCertSha256 = (map["signing_cert_sha256"] as? String)?.trim()?.lowercase().orEmpty(),
                    minSdk = (map["min_sdk"] as? Long)?.toInt() ?: (map["min_sdk"] as? Int),
                    url = (map["url"] as? String)?.trim().orEmpty(),
                    approved = map["approved"] as? Boolean ?: false,
                )
            }
        } catch (_: Exception) {
            emptyList()
        }
    }

    @Synchronized
    fun prereqAttemptState(policyVersion: Long, releaseId: String): PrereqAttemptRecord? {
        val state = readPrereqStateMap(policyVersion)
        return state[releaseId.lowercase()]
    }

    @Synchronized
    fun recordPrereqAttempt(
        policyVersion: Long,
        releaseId: String,
        nowEpochMs: Long,
        permanentFailure: String? = null,
    ) {
        val state = LinkedHashMap(readPrereqStateMap(policyVersion))
        val key = releaseId.lowercase()
        val prev = state[key]
        val nextAttempts = (prev?.attempts ?: 0) + 1
        state[key] = PrereqAttemptRecord(
            attempts = nextAttempts,
            lastAttemptEpochMs = nowEpochMs,
            permanentFailure = permanentFailure ?: prev?.permanentFailure,
        )
        val serializedItems = LinkedHashMap<String, Any?>(state.size)
        for ((k, rec) in state) {
            val itemMap = linkedMapOf<String, Any?>(
                "attempts" to rec.attempts,
                "last_attempt_ms" to rec.lastAttemptEpochMs,
            )
            rec.permanentFailure?.let { itemMap["permanent_failure"] = it.take(200) }
            serializedItems[k] = itemMap
        }
        val root = linkedMapOf<String, Any?>(
            "version" to policyVersion,
            "items" to serializedItems,
        )
        prefs.edit().putString(KEY_KIOSK_PREREQ_STATE, Json.encode(root)).commit()
    }

    private fun readPrereqStateMap(policyVersion: Long): Map<String, PrereqAttemptRecord> {
        val raw = prefs.getString(KEY_KIOSK_PREREQ_STATE, null) ?: return emptyMap()
        return try {
            val obj = Json.parseObject(raw)
            val storedVersion = (obj["version"] as? Long) ?: (obj["version"] as? Int)?.toLong() ?: return emptyMap()
            if (storedVersion != policyVersion) return emptyMap()
            val items = obj["items"] as? Map<*, *> ?: return emptyMap()
            val out = LinkedHashMap<String, PrereqAttemptRecord>(items.size)
            for ((k, v) in items) {
                val id = (k as? String)?.lowercase() ?: continue
                val rec = v as? Map<*, *> ?: continue
                val attempts = (rec["attempts"] as? Long)?.toInt() ?: (rec["attempts"] as? Int) ?: 0
                val lastMs = (rec["last_attempt_ms"] as? Long) ?: (rec["last_attempt_ms"] as? Int)?.toLong() ?: 0L
                val perm = (rec["permanent_failure"] as? String)?.takeIf { it.isNotBlank() }
                out[id] = PrereqAttemptRecord(attempts, lastMs, perm)
            }
            out
        } catch (_: Exception) {
            emptyMap()
        }
    }

    /**
     * Store the enforcement report for the newest applied version (ADR 0041). The version
     * marker is only advanced once every rule outcome is terminal, and the whole write is
     * one synchronous commit: the server must only hear about a version after this returns.
     */
    @Synchronized
    fun savePolicyApply(result: PolicyApplyResult): Boolean {
        val editor = prefs.edit().putString(KEY_POLICY_APPLY, result.toJson())
        if (result.allTerminal) {
            editor.putLong(KEY_APPLIED_POLICY_VERSION, result.version)
        }
        return editor.commit()
    }

    /** The newest apply result this agent completed, or null before the first apply. */
    fun policyApplyResult(): PolicyApplyResult? = try {
        PolicyApplyResult.fromJson(prefs.getString(KEY_POLICY_APPLY, null))
    } catch (e: RuntimeException) {
        null
    }

    /**
     * Self-update hot-loop guard (T8): at most [SELF_UPDATE_MAX_ATTEMPTS] attempts per
     * version code, spaced [SELF_UPDATE_RETRY_MINUTES] apart. A higher offered version
     * resets the counter — a genuinely new build is a new chance, not a retry.
     */
    fun selfUpdateDue(offered: Long, now: Long): Boolean {
        val raw = prefs.getString(KEY_SELF_UPDATE, null) ?: return true
        val state = try { Json.parseObject(raw) } catch (e: JsonException) { return true }
        val lastCode = (state["version"] as? Long) ?: (state["version"] as? Int)?.toLong() ?: return true
        if (offered > lastCode) return true
        val attempts = (state["attempts"] as? Long) ?: (state["attempts"] as? Int)?.toLong() ?: 0L
        if (attempts >= SELF_UPDATE_MAX_ATTEMPTS) return false
        val lastAt = (state["at"] as? Long) ?: 0L
        return now - lastAt >= SELF_UPDATE_RETRY_MINUTES * 60_000L
    }

    fun recordSelfUpdateAttempt(offered: Long, now: Long) {
        val raw = prefs.getString(KEY_SELF_UPDATE, null)
        var attempts = 0L
        var lastCode = -1L
        if (raw != null) {
            try {
                val state = Json.parseObject(raw)
                lastCode = (state["version"] as? Long) ?: (state["version"] as? Int)?.toLong() ?: -1L
                attempts = (state["attempts"] as? Long) ?: (state["attempts"] as? Int)?.toLong() ?: 0L
            } catch (e: JsonException) {
                attempts = 0L
            }
        }
        val next = if (offered > lastCode) 1L else attempts + 1
        prefs.edit().putString(KEY_SELF_UPDATE, Json.encode(linkedMapOf<String, Any?>(
            "version" to offered, "attempts" to next, "at" to now,
        ))).apply()
    }

    /**
     * The VpnService flips this when it actually routes DNS and clears it on stop (T12).
     * Persisted, because the VPN loop and the policy applier hold different AgentStore
     * instances on the same process — the apply state must not depend on one object's memory.
     */
    @Synchronized fun setWebFilterActive(active: Boolean) {
        prefs.edit().putBoolean(KEY_WEB_FILTER_ACTIVE, active).apply()
    }

    @Synchronized fun webFilterActive(): Boolean = prefs.getBoolean(KEY_WEB_FILTER_ACTIVE, false)

    /** The package the oem_config rule last targeted, so clearing the rule can restore it. */
    @Synchronized fun setOemConfigPackage(pkg: String?) {
        if (pkg == null) prefs.edit().remove(KEY_OEM_CONFIG_PACKAGE).apply()
        else prefs.edit().putString(KEY_OEM_CONFIG_PACKAGE, pkg).apply()
    }

    @Synchronized fun oemConfigPackage(): String? = prefs.getString(KEY_OEM_CONFIG_PACKAGE, null)

    fun managedConfigPackage(): String? = prefs.getString("managed_config_package", null)

    fun setManagedConfigPackage(pkg: String?) {
        check(prefs.edit().putString("managed_config_package", pkg).commit()) { "could not store managed config target" }
    }

    /** The reset-password token (ADR 0054), Keystore-encrypted like the credential. */
    fun resetPasswordToken(): ByteArray? =
        secure.get(SECURE_RESET_TOKEN)?.let { android.util.Base64.decode(it, android.util.Base64.NO_WRAP) }

    fun setResetPasswordToken(token: ByteArray) {
        secure.put(SECURE_RESET_TOKEN, android.util.Base64.encodeToString(token, android.util.Base64.NO_WRAP))
    }

    /** Kiosk exit (ADR 0055): until when the hold is paused after a correct admin PIN. */
    fun kioskPausedUntil(): Long = prefs.getLong(KEY_KIOSK_PAUSED_UNTIL, 0L)

    fun setKioskPausedUntil(epochMs: Long) {
        setKioskPausedUntil(epochMs, System.currentTimeMillis(), android.os.SystemClock.elapsedRealtime())
    }

    fun setKioskPausedUntil(epochMs: Long, nowMs: Long, elapsedNowMs: Long) {
        if (epochMs <= 0L) {
            prefs.edit()
                .putLong(KEY_KIOSK_PAUSED_UNTIL, 0L)
                .remove(KEY_KIOSK_PAUSED_AT)
                .remove(KEY_KIOSK_PAUSE_ELAPSED_START)
                .remove(KEY_KIOSK_PAUSE_ELAPSED_UNTIL)
                .commit()
            return
        }
        val remaining = (epochMs - nowMs).coerceAtMost(MAX_KIOSK_PAUSE_MS)
        val editor = prefs.edit()
            .putLong(KEY_KIOSK_PAUSED_UNTIL, epochMs)
            .putLong(KEY_KIOSK_PAUSED_AT, nowMs)
        if (remaining > 0L) {
            editor.putLong(KEY_KIOSK_PAUSE_ELAPSED_START, elapsedNowMs)
            editor.putLong(KEY_KIOSK_PAUSE_ELAPSED_UNTIL, elapsedNowMs + remaining)
        } else {
            editor.remove(KEY_KIOSK_PAUSE_ELAPSED_START)
            editor.remove(KEY_KIOSK_PAUSE_ELAPSED_UNTIL)
        }
        editor.commit()
    }

    /**
     * Remaining kiosk exit pause in milliseconds (0 when not paused or expired).
     * Zeroes `kioskPausedUntil` on natural expiry or backward wall-clock jumps so
     * correcting the device clock backwards never re-opens an expired or skewed pause.
     */
    fun kioskPauseRemainingMs(
        nowMs: Long = System.currentTimeMillis(),
        elapsedNowMs: Long = android.os.SystemClock.elapsedRealtime(),
    ): Long {
        val until = prefs.getLong(KEY_KIOSK_PAUSED_UNTIL, 0L)
        if (until <= 0L) return 0L
        val pausedAt = prefs.getLong(KEY_KIOSK_PAUSED_AT, 0L)
        if (pausedAt > 0L && nowMs < pausedAt) {
            setKioskPausedUntil(0L, nowMs, elapsedNowMs)
            return 0L
        }
        val wallRemaining = until - nowMs
        if (wallRemaining <= 0L || wallRemaining > MAX_KIOSK_PAUSE_MS) {
            setKioskPausedUntil(0L, nowMs, elapsedNowMs)
            return 0L
        }
        val elapsedStart = prefs.getLong(KEY_KIOSK_PAUSE_ELAPSED_START, 0L)
        val elapsedUntil = prefs.getLong(KEY_KIOSK_PAUSE_ELAPSED_UNTIL, 0L)
        if (elapsedUntil > 0L && elapsedNowMs >= elapsedStart) {
            val monoRemaining = elapsedUntil - elapsedNowMs
            if (monoRemaining <= 0L) {
                setKioskPausedUntil(0L, nowMs, elapsedNowMs)
                return 0L
            }
            return minOf(wallRemaining, monoRemaining)
        }
        return wallRemaining
    }

    fun isKioskPaused(
        nowMs: Long = System.currentTimeMillis(),
        elapsedNowMs: Long = android.os.SystemClock.elapsedRealtime(),
    ): Boolean = kioskPauseRemainingMs(nowMs, elapsedNowMs) > 0L

    /** Last known safe kiosk plan preserved when a newer policy fails resolution. */
    @Synchronized fun lastSafeKiosk(): id.cendoryx.agent.core.LastSafeKioskPlan? =
        id.cendoryx.agent.core.LastSafeKioskPlan.fromJson(prefs.getString(KEY_LAST_SAFE_KIOSK, null))

    @Synchronized fun saveLastSafeKiosk(plan: id.cendoryx.agent.core.LastSafeKioskPlan) {
        prefs.edit().putString(KEY_LAST_SAFE_KIOSK, plan.toJson()).commit()
    }

    @Synchronized fun clearLastSafeKiosk() {
        prefs.edit().remove(KEY_LAST_SAFE_KIOSK).commit()
    }

    @Synchronized fun singleAppGuardState(): id.cendoryx.agent.core.KioskSingleAppGuard.State =
        id.cendoryx.agent.core.KioskSingleAppGuard.State.fromJson(prefs.getString(KEY_KIOSK_SINGLE_APP_GUARD, null))

    @Synchronized fun saveSingleAppGuardState(state: id.cendoryx.agent.core.KioskSingleAppGuard.State) {
        prefs.edit().putString(KEY_KIOSK_SINGLE_APP_GUARD, state.toJson()).commit()
    }

    @Synchronized fun clearSingleAppGuardState() {
        prefs.edit().remove(KEY_KIOSK_SINGLE_APP_GUARD).commit()
    }

    @Synchronized fun kioskOwnsErrorDialogRestriction(): Boolean =
        prefs.getBoolean(KEY_KIOSK_OWNS_ERROR_DIALOGS, false)

    @Synchronized fun setKioskOwnsErrorDialogRestriction(owned: Boolean) {
        prefs.edit().putBoolean(KEY_KIOSK_OWNS_ERROR_DIALOGS, owned).commit()
    }

    fun exitPinThrottle(): id.cendoryx.agent.core.ExitPinThrottle = id.cendoryx.agent.core.ExitPinThrottle(
        prefs.getInt(KEY_EXIT_PIN_FAILURES, 0), prefs.getLong(KEY_EXIT_PIN_LOCKED_UNTIL, 0L),
    )

    fun setExitPinThrottle(t: id.cendoryx.agent.core.ExitPinThrottle) {
        prefs.edit().putInt(KEY_EXIT_PIN_FAILURES, t.failures).putLong(KEY_EXIT_PIN_LOCKED_UNTIL, t.lockedUntilMs).commit()
    }

    /** Packages the `apps` rule suspended at the last apply, so a later apply can release them. */
    @Synchronized fun setSuspendedPackages(pkgs: Set<String>) {
        // commit(): the set must survive a crash between the platform call and the next pass,
        // or a dropped package would stay suspended forever.
        prefs.edit().putStringSet(KEY_SUSPENDED_PACKAGES, HashSet(pkgs)).commit()
    }

    @Synchronized fun suspendedPackages(): Set<String> =
        prefs.getStringSet(KEY_SUSPENDED_PACKAGES, null)?.toSet() ?: emptySet()

    /** The last version whose apply completed (applied or partial); null while never applied. */
    fun appliedPolicyVersion(): Long? = prefs.getLong(KEY_APPLIED_POLICY_VERSION, -1L).takeIf { it >= 0L }


    private fun readCredential(): AgentCredential? {
        val raw = secure.get(KEY_CREDENTIAL) ?: return null
        return try {
            val obj = Json.parseObject(raw)
            val deviceId = obj["device_id"] as? String ?: return null
            val secret = obj["secret"] as? String ?: return null
            AgentCredential(
                deviceId = deviceId,
                tenantId = obj["tenant_id"] as? String,
                groupId = obj["group_id"] as? String,
                secret = secret,
                expiresAtEpochMs = (obj["expires_at"] as? Long)?.takeIf { it > 0L },
            )
        } catch (e: JsonException) {
            null
        }
    }

    private fun writeCredential(credential: AgentCredential) {
        val payload = Json.encode(
            linkedMapOf<String, Any?>(
                "device_id" to credential.deviceId,
                "tenant_id" to credential.tenantId,
                "group_id" to credential.groupId,
                "secret" to credential.secret,
                "expires_at" to credential.expiresAtEpochMs,
            ),
        )
        secure.put(KEY_CREDENTIAL, payload)
        prefs.edit()
            .putString(KEY_DEVICE_ID, credential.deviceId)
            .putString(KEY_TENANT_ID, credential.tenantId)
            .putString(KEY_GROUP_ID, credential.groupId)
            .apply()
        if (credential.expiresAtEpochMs != null) {
            prefs.edit().putLong(KEY_CREDENTIAL_EXPIRES_AT, credential.expiresAtEpochMs).apply()
        } else {
            prefs.edit().remove(KEY_CREDENTIAL_EXPIRES_AT).apply()
        }
    }

    // ---- pending wipe ---------------------------------------------------------------

    /**
     * The accepted-but-not-yet-run wipe. Transitions PENDING_ACK -> ACK_ATTEMPTED ->
     * ACK_CONFIRMED via synchronous commits so an unconfirmed intent never wipes the device
     * on the next pass before the server has recorded the ack.
     */
    fun savePendingWipe(wipe: WipeIntent): Boolean {
        val ed = prefs.edit()
            .putString(KEY_PENDING_WIPE_ID, wipe.commandId)
            .putString(KEY_PENDING_WIPE_DEVICE, wipe.deviceId)
            .putLong(KEY_PENDING_WIPE_AT, wipe.acceptedAt)
            .putLong(KEY_PENDING_WIPE_EXPIRES_AT, wipe.expiresAt)
            .putString(KEY_PENDING_WIPE_STATE, wipe.state.name)
        if (wipe.failureReason == null) ed.remove(KEY_PENDING_WIPE_REASON)
        else ed.putString(KEY_PENDING_WIPE_REASON, wipe.failureReason)
        return ed.commit()
    }

    fun pendingWipe(): WipeIntent? {
        val id = prefs.getString(KEY_PENDING_WIPE_ID, null)?.takeIf { it.isNotBlank() } ?: return null
        val device = prefs.getString(KEY_PENDING_WIPE_DEVICE, null)?.takeIf { it.isNotBlank() } ?: return null
        val state = WipeIntentState.fromStored(prefs.getString(KEY_PENDING_WIPE_STATE, null))
        return WipeIntent(
            commandId = id,
            deviceId = device,
            acceptedAt = prefs.getLong(KEY_PENDING_WIPE_AT, 0L),
            expiresAt = prefs.getLong(KEY_PENDING_WIPE_EXPIRES_AT, 0L),
            state = state,
            failureReason = prefs.getString(KEY_PENDING_WIPE_REASON, null)?.takeIf { it.isNotBlank() },
        )
    }

    fun clearPendingWipe(): Boolean = prefs.edit()
        .remove(KEY_PENDING_WIPE_ID)
        .remove(KEY_PENDING_WIPE_DEVICE)
        .remove(KEY_PENDING_WIPE_AT)
        .remove(KEY_PENDING_WIPE_EXPIRES_AT)
        .remove(KEY_PENDING_WIPE_STATE)
        .remove(KEY_PENDING_WIPE_REASON)
        .commit()

    fun wipeIntentStore(): WipeIntentStore = object : WipeIntentStore {
        override fun load(): WipeIntent? = pendingWipe()
        override fun save(intent: WipeIntent): Boolean = savePendingWipe(intent)
        override fun clear(): Boolean = clearPendingWipe()
    }

    // ---- ack bookkeeping -------------------------------------------------------------

    fun ackLedger(): AckLedger = AckLedger(
        capacity = ACK_CAPACITY,
        initial = parseLedger(prefs.getString(KEY_ACK_IDS, null)),
        startedIds = parseStarted(prefs.getString(KEY_ACK_STARTED, null)),
        pendingAckIds = parseStarted(prefs.getString(KEY_ACK_PENDING, null)),
        pendingSelfUpdates = parseSelfUpdates(prefs.getString(KEY_ACK_SELF_UPDATES, null)),
    )

    // Snapshot and commit under the ledger's monitor: an older snapshot from the other thread
    // must never land after a newer one and erase a started marker.
    fun saveAckLedger(ledger: AckLedger): Boolean = synchronized(ledger) {
        prefs.edit()
            .putString(KEY_ACK_IDS, Json.encode(ledger.snapshot().mapValues { (_, ack) -> mapOf("result" to ack.result, "reason" to ack.reason) }))
            .putString(KEY_ACK_STARTED, Json.encode(ledger.startedSnapshot().toList()))
            .putString(KEY_ACK_PENDING, Json.encode(ledger.pendingAckIdsSnapshot().toList()))
            .putString(KEY_ACK_SELF_UPDATES, Json.encode(ledger.pendingSelfUpdatesSnapshot()))
            .commit()
    }

    private fun parseSelfUpdates(raw: String?): Map<String, Long> {
        if (raw.isNullOrBlank()) return emptyMap()
        return try {
            val obj = Json.parseObject(raw)
            obj.entries.mapNotNull { (id, value) ->
                val version = (value as? Long) ?: (value as? Int)?.toLong() ?: return@mapNotNull null
                id to version
            }.toMap()
        } catch (e: JsonException) {
            emptyMap()
        }
    }

    private fun parseStarted(raw: String?): Set<String> {
        if (raw.isNullOrBlank()) return emptySet()
        return try {
            (Json.parse(raw) as? List<*>)?.mapNotNull { it as? String }?.toSet() ?: emptySet()
        } catch (e: JsonException) {
            emptySet()
        }
    }

    private fun parseLedger(raw: String?): Map<String, AckOutcome> {
        if (raw.isNullOrBlank()) return emptyMap()
        return try {
            when (val parsed = Json.parse(raw)) {
                is Map<*, *> -> parsed.entries.mapNotNull { (key, value) ->
                    val id = key as? String ?: return@mapNotNull null
                    val fields = value as? Map<*, *>
                    val result = (value as? String) ?: (fields?.get("result") as? String)
                    when (result) {
                        AckOutcome.SUCCEEDED -> id to AckOutcome.Succeeded
                        AckOutcome.FAILED -> id to AckOutcome(AckOutcome.FAILED, fields?.get("reason") as? String)
                        else -> null
                    }
                }.toMap()
                is List<*> -> parsed.mapNotNull { it as? String }.associateWith { AckOutcome.Succeeded }
                else -> emptyMap()
            }
        } catch (e: JsonException) {
            emptyMap()
        }
    }

    // ---- device identity -------------------------------------------------------------

    /**
     * Stable device identity for enrollment. The serial-derived digest mirrors the server's own
     * fallback (ADR 0033); when the serial cannot be read the agent mints one random key and
     * keeps it, so a retry never creates a second device row.
     */
    @Synchronized
    fun deviceKey(serialNumber: String?): String {
        DeviceKey.derive(serialNumber)?.let { return it }
        prefs.getString(KEY_DEVICE_KEY, null)?.takeIf { it.isNotBlank() }?.let { return it }
        val bytes = ByteArray(16)
        java.security.SecureRandom().nextBytes(bytes)
        val sb = StringBuilder("agent-")
        for (b in bytes) {
            val v = b.toInt() and 0xFF
            sb.append(HEX[v shr 4]).append(HEX[v and 0x0F])
        }
        val minted = sb.toString()
        prefs.edit().putString(KEY_DEVICE_KEY, minted).apply()
        return minted
    }

    // ---- last run --------------------------------------------------------------------

    fun saveRun(outcome: String, detail: String?, atEpochMs: Long) {
        prefs.edit()
            .putString(KEY_LAST_RUN_OUTCOME, outcome)
            .putLong(KEY_LAST_RUN_AT, atEpochMs)
            .putString(KEY_LAST_RUN_DETAIL, detail)
            .apply()
    }

    fun passwordPromptLastAtMs(): Long = prefs.getLong(KEY_PASSWORD_PROMPT_AT, 0L)

    fun savePasswordPromptLastAtMs(epochMs: Long) {
        prefs.edit().putLong(KEY_PASSWORD_PROMPT_AT, epochMs).apply()
    }

    fun clearPasswordPromptLastAtMs() {
        prefs.edit().remove(KEY_PASSWORD_PROMPT_AT).apply()
    }

    fun lastRun(): RunInfo? {
        val at = prefs.getLong(KEY_LAST_RUN_AT, 0L)
        if (at <= 0L) return null
        return RunInfo(
            outcome = prefs.getString(KEY_LAST_RUN_OUTCOME, null) ?: "unknown",
            detail = prefs.getString(KEY_LAST_RUN_DETAIL, null),
            atEpochMs = at,
        )
    }

    companion object {
        const val SHIFT_STATE_QUEUED = "queued"
        const val SHIFT_STATE_ACCEPTED = "accepted"
        /** Server sentinel version for "no published policy" / releasing device (ADR 0067). */
        const val NO_POLICY_VERSION = 2147483647L

        private val STATUS_UI_KEYS = setOf(
            KEY_LAST_RUN_AT,
            KEY_LAST_RUN_OUTCOME,
            KEY_LAST_RUN_DETAIL,
            KEY_PHASE,
            KEY_LAST_ERROR,
            KEY_POLICY_VERSION_SEEN,
            KEY_POLICY_APPLY,
            KEY_DEVICE_RELEASED,
            KEY_DEVICE_MODE,
            KEY_SHIFT_EMPLOYEE,
            KEY_SHIFT_EVENT,
            KEY_SHIFT_SYNC_STATE,
            KEY_SHIFT_REJECT_REASON,
        )

        fun isStatusKey(key: String?): Boolean = key != null && key in STATUS_UI_KEYS

        private const val PREFS = "cendoryx_agent"
        const val ACK_CAPACITY = 256
        const val HEX = "0123456789abcdef"

        const val KEY_SERVER = "server_url"
        const val KEY_SERVER_PINS = "server_spki_pins"
        const val KEY_CLIENT_CERT = "client_certificate"
        const val KEY_DEVICE_KEY_ALIAS = "device_key_alias"
        const val KEY_CLIENT_CERT_EXPIRES = "client_certificate_expires"
        const val KEY_FORCE_RENEW = "debug_force_renew"
        const val KEY_DOORBELL_HOLD = "doorbell_hold_seconds"
        const val KEY_DOORBELL_LAST_GOOD = "doorbell_last_good_seconds"
        const val KEY_SELF_UPDATE = "self_update_state"
        const val KEY_WEB_FILTER_ACTIVE = "web_filter_active"
        const val KEY_OEM_CONFIG_PACKAGE = "oem_config_package"
        const val KEY_SUSPENDED_PACKAGES = "suspended_packages"
        const val SECURE_RESET_TOKEN = "reset_password_token"
        const val KEY_KIOSK_PAUSED_UNTIL = "kiosk_paused_until"
        const val KEY_KIOSK_PAUSED_AT = "kiosk_paused_at"
        const val KEY_KIOSK_PAUSE_ELAPSED_START = "kiosk_pause_elapsed_start"
        const val KEY_KIOSK_PAUSE_ELAPSED_UNTIL = "kiosk_pause_elapsed_until"
        const val MAX_KIOSK_PAUSE_MS = 15 * 60 * 1000L
        const val KEY_LAST_SAFE_KIOSK = "last_safe_kiosk_plan"
        const val KEY_KIOSK_SINGLE_APP_GUARD = "kiosk_single_app_guard"
        const val KEY_KIOSK_OWNS_ERROR_DIALOGS = "kiosk_owns_error_dialogs"
        const val KEY_PASSWORD_PROMPT_AT = "password_prompt_last_at_ms"
        const val KEY_KIOSK_PREREQ_STATE = "kiosk_prereq_state"
        const val KEY_EXIT_PIN_FAILURES = "exit_pin_failures"
        const val KEY_EXIT_PIN_LOCKED_UNTIL = "exit_pin_locked_until"
        const val SELF_UPDATE_MAX_ATTEMPTS = 3L
        const val SELF_UPDATE_RETRY_MINUTES = 30L
        const val KEY_DOORBELL_LOCKED_UNTIL = "doorbell_locked_until"
        const val KEY_DOORBELL_CURSOR = "doorbell_cursor"
        const val KEY_SHIFT_EMPLOYEE = "shift_employee_id"
        const val KEY_SHIFT_EVENT = "shift_login_event_id"
        const val KEY_SHIFT_SYNC_STATE = "shift_sync_state"
        const val KEY_SHIFT_REJECT_REASON = "shift_reject_reason"
        const val KEY_DEVICE_RELEASED = "device_released"
        const val KEY_DEVICE_MODE = "device_mode"
        const val KEY_INVENTORY_HASH = "inventory_hash"
        const val KEY_INVENTORY_AT = "inventory_reported_at"
        const val KEY_TOKEN = "enrollment_token"
        const val KEY_CREDENTIAL = "device_credential"
        const val KEY_CONFIG_ERROR = "config_error"
        const val KEY_PHASE = "agent_phase"
        const val KEY_LAST_ERROR = "agent_last_error"
        const val KEY_DEVICE_ID = "device_id"
        const val KEY_TENANT_ID = "tenant_id"
        const val KEY_GROUP_ID = "group_id"
        const val KEY_POLICY_VERSION_SEEN = "policy_version_seen"
        const val KEY_POLICY_SNAPSHOT = "policy_snapshot"
        const val KEY_POLICY_APPLY = "policy_apply"
        const val KEY_APPLIED_POLICY_VERSION = "applied_policy_version"
        const val KEY_CREDENTIAL_EXPIRES_AT = "credential_expires_at"
        const val KEY_ACK_IDS = "acked_command_ids"
        const val KEY_ACK_STARTED = "started_command_ids"
        const val KEY_ACK_PENDING = "pending_ack_command_ids"
        const val KEY_ACK_SELF_UPDATES = "pending_self_update_commands"
        const val KEY_PENDING_WIPE_ID = "pending_wipe_id"
        const val KEY_PENDING_WIPE_DEVICE = "pending_wipe_device"
        const val KEY_PENDING_WIPE_AT = "pending_wipe_at"
        const val KEY_PENDING_WIPE_EXPIRES_AT = "pending_wipe_expires_at"
        const val KEY_PENDING_WIPE_STATE = "pending_wipe_state"
        const val KEY_PENDING_WIPE_REASON = "pending_wipe_reason"
        const val KEY_DEVICE_KEY = "device_key"
        const val KEY_LAST_RUN_OUTCOME = "last_run_outcome"
        const val KEY_LAST_RUN_DETAIL = "last_run_detail"
        const val KEY_LAST_RUN_AT = "last_run_at"
    }
}
