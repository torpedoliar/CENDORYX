package id.cendoryx.agent.core

import java.security.MessageDigest

/** Facts the agent reports about itself at enrollment. Collected by the Android layer. */
data class DeviceFacts(
    val manufacturer: String,
    val model: String,
    val sdkInt: Int,
    val osRelease: String,
    val agentVersion: String,
    /** Null when unavailable (serial needs Device Owner + READ_PHONE_STATE on 29+). */
    val serialNumber: String? = null,
    /** Stable identity minted from the serial; null when the serial cannot be read. */
    val deviceKey: String? = null,
    /** Base64 PKCS#10 for the device's Keystore key, so the server can issue a client cert. */
    val csrDerBase64: String? = null,
    /** Platform-reported key level (software|trusted_environment|strong_box), a claim. */
    val keySecurityLevel: String? = null,
    /** Server-issued attestation nonce, when the server asked for attestation. */
    val enrollmentNonce: String? = null,
    /** PEM attestation chain for the device key, when the server asked for attestation. */
    val attestationChain: String? = null,
)

/**
 * `device_key` is the identity the server idempotency key hangs off (ADR 0033). The agent
 * derives it from the hardware serial exactly as the server's fallback does, so a retry after
 * a lost response rotates the existing device instead of minting a second one. The value is a
 * SHA-256 digest: the serial itself never appears in the key, and the key is not a credential.
 */
object DeviceKey {
    const val PREFIX = "sn-"

    fun derive(serialNumber: String?): String? {
        val serial = serialNumber?.trim().orEmpty()
        if (serial.isEmpty()) return null
        val digest = MessageDigest.getInstance("SHA-256").digest(serial.toByteArray(Charsets.UTF_8))
        val sb = StringBuilder(PREFIX.length + digest.size * 2).append(PREFIX)
        for (b in digest) {
            val v = b.toInt() and 0xFF
            sb.append(HEX[v shr 4]).append(HEX[v and 0x0F])
        }
        return sb.toString()
    }

    private const val HEX = "0123456789abcdef"
}

/** Transport-neutral HTTP request so the builders can be asserted on the JVM. */
data class HttpRequest(
    val method: String,
    val url: String,
    val headers: Map<String, String>,
    val body: String,
    /** Per-request read timeout for long-polls; null keeps the transport default. */
    val readTimeoutOverrideMs: Int? = null,
    /** The doorbell long-poll: [DoorbellWake] may close it to start a pass sooner. */
    val wakeable: Boolean = false,
) {
    override fun toString(): String = "HttpRequest($method $url, headers=${headers.keys}, body=<${body.length} bytes>)"
}

data class HttpResponse(val status: Int, val body: String)

/** The 201 body of POST /v1/agent/enroll, including the credential that must be stored and,
 * when a CSR travelled with the request, the short-lived mTLS client certificate (ADR 0032 §3).
 */
data class EnrollmentResponse(
    val deviceId: String,
    val tenantId: String?,
    val groupId: String?,
    val credential: String,
    val credentialExpiresAtEpochMs: Long?,
    val rotated: Boolean,
    /** PEM client certificate; null when the server did not issue one (no CSR sent). */
    val clientCertificate: String? = null,
    val certificateExpiresAtEpochMs: Long? = null,
) {
    fun toCredential(): AgentCredential =
        AgentCredential(deviceId, tenantId, groupId, credential, credentialExpiresAtEpochMs)

    override fun toString(): String =
        "EnrollmentResponse(device=$deviceId, tenant=$tenantId, group=$groupId, expiresAt=$credentialExpiresAtEpochMs, rotated=$rotated, cert=${clientCertificate != null}, credential=<hidden>)"
}

sealed class EnrollmentResult {
    data class Enrolled(val response: EnrollmentResponse) : EnrollmentResult()
    /** 401/403/404/410: token unknown, revoked, expired or limit reached. Do not retry. */
    data class Rejected(val status: Int) : EnrollmentResult()
    /** 5xx, 408, 429 or I/O failure. Safe to retry with backoff. */
    data class Retryable(val reason: String) : EnrollmentResult()
    /** Anything else, including a 2xx with an unreadable body. */
    data class Failed(val reason: String) : EnrollmentResult()
}

