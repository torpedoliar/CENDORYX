package id.cendoryx.agent.core

/** Facts the agent reports about itself at enrollment. Collected by the Android layer. */
data class DeviceFacts(
    val manufacturer: String,
    val model: String,
    val sdkInt: Int,
    val osRelease: String,
    val agentVersion: String,
    /** Null when unavailable (serial needs Device Owner + READ_PHONE_STATE on 29+). */
    val serialNumber: String? = null,
)

/** Transport-neutral HTTP request so the builder can be asserted on the JVM. */
data class HttpRequest(
    val method: String,
    val url: String,
    val headers: Map<String, String>,
    val body: String,
) {
    override fun toString(): String = "HttpRequest($method $url, headers=${headers.keys}, body=<${body.length} bytes>)"
}

data class HttpResponse(val status: Int, val body: String)

data class EnrollmentResponse(
    val deviceId: String,
    val tenantId: String?,
    val heartbeatIntervalSeconds: Long?,
)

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
 * Builds the enrollment call. The path and body shape are PROVISIONAL until the
 * agent-server protocol ADR (stream F) and the enrollment endpoint (stream C)
 * land; they are isolated here so only this file changes.
 */
object EnrollmentRequestBuilder {
    const val ENROLL_PATH = "/v1/agent/enroll"
    const val CONTENT_TYPE = "application/json; charset=utf-8"

    fun build(config: EnrollmentConfig, facts: DeviceFacts): HttpRequest {
        val device = linkedMapOf<String, Any?>(
            "manufacturer" to facts.manufacturer,
            "model" to facts.model,
            "android_sdk_int" to facts.sdkInt,
            "android_release" to facts.osRelease,
            "agent_version" to facts.agentVersion,
        )
        facts.serialNumber?.takeIf { it.isNotBlank() }?.let { device["serial_number"] = it }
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
        val obj = try { Json.parseObject(body) } catch (e: JsonException) {
            return EnrollmentResult.Failed("malformed response: " + e.message)
        }
        val deviceId = (obj["device_id"] as? String)?.takeIf { it.isNotBlank() }
            ?: return EnrollmentResult.Failed("response without device_id")
        val interval = (obj["heartbeat_interval_seconds"] as? Long)?.takeIf { it > 0 }
        return EnrollmentResult.Enrolled(EnrollmentResponse(deviceId, obj["tenant_id"] as? String, interval))
    }
}
