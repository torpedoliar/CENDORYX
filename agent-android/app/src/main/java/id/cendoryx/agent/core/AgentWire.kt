package id.cendoryx.agent.core

import java.time.Instant
import java.time.OffsetDateTime
import java.time.format.DateTimeParseException

/** A device credential from POST /v1/agent/enroll (ADR 0033). Never log or display [secret]. */
data class AgentCredential(
    val deviceId: String,
    val tenantId: String?,
    val groupId: String?,
    val secret: String,
    val expiresAtEpochMs: Long?,
) {
    fun isExpired(nowEpochMs: Long): Boolean = expiresAtEpochMs != null && nowEpochMs >= expiresAtEpochMs

    override fun toString(): String =
        "AgentCredential(device=$deviceId, tenant=$tenantId, group=$groupId, expiresAt=$expiresAtEpochMs, secret=<hidden>)"
}

/** Enrollment result: the credential plus whether the server rotated a previous one. */
data class EnrollmentGrant(
    val credential: AgentCredential,
    val rotated: Boolean,
    /** PEM client certificate issued when the enrollment carried a CSR (ADR 0032 §3). */
    val clientCertificate: String? = null,
    val certificateExpiresAtEpochMs: Long? = null,
) {
    override fun toString(): String =
        "EnrollmentGrant(device=${credential.deviceId}, rotated=$rotated, cert=${clientCertificate != null})"
}

/** Facts reported with every heartbeat; null means "this device cannot read it". */
data class HeartbeatFacts(
    val batteryPercent: Int?,
    val storageFreeBytes: Long?,
    val agentVersion: String,
    // Hardware refresh facts (roadmap Fase 1): an OTA changes the OS without a re-enroll,
    // so these ride every heartbeat and the server keeps the last reported value.
    val osVersion: String? = null,
    val securityPatch: String? = null,
    val batteryCycleCount: Int? = null,
    // The plug state the server's battery alert depends on: a docked device at 10% is not
    // an emergency. Null = not readable on this device.
    val charging: Boolean? = null,
    // The numeric build code (T8): the server compares it against the stable agent lane.
    val agentVersionCode: Long = 0L,
    val policyVersionSeen: Long? = null,
    // Enforcement report (ADR 0041). appliedPolicyVersion is only sent once every rule of
    // that version reached a terminal state; applyState is pending/applied/partial.
    val appliedPolicyVersion: Long? = null,
    val policyApplyState: String? = null,
    val policyRuleStatus: List<Map<String, Any?>> = emptyList(),
    // Identity and network inventory (Task 19), already normalised by NetworkInventory.
    // Null = unknown; omitted from the wire so the server keeps the last value.
    val imei: String? = null,
    val meid: String? = null,
    val wifiMac: String? = null,
    val wifiSsid: String? = null,
    val ipAddress: String? = null,
    val carrier: String? = null,
    val signalDbm: Int? = null,
    val controlAvailable: Boolean? = null,
    // Explicit agent capabilities (migration 0057, Kiosk Stage 2; Stage 3 adds sdkInt/supportedAbis).
    val agentCapabilities: List<String> = emptyList(),
    val sdkInt: Int? = null,
    val supportedAbis: List<String> = emptyList(),
    // Remaining duration of an active kiosk exit pause in ms (0 = not paused, null = omitted).
    val kioskPauseRemainingMs: Long? = null,
)

/** Server-trusted tenant release metadata hydrated on GET /v1/agent/policy (Kiosk Stage 3). */
data class KioskPrerequisiteRelease(
    val releaseId: String,
    val forType: String,
    val packageName: String,
    val category: String,
    val versionCode: Long,
    val sha256: String,
    val sizeBytes: Long,
    val signingCertSha256: String,
    val minSdk: Int?,
    val url: String,
    val approved: Boolean,
)

/** A published policy the agent fetched and retained. Rules are data only; the policy
 *  applier (AndroidPolicyApplier) enforces them and reports a per-rule outcome (ADR 0041). */
data class PublishedAgentPolicy(
    val policyId: String,
    val version: Long,
    val publishedAt: String,
    val rules: Map<String, Any?>,
    val kioskPrerequisites: List<KioskPrerequisiteRelease> = emptyList(),
) {
    override fun toString(): String = "PublishedAgentPolicy(id=$policyId, version=$version, ruleKeys=${rules.keys.sorted()})"
}

