package id.cendoryx.agent.core

import java.io.IOException

/**
 * [AgentApi] on top of [HttpTransport]. The transport is a seam so this class stays
 * JVM-testable and the Android build keeps using HttpURLConnection (no third-party stack).
 */
class HttpAgentApi(
    private val transport: HttpTransport,
    private val serverUrl: String,
    agentVersion: String,
    private val userAgent: String = "CendoryxAgent/" + agentVersion,
) : AgentApi {
    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> {
        val request = EnrollmentRequestBuilder.build(EnrollmentConfig(serverUrl, token), facts)
        return call(request) { response ->
            when (val result = EnrollmentRequestBuilder.interpret(response)) {
                is EnrollmentResult.Enrolled -> AgentResponse.Success(
                    EnrollmentGrant(
                        result.response.toCredential(),
                        result.response.rotated,
                        clientCertificate = result.response.clientCertificate,
                        certificateExpiresAtEpochMs = result.response.certificateExpiresAtEpochMs,
                    ),
                )
                is EnrollmentResult.Rejected -> AgentResponse.Unauthorized(result.status)
                is EnrollmentResult.Retryable -> AgentResponse.Retryable(0, result.reason)
                is EnrollmentResult.Failed -> AgentResponse.Rejected(0, result.reason)
            }
        }
    }

    /** Asks for the attestation nonce before the key is created (ADR 0032 §2). */
    fun beginEnrollment(token: String): AgentResponse<AgentWire.EnrollmentChallenge> =
        call(AgentWire.beginEnrollment(serverUrl, token, userAgent), AgentWire::interpretBegin)

    override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> =
        call(AgentWire.heartbeat(serverUrl, credential, facts, userAgent), AgentWire::interpretHeartbeat)

    override fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?> =
        call(AgentWire.fetchPolicy(serverUrl, credential, userAgent), AgentWire::interpretPolicy)

    override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
        call(AgentWire.claimCommands(serverUrl, credential, limit, userAgent), AgentWire::interpretCommands)

    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> =
        call(AgentWire.ack(serverUrl, credential, commandId, ack, userAgent), AgentWire::interpretAck)

    /**
     * Replaces the client certificate with a freshly issued one (ADR 0032 §3). Called by the
     * sync pass when the current certificate nears expiry; the current credential (mTLS
     * certificate in production) authenticates it.
     */
    fun renew(
        credential: String,
        csrDerBase64: String,
        renewalNonce: String? = null,
        attestationChain: String? = null,
    ): AgentResponse<AgentWire.ClientCertificateGrant> =
        call(AgentWire.renew(serverUrl, credential, csrDerBase64, userAgent, renewalNonce, attestationChain), AgentWire::interpretRenew)

    /** Doorbell long-poll: holds up to the requested hold, then reports what moved. */
    fun signal(credential: String, cursor: String?, holdSeconds: Int): AgentResponse<SignalReply> =
        call(AgentWire.signal(serverUrl, credential, cursor, holdSeconds, userAgent), AgentWire::interpretSignal)

    /** Asks for the attestation nonce for a renewed key (ADR 0032 §2/§3). */
    fun beginRenewal(credential: String): AgentResponse<AgentWire.RenewalChallenge> =
        call(AgentWire.beginRenewal(serverUrl, credential, userAgent), AgentWire::interpretRenewBegin)

    /**
     * Streams one catalog APK (Fase 2) into [dest] and verifies its SHA-256 before the
     * executor may install it. A mismatch deletes the file and refuses — an install that
     * cannot be verified must never start.
     */
    fun downloadApk(
        credential: String,
        path: String,
        dest: java.io.File,
        expectedSha256: String,
        maxBytes: Long,
        partialDir: java.io.File? = null,
    ): AgentResponse<Unit> {
        val dir = partialDir ?: dest.parentFile
        val partial = if (dir != null) ResumableDownloads.partialFile(dir, expectedSha256) else null
        if (dir != null && partial != null) ResumableDownloads.prune(dir, exclude = partial)
        if (partial != null && partial.isFile && partial.length() == maxBytes && maxBytes > 0L) {
            val actual = try {
                ApkDigest.sha256Hex(partial)
            } catch (_: java.io.IOException) {
                null
            }
            if (actual != null && actual.equals(expectedSha256, ignoreCase = true)) {
                return try {
                    if (partial.absolutePath != dest.absolutePath) {
                        ResumableDownloads.moveIntoPlace(partial, dest)
                    }
                    AgentResponse.Success(Unit)
                } catch (e: java.io.IOException) {
                    dest.delete()
                    AgentResponse.Retryable(0, "download I/O: " + (e.message ?: e.javaClass.simpleName))
                }
            }
            partial.delete()
        }
        val downloadTarget = partial ?: dest
        return try {
            val copied = transport.download(
                AgentWire.downloadApk(serverUrl, credential, path, userAgent),
                downloadTarget,
                maxBytes,
                expectedSha256,
            )
            val kind = if (path.startsWith("/v1/agent/files/")) "file" else "apk"
            if (copied <= 0) {
                downloadTarget.delete()
                dest.delete()
                AgentResponse.Rejected(0, "empty $kind")
            } else {
                val actual = ApkDigest.sha256Hex(downloadTarget)
                if (!actual.equals(expectedSha256, ignoreCase = true)) {
                    downloadTarget.delete()
                    dest.delete()
                    AgentResponse.Rejected(0, "$kind hash mismatch")
                } else {
                    if (downloadTarget.absolutePath != dest.absolutePath) {
                        ResumableDownloads.moveIntoPlace(downloadTarget, dest)
                    }
                    AgentResponse.Success(Unit)
                }
            }
        } catch (e: java.io.IOException) {
            // Keep partial bytes so the next attempt can resume; never leave an incomplete dest.
            dest.delete()
            AgentResponse.Retryable(0, "download I/O: " + (e.message ?: e.javaClass.simpleName))
        }
    }

    /** Replaces the server's application-inventory snapshot for this device. */
    fun reportInventory(credential: String, apps: List<InstalledApp>): AgentResponse<Int> =
        call(AgentWire.inventory(serverUrl, credential, apps, userAgent), AgentWire::interpretInventory)

    fun reportManagedConfigSchemas(credential: String, schemas: List<Map<String, Any?>>): AgentResponse<Unit> =
        call(HttpRequest(
            method = "POST",
            url = "$serverUrl/v1/agent/managed-config/schemas",
            headers = mapOf("Content-Type" to AgentWire.CONTENT_TYPE, "User-Agent" to userAgent, "Authorization" to "Bearer $credential"),
            body = Json.encode(mapOf("schemas" to schemas)),
        )) { response ->
            if (response.status == 204) AgentResponse.Success(Unit)
            else AgentResponse.Rejected(response.status, "schema report not accepted")
        }

    /** Uploads one outbox batch; dispositions decide what the agent may forget, the watermark drives recovery. */
    fun uploadEvents(credential: String, events: List<OutboxEvent>): AgentResponse<UploadReply> =
        call(AgentWire.uploadEvents(serverUrl, credential, events, userAgent), AgentWire::interpretUpload)

    private fun <T> call(request: HttpRequest, interpret: (HttpResponse) -> AgentResponse<T>): AgentResponse<T> =
        try {
            interpret(transport.execute(request))
        } catch (e: IOException) {
            AgentResponse.Retryable(0, "I/O: " + (e.message ?: e.javaClass.simpleName))
        }
}
