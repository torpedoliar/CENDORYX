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

    override fun download(request: HttpRequest, dest: java.io.File, maxBytes: Long): Long {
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
            val status = conn.responseCode
            if (status < 200 || status > 299) {
                conn.errorStream?.close()
                throw IOException("HTTP " + status)
            }
            var total = 0L
            dest.outputStream().use { out ->
                conn.inputStream.use { input ->
                    val chunk = ByteArray(8192)
                    while (true) {
                        val n = input.read(chunk)
                        if (n < 0) break
                        total += n
                        if (total > maxBytes) throw IOException("download exceeds the size bound")
                        out.write(chunk, 0, n)
                    }
                }
            }
            return total
        } finally {
            conn.disconnect()
        }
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