/** One claimed command. [toString] hides the payload text (it may be a message to a worker). */
data class AgentCommand(
    val id: String,
    val type: String,
    val payload: Map<String, Any?>,
    val expiresAtEpochMs: Long?,
) {
    override fun toString(): String =
        "AgentCommand(id=$id, type=$type, payloadKeys=${payload.keys.sorted()})"
}

/** How the server answered a device call. */
sealed class AgentResponse<out T> {
    data class Success<T>(val value: T) : AgentResponse<T>()
    /** 401/403 (or 404/410 for heartbeat): the credential is dead, a re-enroll is needed. */
    data class Unauthorized(val status: Int) : AgentResponse<Nothing>()
    /** 408/429/5xx or a transport failure: retry with backoff. */
    data class Retryable(val status: Int, val reason: String) : AgentResponse<Nothing>()
    /** This request will never succeed as written (400, unexpected status, malformed body). */
    data class Rejected(val status: Int, val reason: String) : AgentResponse<Nothing>()
}

/** Server confirmation returned by POST /v1/agent/commands/{id}/ack. */
data class AckReceipt(
    val commandId: String? = null,
    val deviceId: String? = null,
    val status: String? = null,
) {
    /** True only when the server explicitly proved this exact (command, device) succeeded. */
    fun confirmsSucceeded(expectedCommandId: String, expectedDeviceId: String): Boolean =
        commandId == expectedCommandId &&
            deviceId == expectedDeviceId &&
            status == AckOutcome.SUCCEEDED
}

/**
 * Builders and parsers for the device endpoints (ADR 0034). Kept away from the Android
 * layer so every wire detail is asserted on the JVM.
 */
object AgentWire {
    const val HEARTBEAT_PATH = "/v1/agent/heartbeat"
    const val COMMANDS_PATH = "/v1/agent/commands"
    const val POLICY_PATH = "/v1/agent/policy"
    const val RENEW_PATH = "/v1/agent/credentials/renew"
    const val RENEW_BEGIN_PATH = "/v1/agent/credentials/renew/begin"
    const val ENROLL_PATH = EnrollmentRequestBuilder.ENROLL_PATH
    const val ENROLL_BEGIN_PATH = "/v1/agent/enroll/begin"
    const val SIGNAL_PATH = "/v1/agent/signal"
    const val EVENTS_PATH = "/v1/agent/events"
    const val INVENTORY_PATH = "/v1/agent/inventory"
    const val DEFAULT_COMMAND_LIMIT = 5
    const val MAX_COMMAND_LIMIT = 50
    const val CONTENT_TYPE = "application/json; charset=utf-8"

    private const val HEX = "0123456789ABCDEF"

    fun heartbeat(serverUrl: String, credential: String, facts: HeartbeatFacts, userAgent: String): HttpRequest {
        val body = linkedMapOf<String, Any?>(
            "battery_percent" to facts.batteryPercent,
            "storage_free_bytes" to facts.storageFreeBytes,
            "agent_version" to facts.agentVersion,
        )
        facts.osVersion?.let { body["os_version"] = it }
        facts.securityPatch?.let { body["security_patch"] = it }
        facts.batteryCycleCount?.let { body["battery_cycle_count"] = it }
        facts.charging?.let { body["charging"] = it }
        if (facts.agentVersionCode > 0) body["agent_version_code"] = facts.agentVersionCode
        facts.policyVersionSeen?.let { body["policy_version_seen"] = it }
        facts.appliedPolicyVersion?.let { body["applied_policy_version"] = it }
        facts.policyApplyState?.let { body["policy_apply_state"] = it }
        if (facts.policyRuleStatus.isNotEmpty()) body["policy_rule_status"] = facts.policyRuleStatus
        facts.imei?.let { body["imei"] = it }
        facts.meid?.let { body["meid"] = it }
        facts.wifiMac?.let { body["wifi_mac"] = it }
        facts.wifiSsid?.let { body["wifi_ssid"] = it }
        facts.ipAddress?.let { body["ip_address"] = it }
        facts.carrier?.let { body["carrier"] = it }
        facts.signalDbm?.let { body["signal_dbm"] = it }
        facts.controlAvailable?.let { body["control_available"] = it }
        if (facts.agentCapabilities.isNotEmpty()) body["agent_capabilities"] = facts.agentCapabilities
        facts.sdkInt?.let { if (it > 0) body["sdk_int"] = it }
        if (facts.supportedAbis.isNotEmpty()) body["supported_abis"] = facts.supportedAbis
        facts.kioskPauseRemainingMs?.let { body["kiosk_pause_remaining_ms"] = it }
        return HttpRequest(
            method = "POST",
            url = serverUrl + HEARTBEAT_PATH,
            headers = headers(credential, userAgent),
            body = Json.encode(body),
        )
    }

