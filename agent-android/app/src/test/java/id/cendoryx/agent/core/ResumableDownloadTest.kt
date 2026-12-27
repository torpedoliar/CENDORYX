package id.cendoryx.agent.core

import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.io.OutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketException
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class ResumableDownloadTest {
    @get:Rule val tmp = TemporaryFolder()

    private class RawRequest(val method: String, val path: String, val headers: Map<String, String>) {
        fun header(name: String): String? = headers.entries.firstOrNull { it.key.equals(name, ignoreCase = true) }?.value
    }

    private lateinit var server: ServerSocket
    private lateinit var acceptThread: Thread
    private val running = AtomicBoolean(true)
    private lateinit var baseUrl: String
    @Volatile private var handler: (RawRequest, OutputStream) -> Unit = { _, out ->
        send(out, 404, "Not Found", emptyMap(), ByteArray(0))
    }
    private val path = "/v1/agent/files/0000000000000000000000000000000000000000000000000000000000000001"

    @Before fun setUp() {
        server = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
        baseUrl = "http://127.0.0.1:${server.localPort}"
        running.set(true)
        acceptThread = Thread {
            while (running.get()) {
                val socket: Socket = try {
                    server.accept()
                } catch (_: SocketException) {
                    break
                }
                socket.soTimeout = 5_000
                try {
                    socket.use { s ->
                        val reader = BufferedReader(InputStreamReader(s.getInputStream(), Charsets.ISO_8859_1))
                        val requestLine = reader.readLine() ?: return@use
                        val parts = requestLine.split(" ")
                        val headers = linkedMapOf<String, String>()
                        while (true) {
                            val line = reader.readLine() ?: break
                            if (line.isEmpty()) break
                            val idx = line.indexOf(':')
                            if (idx > 0) headers[line.substring(0, idx).trim()] = line.substring(idx + 1).trim()
                        }
                        val req = RawRequest(parts.getOrElse(0) { "GET" }, parts.getOrElse(1) { "/" }, headers)
                        handler(req, s.getOutputStream())
                        s.getOutputStream().flush()
                    }
                } catch (_: Exception) {
                    // Test sockets may drop intentionally.
                }
            }
        }.apply { isDaemon = true; start() }
    }

    @After fun tearDown() {
        running.set(false)
        runCatching { server.close() }
        acceptThread.join(2_000)
    }

    private fun send(
        out: OutputStream,
        status: Int,
        reason: String,
        headers: Map<String, String>,
        body: ByteArray,
        announcedContentLength: Long = body.size.toLong(),
    ) {
        val sb = StringBuilder()
        sb.append("HTTP/1.1 ").append(status).append(' ').append(reason).append("\r\n")
        if (announcedContentLength >= 0L) {
            sb.append("Content-Length: ").append(announcedContentLength).append("\r\n")
        }
        sb.append("Connection: close\r\n")
        headers.forEach { (k, v) -> sb.append(k).append(": ").append(v).append("\r\n") }
        sb.append("\r\n")
        out.write(sb.toString().toByteArray(Charsets.ISO_8859_1))
        if (body.isNotEmpty()) out.write(body)
        out.flush()
    }

    private fun sha256(bytes: ByteArray): String {
        val f = tmp.newFile()
        f.writeBytes(bytes)
        return ApkDigest.sha256Hex(f)
    }

    private fun api(): HttpAgentApi =
        HttpAgentApi(UrlConnectionTransport(connectTimeoutMs = 5_000, readTimeoutMs = 5_000), baseUrl, "1.0")

    private fun partialDir(): File = File(tmp.root, "partials").apply { mkdirs() }

    @Test fun resumesAfterMidStreamDropUsingRangeAndIfRange() {
        val payload = ByteArray(20_000) { (it * 31 + 7).toByte() }
        val expectedSha = sha256(payload)
        val cutAt = 6_000
        val attempts = AtomicInteger(0)
        val seenRanges = mutableListOf<String?>()
        val seenIfRanges = mutableListOf<String?>()

        handler = { req, out ->
            val n = attempts.incrementAndGet()
            seenRanges += req.header("Range")
            seenIfRanges += req.header("If-Range")
            if (n == 1) {
                send(
                    out,
                    200,
                    "OK",
                    mapOf("ETag" to "\"$expectedSha\"", "X-Cendoryx-Sha256" to expectedSha),
                    payload.copyOfRange(0, cutAt),
                    announcedContentLength = payload.size.toLong(),
                )
            } else {
                val start = req.header("Range")?.removePrefix("bytes=")?.removeSuffix("-")?.toInt() ?: 0
                val rest = payload.copyOfRange(start, payload.size)
                send(
                    out,
                    206,
                    "Partial Content",
                    mapOf(
                        "ETag" to "\"$expectedSha\"",
                        "X-Cendoryx-Sha256" to expectedSha,
                        "Content-Range" to "bytes $start-${payload.size - 1}/${payload.size}",
                    ),
                    rest,
                )
            }
        }

        val pDir = partialDir()
        val dest = File(tmp.root, "app.apk")
        val first = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("expected Retryable after drop, got $first", first is AgentResponse.Retryable)
        assertFalse("dest must not exist while incomplete", dest.exists())
        val partial = File(pDir, "$expectedSha.part")
        assertTrue("partial must be kept after drop", partial.exists())
        assertEquals(cutAt.toLong(), partial.length())

        val second = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("expected Success on resume, got $second", second is AgentResponse.Success)
        assertArrayEquals(payload, dest.readBytes())
        assertFalse("partial must be gone after completion", partial.exists())
        assertEquals(listOf(null, "bytes=$cutAt-"), seenRanges)
        assertEquals(listOf(null, "\"$expectedSha\""), seenIfRanges)
    }

    @Test fun serverReturning200RewritesFromScratchWithoutAppending() {
        val payload = "0123456789abcdef".repeat(200).toByteArray()
        val expectedSha = sha256(payload)
        val pDir = partialDir()
        val partial = File(pDir, "$expectedSha.part").apply { writeBytes("stale-prefix".toByteArray()) }

        handler = { _, out ->
            send(
                out,
                200,
                "OK",
                mapOf("ETag" to "\"$expectedSha\"", "X-Cendoryx-Sha256" to expectedSha),
                payload,
            )
        }

        val dest = File(tmp.root, "full.bin")
        val res = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("old server 200 must succeed cleanly, got $res", res is AgentResponse.Success)
        assertArrayEquals(payload, dest.readBytes())
        assertFalse(partial.exists())
    }

    @Test fun http416DeletesPartialAndAllowsFreshRetry() {
        val payload = "fresh-file-after-416".toByteArray()
        val expectedSha = sha256(payload)
        val pDir = partialDir()
        val partial = File(pDir, "$expectedSha.part").apply { writeBytes(ByteArray(payload.size)) }
        val attempts = AtomicInteger(0)

        handler = { _, out ->
            if (attempts.incrementAndGet() == 1) {
                send(out, 416, "Range Not Satisfiable", emptyMap(), ByteArray(0))
            } else {
                send(
                    out,
                    200,
                    "OK",
                    mapOf("ETag" to "\"$expectedSha\"", "X-Cendoryx-Sha256" to expectedSha),
                    payload,
                )
            }
        }

        val dest = File(tmp.root, "after416.bin")
        val first = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("416 should return Retryable, got $first", first is AgentResponse.Retryable)
        assertFalse("416 must delete partial", partial.exists())
        assertFalse(dest.exists())

        val second = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("fresh retry after 416 must succeed, got $second", second is AgentResponse.Success)
        assertArrayEquals(payload, dest.readBytes())
    }

    @Test fun hashMismatchOnResumedFileDeletesPartialAndDest() {
        val payload = "corrupted-content-0123456789".toByteArray()
        val wrongSha = "a".repeat(64)
        val pDir = partialDir()
        val partial = File(pDir, "$wrongSha.part").apply { writeBytes(payload.copyOfRange(0, 10)) }

        handler = { _, out ->
            send(
                out,
                206,
                "Partial Content",
                mapOf("Content-Range" to "bytes 10-${payload.size - 1}/${payload.size}"),
                payload.copyOfRange(10, payload.size),
            )
        }

        val dest = File(tmp.root, "bad.apk")
        val res = api().downloadApk("tok", path, dest, wrongSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("hash mismatch must reject, got $res", res is AgentResponse.Rejected)
        assertFalse("partial must be deleted on hash mismatch", partial.exists())
        assertFalse("dest must not survive hash mismatch", dest.exists())
    }

    @Test fun changedExpectedShaStartsFreshWithoutSplicingOldPartial() {
        val oldPayload = "old-release-bytes".toByteArray()
        val oldSha = sha256(oldPayload)
        val newPayload = "brand-new-release-bytes-v2".toByteArray()
        val newSha = sha256(newPayload)
        val pDir = partialDir()
        File(pDir, "$oldSha.part").apply { writeBytes(oldPayload.copyOfRange(0, 8)) }
        var seenRange: String? = "UNSET"

        handler = { req, out ->
            seenRange = req.header("Range")
            send(
                out,
                200,
                "OK",
                mapOf("ETag" to "\"$newSha\"", "X-Cendoryx-Sha256" to newSha),
                newPayload,
            )
        }

        val dest = File(tmp.root, "v2.apk")
        val res = api().downloadApk("tok", path, dest, newSha, newPayload.size.toLong(), partialDir = pDir)
        assertTrue("changed sha download must succeed, got $res", res is AgentResponse.Success)
        assertEquals(null, seenRange)
        assertArrayEquals(newPayload, dest.readBytes())
        assertFalse(File(pDir, "$newSha.part").exists())
    }

    @Test fun mismatchedContentRangeDeletesPartialAndRefusesSplice() {
        val payload = "0123456789abcdef".toByteArray()
        val expectedSha = sha256(payload)
        val pDir = partialDir()
        val partial = File(pDir, "$expectedSha.part").apply { writeBytes(payload.copyOfRange(0, 8)) }

        handler = { _, out ->
            send(
                out,
                206,
                "Partial Content",
                mapOf("Content-Range" to "bytes 4-15/16"),
                payload.copyOfRange(4, 16),
            )
        }

        val dest = File(tmp.root, "bad-range.bin")
        val res = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("bad Content-Range must fail, got $res", res is AgentResponse.Retryable)
        assertFalse("partial must be deleted on bad Content-Range", partial.exists())
        assertFalse(dest.exists())
    }

    @Test fun partialBytesCountTowardMaxSizeBound() {
        val expectedSha = "b".repeat(64)
        val pDir = partialDir()
        val partial = File(pDir, "$expectedSha.part").apply { writeBytes(ByteArray(600)) }

        handler = { _, out ->
            send(
                out,
                206,
                "Partial Content",
                mapOf("Content-Range" to "bytes 600-1199/1200"),
                ByteArray(600),
            )
        }

        val dest = File(tmp.root, "too-big.bin")
        val res = api().downloadApk("tok", path, dest, expectedSha, maxBytes = 1000L, partialDir = pDir)
        assertTrue("combined partial+body over maxBytes must fail, got $res", res is AgentResponse.Retryable)
        assertFalse("oversized partial must be deleted", partial.exists())
        assertFalse(dest.exists())
    }

    @Test fun stalePartialsArePrunedBeforeDownload() {
        val payload = "keep-me".toByteArray()
        val expectedSha = sha256(payload)
        val pDir = partialDir()
        val stale = File(pDir, "${"c".repeat(64)}.part").apply {
            writeBytes(ByteArray(16))
            setLastModified(System.currentTimeMillis() - ResumableDownloads.PARTIAL_MAX_AGE_MS - 60_000L)
        }
        val active = File(pDir, "$expectedSha.part").apply {
            writeBytes(payload.copyOfRange(0, 3))
            setLastModified(System.currentTimeMillis())
        }

        handler = { _, out ->
            send(
                out,
                206,
                "Partial Content",
                mapOf("Content-Range" to "bytes 3-${payload.size - 1}/${payload.size}"),
                payload.copyOfRange(3, payload.size),
            )
        }

        val dest = File(tmp.root, "pruned.bin")
        val res = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue(res is AgentResponse.Success)
        assertFalse("stale partial must be cleaned", stale.exists())
        assertFalse(active.exists())
        assertArrayEquals(payload, dest.readBytes())
    }

    @Test fun completePartialMatchingSizeBytesSkipsServerRequest() {
        val payload = "already-complete-download-bytes".toByteArray()
        val expectedSha = sha256(payload)
        val pDir = partialDir()
        val partial = File(pDir, "$expectedSha.part").apply { writeBytes(payload) }
        val requests = AtomicInteger(0)

        handler = { _, out ->
            requests.incrementAndGet()
            send(out, 500, "Should Not Be Called", emptyMap(), ByteArray(0))
        }

        val dest = File(tmp.root, "complete.apk")
        val res = api().downloadApk("tok", path, dest, expectedSha, payload.size.toLong(), partialDir = pDir)
        assertTrue("complete partial must succeed without network, got $res", res is AgentResponse.Success)
        assertEquals("server must not be hit when partial is already complete", 0, requests.get())
        assertArrayEquals(payload, dest.readBytes())
        assertFalse("partial must be moved out", partial.exists())
    }
}
