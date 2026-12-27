package id.cendoryx.agent.core

import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

/** Seam between request building and the network, so the client is JVM-testable. */
fun interface HttpTransport {
    @Throws(IOException::class)
    fun execute(request: HttpRequest): HttpResponse

    /**
     * Streams a 2xx response body into [dest] (at most [maxBytes]) and returns the number of
     * bytes written. The default refuses so a one-liner fake stays enough for the JSON
     * paths; the real transport implements it for APK downloads, where buffering the body
     * as a String would corrupt a binary file.
     */
    @Throws(IOException::class)
    fun download(request: HttpRequest, dest: java.io.File, maxBytes: Long): Long =
        throw IOException("this transport cannot stream downloads")

    /** Resumable variant: callers pass the partial file keyed by [expectedSha256]. */
    @Throws(IOException::class)
    fun download(request: HttpRequest, dest: java.io.File, maxBytes: Long, expectedSha256: String): Long =
        download(request, dest, maxBytes)
}

/** HttpURLConnection transport (no third-party HTTP stack in the skeleton). */
class UrlConnectionTransport(
    private val connectTimeoutMs: Int = 15_000,
    private val readTimeoutMs: Int = 30_000,
    private val maxBodyBytes: Int = 64 * 1024,
    /**
     * When set, https connections trust only the pinned Cendoryx CA (ADR 0032 §4);
     * hostname verification stays the platform default. Null keeps the system defaults,
     * which is only acceptable for the dev cleartext path.
     */
    private val pinnedSslContext: javax.net.ssl.SSLContext? = null,
) : HttpTransport {
    override fun execute(request: HttpRequest): HttpResponse {
        val conn = URL(request.url).openConnection() as HttpURLConnection
        val wakeHandle = if (request.wakeable) {
            DoorbellWake.attach(java.io.Closeable { conn.disconnect() })
                ?: run {
                    DoorbellWake.recordSkippedForWake()
                    throw IOException("doorbell hold skipped: a local wake is pending")
                }
        } else null
        try {
            conn.requestMethod = request.method
            conn.connectTimeout = connectTimeoutMs
            conn.readTimeout = request.readTimeoutOverrideMs ?: readTimeoutMs
            conn.instanceFollowRedirects = false // never replay the bearer token to another host
            conn.useCaches = false
            if (conn is javax.net.ssl.HttpsURLConnection) {
                val ctx = pinnedSslContext
                    ?: throw IOException("https requires pinned Cendoryx CA anchors (no TOFU)")
                conn.sslSocketFactory = ctx.socketFactory
            }
            request.headers.forEach { (k, v) -> conn.setRequestProperty(k, v) }
            val bytes = request.body.toByteArray(Charsets.UTF_8)
            // A bodyless request (GET /v1/agent/commands) must not open an output stream:
            // HttpURLConnection would send a GET with a body, which some proxies reject.
            if (bytes.isNotEmpty()) {
                conn.doOutput = true
                conn.setFixedLengthStreamingMode(bytes.size)
                conn.outputStream.use { it.write(bytes) }
            }
            val status = conn.responseCode
            val stream = if (status >= 400) conn.errorStream else conn.inputStream
            val body = stream?.use { s ->
                val buf = s.readNBytesCompat(maxBodyBytes + 1)
                if (buf.size > maxBodyBytes) throw IOException("response body too large")
                String(buf, Charsets.UTF_8)
            } ?: ""
            return HttpResponse(status, body)
        } finally {
            if (request.wakeable) DoorbellWake.detach(wakeHandle)
            conn.disconnect()
        }
    }

    override fun download(request: HttpRequest, dest: java.io.File, maxBytes: Long): Long =
        downloadInternal(request, dest, maxBytes, expectedSha256 = null)

    override fun download(request: HttpRequest, dest: java.io.File, maxBytes: Long, expectedSha256: String): Long =
        downloadInternal(request, dest, maxBytes, expectedSha256 = ResumableDownloads.normalizeSha256(expectedSha256))

    private class DownloadSizeExceededException : IOException("download exceeds the size bound")

    private fun downloadInternal(request: HttpRequest, dest: java.io.File, maxBytes: Long, expectedSha256: String?): Long {
        if (expectedSha256 != null) {
            dest.parentFile?.let { if (!it.exists()) it.mkdirs() }
        }
        var offset = if (expectedSha256 != null && dest.isFile) dest.length() else 0L
        if (expectedSha256 != null && offset > maxBytes) {
            dest.delete()
            offset = 0L
        }
        val conn = URL(request.url).openConnection() as HttpURLConnection
        try {
            conn.requestMethod = request.method
            conn.connectTimeout = connectTimeoutMs
            conn.readTimeout = request.readTimeoutOverrideMs ?: readTimeoutMs
            conn.instanceFollowRedirects = false
            conn.useCaches = false
            if (conn is javax.net.ssl.HttpsURLConnection) {
                val ctx = pinnedSslContext
                    ?: throw IOException("https requires pinned Cendoryx CA anchors (no TOFU)")
                conn.sslSocketFactory = ctx.socketFactory
            }
            request.headers.forEach { (k, v) -> conn.setRequestProperty(k, v) }
            // Keep byte offsets exact for Range/Content-Range and Content-Length checks.
            conn.setRequestProperty("Accept-Encoding", "identity")
            if (expectedSha256 != null && offset > 0L) {
                conn.setRequestProperty("Range", "bytes=$offset-")
                conn.setRequestProperty("If-Range", "\"$expectedSha256\"")
            }
            val status = conn.responseCode
            if (status == HttpURLConnection.HTTP_PARTIAL) {
                if (expectedSha256 == null || offset <= 0L) {
                    dest.delete()
                    conn.inputStream?.close()
                    throw IOException("unexpected HTTP 206")
                }
                val range = ResumableDownloads.validatePartialResponse(
                    offset = offset,
                    maxBytes = maxBytes,
                    expectedSha = expectedSha256,
                    contentRangeHeader = conn.getHeaderField("Content-Range"),
                    serverShaHeader = conn.getHeaderField("X-Cendoryx-Sha256"),
                ) ?: run {
                    dest.delete()
                    conn.inputStream?.close()
                    throw IOException("invalid Content-Range or sha256")
                }
                val expectedTotal = range.completeLength
                    ?: conn.contentLengthLong.takeIf { it >= 0L }?.let { offset + it }
                return streamToFile(conn, dest, append = true, startTotal = offset, maxBytes = maxBytes, expectedTotal = expectedTotal)
            }
            if (status == 416) {
                if (expectedSha256 != null) dest.delete()
                conn.errorStream?.close()
                throw IOException("HTTP 416")
            }
            if (status < 200 || status > 299) {
                conn.errorStream?.close()
                throw IOException("HTTP " + status)
            }
            val expectedTotal = conn.contentLengthLong.takeIf { it >= 0L }
            return streamToFile(conn, dest, append = false, startTotal = 0L, maxBytes = maxBytes, expectedTotal = expectedTotal)
        } finally {
            conn.disconnect()
        }
    }

    private fun streamToFile(
        conn: HttpURLConnection,
        dest: java.io.File,
        append: Boolean,
        startTotal: Long,
        maxBytes: Long,
        expectedTotal: Long?,
    ): Long {
        if (expectedTotal != null && expectedTotal > maxBytes) {
            dest.delete()
            conn.inputStream?.close()
            throw IOException("download exceeds the size bound")
        }
        var total = startTotal
        try {
            java.io.FileOutputStream(dest, append).use { out ->
                conn.inputStream.use { input ->
                    val chunk = ByteArray(8192)
                    while (true) {
                        val n = input.read(chunk)
                        if (n < 0) break
                        total += n
                        if (total > maxBytes) throw DownloadSizeExceededException()
                        out.write(chunk, 0, n)
                    }
                }
            }
        } catch (e: DownloadSizeExceededException) {
            // Delete only after FileOutputStream has closed (required on Windows).
            dest.delete()
            throw e
        }
        if (expectedTotal != null && total < expectedTotal) {
            throw IOException("incomplete download ($total/$expectedTotal)")
        }
        return total
    }

    // InputStream.readNBytes is API 33+; keep a minSdk-26-safe loop.
    private fun java.io.InputStream.readNBytesCompat(limit: Int): ByteArray {
        val out = java.io.ByteArrayOutputStream()
        val chunk = ByteArray(8192)
        while (out.size() < limit) {
            val n = read(chunk, 0, minOf(chunk.size, limit - out.size()))
            if (n < 0) break
            out.write(chunk, 0, n)
        }
        return out.toByteArray()
    }
}

class EnrollmentClient(private val transport: HttpTransport) {
    /** Blocking; call off the main thread. */
    fun enroll(config: EnrollmentConfig, facts: DeviceFacts): EnrollmentResult {
        val request = EnrollmentRequestBuilder.build(config, facts)
        val response = try {
            transport.execute(request)
        } catch (e: IOException) {
            return EnrollmentResult.Retryable("I/O: " + (e.message ?: e.javaClass.simpleName))
        }
        return EnrollmentRequestBuilder.interpret(response)
    }
}