    fun claimCommands(
        serverUrl: String,
        credential: String,
        limit: Int = DEFAULT_COMMAND_LIMIT,
        userAgent: String,
    ): HttpRequest {
        require(limit in 1..MAX_COMMAND_LIMIT) { "limit must be 1..$MAX_COMMAND_LIMIT" }
        return HttpRequest(
            method = "GET",
            url = serverUrl + COMMANDS_PATH + "?limit=" + limit,
            headers = headers(credential, userAgent),
            body = "",
        )
    }

    fun ack(
        serverUrl: String,
        credential: String,
        commandId: String,
        ack: AckOutcome,
        userAgent: String,
    ): HttpRequest {
        val body = linkedMapOf<String, Any?>("result" to ack.result)
        ack.reason?.let { body["reason"] = it }
        return HttpRequest(
            method = "POST",
            url = serverUrl + COMMANDS_PATH + "/" + encodePathSegment(commandId) + "/ack",
            headers = headers(credential, userAgent),
            body = Json.encode(body),
        )
    }

    private fun headers(credential: String, userAgent: String): Map<String, String> = linkedMapOf(
        "Authorization" to "Bearer " + credential,
        "Content-Type" to CONTENT_TYPE,
        "Accept" to "application/json",
        "User-Agent" to userAgent,
    )

    /**
     * The doorbell long-poll (agent-v1 §5). The client HTTP timeout must exceed the hold,
     * which the transport honors per request; the server clamps the hold regardless.
     */
    fun signal(serverUrl: String, credential: String, cursor: String?, holdSeconds: Int, userAgent: String): HttpRequest {
        require(holdSeconds in 0..Doorbell.MAX_HOLD_SECONDS) { "hold must be 0..${Doorbell.MAX_HOLD_SECONDS} seconds" }
        val body = linkedMapOf<String, Any?>("hold_seconds" to holdSeconds)
        if (!cursor.isNullOrBlank()) body["cursor"] = cursor
        return HttpRequest(
            method = "POST",
            url = serverUrl + SIGNAL_PATH,
            headers = headers(credential, userAgent),
            body = Json.encode(body),
            // Client timeout = hold + 30 s (agent-v1 §5); connect stays at the default.
            readTimeoutOverrideMs = (holdSeconds + 30) * 1000,
            wakeable = true,
        )
    }