/**
 * Builds the enrollment call. The server accepts both a flat body and this nested
 * `{"device": {...}}` shape (ADR 0033 §7); the nested one is what this agent has always sent,
 * so it stays. Everything secret travels in the Authorization header only.
 */
object EnrollmentRequestBuilder {
    const val ENROLL_PATH = "/v1/agent/enroll"
    const val CONTENT_TYPE = "application/json; charset=utf-8"

    fun build(config: EnrollmentConfig, facts: DeviceFacts): HttpRequest {
        val device = linkedMapOf<String, Any?>(
            "manufacturer" to facts.manufacturer,
            "model" to facts.model,
            "platform" to "android",
            "android_sdk_int" to facts.sdkInt,
            "android_release" to facts.osRelease,
            "agent_version" to facts.agentVersion,
        )
        facts.serialNumber?.takeIf { it.isNotBlank() }?.let { device["serial_number"] = it }
        (facts.deviceKey ?: DeviceKey.derive(facts.serialNumber))?.let { device["device_key"] = it }
        facts.csrDerBase64?.takeIf { it.isNotBlank() }?.let { device["csr_der"] = it }
        facts.keySecurityLevel?.takeIf { it.isNotBlank() }?.let { device["key_security_level"] = it }
        facts.enrollmentNonce?.takeIf { it.isNotBlank() }?.let { device["enrollment_nonce"] = it }
        facts.attestationChain?.takeIf { it.isNotBlank() }?.let { device["attestation_chain"] = it }
        val body = Json.encode(linkedMapOf("device" to device))
        return HttpRequest(
            method = "POST",
            url = config.serverUrl + ENROLL_PATH,
            headers = linkedMapOf(
                // Token travels as a bearer credential, never in the URL (proxy/access logs).
                "Authorization" to "Bearer " + config.token,
                "Content-Type" to CONTENT_TYPE,
                "Accept" to "application/json",
                "User-Agent" to "CendoryxAgent/" + facts.agentVersion + " (Android " + facts.sdkInt + ")",
            ),
            body = body,
        )
    }

    fun interpret(response: HttpResponse): EnrollmentResult = when (response.status) {
        in 200..299 -> parseBody(response.body)
        401, 403, 404, 410 -> EnrollmentResult.Rejected(response.status)
        408, 429, in 500..599 -> EnrollmentResult.Retryable("HTTP " + response.status)
        else -> EnrollmentResult.Failed("HTTP " + response.status)
    }

    private fun parseBody(body: String): EnrollmentResult {
        val obj = try {
            Json.parseObject(body)
        } catch (e: JsonException) {
            return EnrollmentResult.Failed("malformed response: " + e.message)
        }
        val deviceId = (obj["device_id"] as? String)?.takeIf { it.isNotBlank() }
            ?: return EnrollmentResult.Failed("response without device_id")
        // The bearer secret is the identity unless the server issued a client certificate:
        // with mTLS the response blanks `credential` (the bearer was revoked at issuance),
        // so an empty secret next to a certificate is the expected certificate-only shape,
        // and a blank credential WITHOUT one is still a broken response (ADR 0032 §3).
        val certificate = (obj["certificate"] as? String)?.takeIf { it.isNotBlank() }
        val credential = (obj["credential"] as? String)?.takeIf { it.isNotBlank() }
            ?: if (certificate != null) "" else return EnrollmentResult.Failed("response without credential")
        return EnrollmentResult.Enrolled(
            EnrollmentResponse(
                deviceId = deviceId,
                tenantId = (obj["tenant_id"] as? String)?.takeIf { it.isNotBlank() },
                groupId = (obj["group_id"] as? String)?.takeIf { it.isNotBlank() },
                credential = credential,
                credentialExpiresAtEpochMs = AgentWire.parseTimestampMs(obj["credential_expires_at"] as? String),
                rotated = obj["rotated"] as? Boolean ?: false,
                clientCertificate = certificate,
                certificateExpiresAtEpochMs = AgentWire.parseTimestampMs(obj["certificate_expires_at"] as? String),
            ),
        )
    }
}