    fun interpretSignal(response: HttpResponse): AgentResponse<SignalReply> = when (response.status) {
        in 200..299 -> {
            val obj = try {
                Json.parseObject(response.body)
            } catch (e: JsonException) {
                return AgentResponse.Rejected(0, "malformed signal body")
            }
            @Suppress("UNCHECKED_CAST")
            val reasons = (obj["reasons"] as? List<*>)?.mapNotNull { it as? String } ?: emptyList()
            AgentResponse.Success(SignalReply(reasons = reasons, cursor = obj["cursor"] as? String ?: ""))
        }
        401, 410 -> AgentResponse.Unauthorized(response.status)
        403, 404, 408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "unexpected status")
    }

    /** One outbox batch, oldest sequence first (agent-v1 §8). */
    fun uploadEvents(
        serverUrl: String,
        credential: String,
        events: List<OutboxEvent>,
        userAgent: String,
    ): HttpRequest {
        require(events.isNotEmpty()) { "an upload must carry at least one event" }
        require(events.size <= 100) { "at most 100 events per batch" }
        val wire = events.map { e ->
            linkedMapOf<String, Any?>(
                "client_event_id" to e.clientEventId,
                "kind" to e.kind,
                "sequence" to e.sequence,
                "payload" to e.payload,
                "occurred_at" to formatRfc3339(e.occurredAtEpochMs),
            )
        }
        return HttpRequest(
            method = "POST",
            url = serverUrl + EVENTS_PATH,
            headers = headers(credential, userAgent),
            body = Json.encode(linkedMapOf<String, Any?>("events" to wire)),
        )
    }

    fun interpretUpload(response: HttpResponse): AgentResponse<UploadReply> = when (response.status) {
        in 200..299 -> {
            val obj = try {
                Json.parseObject(response.body)
            } catch (e: JsonException) {
                return AgentResponse.Rejected(0, "malformed upload body")
            }
            val list = (obj["results"] as? List<*>) ?: emptyList<Any>()
            val out = ArrayList<EventDisposition>(list.size)
            for (row in list) {
                val m = row as? Map<*, *> ?: continue
                out.add(
                    EventDisposition(
                        clientEventId = m["client_event_id"] as? String ?: continue,
                        disposition = m["disposition"] as? String ?: continue,
                        reason = m["reason"] as? String,
                    ),
                )
            }
            // The watermark is the server's highest accepted sequence (agent-v1 §8). An
            // absent field (older server) reads as -1: never renumber on it.
            val watermark = (obj["watermark"] as? Long)
                ?: (obj["watermark"] as? Int)?.toLong()
                ?: -1L
            AgentResponse.Success(UploadReply(dispositions = out, watermark = watermark))
        }
        401, 403, 404, 410 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "unexpected status")
    }

    /** One catalog APK, streamed to disk (Fase 2); the agent verifies the SHA-256. */
    fun downloadApk(serverUrl: String, credential: String, path: String, userAgent: String): HttpRequest {
        // The verifier and this route are pinned to the two server-owned download paths;
        // a push_file reuses the same SHA-256 + size-bounded downloader for /v1/agent/files.
        require(path.startsWith("/v1/agent/apps/") || path.startsWith("/v1/agent/files/")) {
            "a download must target the agent app or file route"
        }
        return HttpRequest(
            method = "GET",
            url = serverUrl + path,
            headers = headers(credential, userAgent),
            body = "",
            // A 100 MiB build over a slow plant link uses resumable Range retries; cap one
            // stalled read at 30s so a hung download does not starve queued commands.
            readTimeoutOverrideMs = 30_000,
        )
    }

    /** One full application-inventory snapshot (roadmap Fase 1). */
    fun inventory(serverUrl: String, credential: String, apps: List<InstalledApp>, userAgent: String): HttpRequest {
        val wire = apps.map { a ->
            linkedMapOf<String, Any?>(
                "package" to a.packageName,
                "version_name" to a.versionName,
                "version_code" to a.versionCode,
                "system" to a.system,
                "label" to a.label,
                "launchable" to a.launchable,
                "categories" to a.categories,
                "default_categories" to a.defaultCategories,
            )
        }
        return HttpRequest(
            method = "POST",
            url = serverUrl + INVENTORY_PATH,
            headers = headers(credential, userAgent),
            body = Json.encode(linkedMapOf<String, Any?>("apps" to wire)),
        )
    }

    fun interpretInventory(response: HttpResponse): AgentResponse<Int> = when (response.status) {
        in 200..299 -> try {
            val obj = Json.parseObject(response.body)
            AgentResponse.Success(((obj["stored"] as? Long) ?: (obj["stored"] as? Int)?.toLong() ?: 0L).toInt())
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed inventory response")
        }
        401, 403, 404, 410 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    /** RFC3339 UTC for one epoch-millisecond value; the clock never carries the zone. */
    private fun formatRfc3339(epochMs: Long): String {
        val instant = java.time.Instant.ofEpochMilli(epochMs)
        return instant.toString()
    }

    /** Percent-encodes a path segment; the id comes from the server but is still untrusted. */
    fun encodePathSegment(raw: String): String {
        val sb = StringBuilder()
        for (b in raw.toByteArray(Charsets.UTF_8)) {
            val c = b.toInt() and 0xFF
            val ch = c.toChar()
            if ((ch in 'a'..'z') || (ch in 'A'..'Z') || (ch in '0'..'9') || ch == '-' || ch == '.' || ch == '_' || ch == '~') {
                sb.append(ch)
            } else {
                sb.append('%').append(HEX[c shr 4]).append(HEX[c and 0x0F])
            }
        }
        return sb.toString()
    }

    fun parseTimestampMs(raw: String?): Long? {
        if (raw.isNullOrBlank()) return null
        return try {
            OffsetDateTime.parse(raw).toInstant().toEpochMilli()
        } catch (e: DateTimeParseException) {
            try {
                Instant.parse(raw).toEpochMilli()
            } catch (e2: DateTimeParseException) {
                null
            }
        }
    }

    /**
     * The trusted self-update payload (T8, ADR 0015): the server resolved the newest
     * stable agent release; the shape mirrors an install_app command payload.
     */
    data class AgentUpdate(
        val releaseId: String,
        val packageName: String,
        val versionCode: Long,
        val sha256: String,
        val sizeBytes: Long,
        val url: String,
    )

    /** The heartbeat answer: presence recorded, custody mode, and a pending self-update. */
    data class HeartbeatReply(val deviceMode: String?, val agentUpdate: AgentUpdate? = null) {
        override fun toString(): String = "HeartbeatReply(deviceMode=" + (deviceMode ?: "<none>") + ")"
    }

    fun interpretHeartbeat(response: HttpResponse): AgentResponse<HeartbeatReply> = when (response.status) {
        in 200..299 -> {
            // A body this server always sends; a missing or unreadable one only means the
            // mode is unknown (the screen stays closed until a good heartbeat names it).
            var deviceMode: String? = null
            var update: AgentUpdate? = null
            try {
                val body = Json.parseObject(response.body)
                deviceMode = body["device_mode"] as? String
                (body["agent_update"] as? Map<*, *>)?.let { raw ->
                    val releaseId = raw["release_id"] as? String ?: return@let
                    val pkg = raw["package"] as? String ?: return@let
                    val sha = (raw["sha256"] as? String)?.lowercase() ?: return@let
                    val url = raw["url"] as? String ?: return@let
                    val versionCode = (raw["version_code"] as? Number)?.toLong() ?: return@let
                    val size = (raw["size_bytes"] as? Number)?.toLong() ?: return@let
                    if (releaseId.length == 36 && pkg.isNotEmpty() && sha.length == 64 &&
                        url.startsWith("/v1/agent/apps/") && versionCode > 0 && size > 0) {
                        update = AgentUpdate(releaseId, pkg, versionCode, sha, size, url)
                    }
                }
            } catch (e: JsonException) {
                // The mode stays unknown; a broken body never turns into an install.
            }
            AgentResponse.Success(HeartbeatReply(deviceMode = deviceMode, agentUpdate = update))
        }
        401, 403, 404, 410 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun fetchPolicy(serverUrl: String, credential: String, userAgent: String): HttpRequest = HttpRequest(
        method = "GET",
        url = serverUrl + POLICY_PATH,
        headers = headers(credential, userAgent),
        body = "",
    )

    /** The server-issued attestation challenge plus whether it can verify a chain. */
    data class EnrollmentChallenge(val nonce: String, val attestationRequired: Boolean) {
        override fun toString(): String = "EnrollmentChallenge(attestationRequired=$attestationRequired)"
    }

    fun beginEnrollment(serverUrl: String, token: String, userAgent: String): HttpRequest = HttpRequest(
        method = "POST",
        url = serverUrl + ENROLL_BEGIN_PATH,
        headers = linkedMapOf(
            "Authorization" to "Bearer " + token,
            "Content-Type" to CONTENT_TYPE,
            "Accept" to "application/json",
            "User-Agent" to userAgent,
        ),
        body = "{}",
    )

    fun interpretBegin(response: HttpResponse): AgentResponse<EnrollmentChallenge> = when (response.status) {
        in 200..299 -> try {
            val obj = Json.parseObject(response.body)
            val nonce = (obj["enrollment_nonce"] as? String)?.takeIf { it.isNotBlank() }
                ?: throw JsonException("missing enrollment_nonce")
            AgentResponse.Success(EnrollmentChallenge(nonce, obj["attestation_required"] as? Boolean ?: false))
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed begin response")
        }
        401, 403 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun renew(
        serverUrl: String,
        credential: String,
        csrDerBase64: String,
        userAgent: String,
        renewalNonce: String? = null,
        attestationChain: String? = null,
    ): HttpRequest {
        val body = linkedMapOf<String, Any?>("csr_der" to csrDerBase64)
        if (!renewalNonce.isNullOrBlank()) body["renewal_nonce"] = renewalNonce
        if (!attestationChain.isNullOrBlank()) body["attestation_chain"] = attestationChain
        return HttpRequest(
            method = "POST",
            url = serverUrl + RENEW_PATH,
            headers = headers(credential, userAgent),
            body = Json.encode(body),
        )
    }

    /**
     * Asks for the attestation nonce for a RENEWED key (ADR 0032 §2/§3): the agent bakes it
     * into the spare key before calling renew, so the new identity is attested like the
     * enrolled one. A server without attestation roots answers attestation_required=false.
     */
    fun beginRenewal(serverUrl: String, credential: String, userAgent: String): HttpRequest = HttpRequest(
        method = "POST",
        url = serverUrl + RENEW_BEGIN_PATH,
        headers = headers(credential, userAgent),
        body = "{}",
    )

    data class RenewalChallenge(val nonce: String?, val expiresAtEpochMs: Long?, val attestationRequired: Boolean) {
        override fun toString(): String = "RenewalChallenge(nonce=<hidden>, attestationRequired=$attestationRequired)"
    }

    fun interpretRenewBegin(response: HttpResponse): AgentResponse<RenewalChallenge> = when (response.status) {
        in 200..299 -> try {
            val obj = Json.parseObject(response.body)
            AgentResponse.Success(
                RenewalChallenge(
                    nonce = obj["renewal_nonce"] as? String,
                    expiresAtEpochMs = parseTimestampMs(obj["expires_at"] as? String),
                    attestationRequired = obj["attestation_required"] as? Boolean ?: false,
                ),
            )
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed renewal begin: " + (e.message ?: "invalid JSON"))
        }
        401, 403 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    /** The renewed certificate plus its expiry, as returned by POST /v1/agent/credentials/renew. */
    data class ClientCertificateGrant(val certificatePEM: String, val expiresAtEpochMs: Long?) {
        override fun toString(): String = "ClientCertificateGrant(cert=<hidden>, expiresAt=$expiresAtEpochMs)"
    }

    fun interpretRenew(response: HttpResponse): AgentResponse<ClientCertificateGrant> = when (response.status) {
        in 200..299 -> try {
            val obj = Json.parseObject(response.body)
            val pem = obj["certificate"] as? String
            if (pem.isNullOrBlank()) throw JsonException("missing certificate")
            AgentResponse.Success(ClientCertificateGrant(pem, parseTimestampMs(obj["expires_at"] as? String)))
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed renewal: " + (e.message ?: "invalid JSON"))
        }
        401, 403 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun interpretPolicy(response: HttpResponse): AgentResponse<PublishedAgentPolicy?> = when (response.status) {
        204 -> AgentResponse.Success(null)
        200 -> try {
            val obj = Json.parseObject(response.body)
            val id = obj["policy_id"] as? String ?: throw JsonException("missing policy_id")
            val version = (obj["version"] as? Long) ?: (obj["version"] as? Int)?.toLong()
                ?: throw JsonException("missing version")
            if (version <= 0L) throw JsonException("version must be positive")
            val publishedAt = obj["published_at"] as? String ?: throw JsonException("missing published_at")
            val rules = obj["rules"] as? Map<*, *> ?: throw JsonException("rules must be an object")
            val mapped = LinkedHashMap<String, Any?>(rules.size)
            for ((k, v) in rules) if (k is String) mapped[k] = v
            val prereqs = parseKioskPrerequisites(obj["kiosk_prerequisites"])
            AgentResponse.Success(PublishedAgentPolicy(id, version, publishedAt, mapped, prereqs))
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed policy: " + (e.message ?: "invalid JSON"))
        }
        401, 403 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun interpretCommands(response: HttpResponse): AgentResponse<List<AgentCommand>> = when (response.status) {
        in 200..299 -> try {
            AgentResponse.Success(parseCommands(response.body))
        } catch (e: JsonException) {
            AgentResponse.Rejected(response.status, "malformed commands response: " + (e.message ?: "invalid JSON"))
        }
        401, 403, 410 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun interpretAck(response: HttpResponse): AgentResponse<AckReceipt> = when (response.status) {
        in 200..299 -> {
            val obj = try {
                Json.parseObject(response.body)
            } catch (e: JsonException) {
                return AgentResponse.Rejected(response.status, "malformed ack body")
            }
            AgentResponse.Success(
                AckReceipt(
                    commandId = (obj["id"] as? String)?.trim()?.takeIf { it.isNotEmpty() },
                    deviceId = (obj["device_id"] as? String)?.trim()?.takeIf { it.isNotEmpty() },
                    status = (obj["status"] as? String)?.trim()?.takeIf { it.isNotEmpty() },
                ),
            )
        }
        401, 403 -> AgentResponse.Unauthorized(response.status)
        408, 429, in 500..599 -> AgentResponse.Retryable(response.status, "HTTP " + response.status)
        else -> AgentResponse.Rejected(response.status, "HTTP " + response.status)
    }

    fun parseCommands(body: String): List<AgentCommand> {
        val root = Json.parseObject(body)
        val items = root["commands"] as? List<*> ?: throw JsonException("response without a commands array")
        val out = ArrayList<AgentCommand>(items.size)
        for (item in items) {
            val obj = item as? Map<*, *> ?: continue
            val id = (obj["id"] as? String)?.trim().orEmpty()
            val type = (obj["type"] as? String)?.trim().orEmpty()
            if (id.isEmpty() || type.isEmpty()) continue
            out.add(
                AgentCommand(
                    id = id,
                    type = type,
                    payload = stringKeyedPayload(obj["payload"]),
                    expiresAtEpochMs = parseTimestampMs(obj["expires_at"] as? String),
                ),
            )
        }
        return out
    }

    private fun stringKeyedPayload(raw: Any?): Map<String, Any?> {
        val map = raw as? Map<*, *> ?: return emptyMap()
        val out = LinkedHashMap<String, Any?>(map.size)
        for ((k, v) in map) {
            if (k is String) out[k] = v
        }
        return out
    }

    private fun parseKioskPrerequisites(raw: Any?): List<KioskPrerequisiteRelease> {
        if (raw == null) return emptyList()
        val list = raw as? List<*> ?: throw JsonException("kiosk_prerequisites must be an array")
        val out = ArrayList<KioskPrerequisiteRelease>(list.size)
        for (entry in list) {
            val obj = entry as? Map<*, *> ?: throw JsonException("kiosk_prerequisites entry must be an object")
            val releaseId = (obj["release_id"] as? String)?.trim().orEmpty()
            val forType = (obj["for_type"] as? String)?.trim().orEmpty()
            val pkg = (obj["package"] as? String)?.trim().orEmpty()
            val category = (obj["category"] as? String)?.trim().orEmpty()
            val versionCode = (obj["version_code"] as? Long) ?: (obj["version_code"] as? Int)?.toLong() ?: 0L
            val sha256 = (obj["sha256"] as? String)?.trim()?.lowercase().orEmpty()
            val sizeBytes = (obj["size_bytes"] as? Long) ?: (obj["size_bytes"] as? Int)?.toLong() ?: 0L
            val signingCertSha256 = (obj["signing_cert_sha256"] as? String)?.trim()?.lowercase().orEmpty()
            val minSdkRaw = obj["min_sdk"]
            val minSdk = when (minSdkRaw) {
                null -> null
                is Long -> minSdkRaw.toInt()
                is Int -> minSdkRaw
                else -> throw JsonException("min_sdk must be an integer")
            }
            val url = (obj["url"] as? String)?.trim().orEmpty()
            val approved = obj["approved"] as? Boolean ?: false
            if (releaseId.isEmpty() || pkg.isEmpty() || versionCode <= 0L) {
                throw JsonException("kiosk_prerequisites entry missing required release metadata")
            }
            if (forType != "package" && forType != "category") {
                throw JsonException("kiosk_prerequisites for_type must be package or category")
            }
            out.add(
                KioskPrerequisiteRelease(
                    releaseId = releaseId,
                    forType = forType,
                    packageName = pkg,
                    category = category,
                    versionCode = versionCode,
                    sha256 = sha256,
                    sizeBytes = sizeBytes,
                    signingCertSha256 = signingCertSha256,
                    minSdk = minSdk,
                    url = url,
                    approved = approved,
                ),
            )
        }
        return out
    }
}
