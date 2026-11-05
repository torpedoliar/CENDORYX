package id.cendoryx.agent.core

import java.io.File
import java.io.IOException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** The download path must verify the catalog hash before the executor may install. */
class ApkDownloadTest {
    @get:Rule val tmp = TemporaryFolder()

    private class FakeTransport(private val payload: ByteArray) : HttpTransport {
        override fun execute(request: HttpRequest): HttpResponse = HttpResponse(200, "")
        override fun download(request: HttpRequest, dest: File, maxBytes: Long): Long {
            if (payload.size.toLong() > maxBytes) throw IOException("download exceeds the size bound")
            dest.writeBytes(payload)
            return payload.size.toLong()
        }
    }

    private fun api(payload: ByteArray) = HttpAgentApi(FakeTransport(payload), "https://mdm.example", "1.0")
    private val path = "/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk"

    @Test fun acceptsAHashMatchingDownload() {
        val bytes = "apk-bytes".toByteArray()
        val sum = ApkDigest.sha256Hex(tmp.newFile("hash-src.apk").apply { writeBytes(bytes) })
        val dest = File(tmp.root, "download.apk")
        val result = api(bytes).downloadApk("secret", path, dest, sum, bytes.size.toLong())
        assertTrue("expected Success, got $result", result is AgentResponse.Success)
        assertEquals(sum, ApkDigest.sha256Hex(dest))
    }

    @Test fun aHashMismatchDeletesTheFileAndRefuses() {
        val bytes = "apk-bytes".toByteArray()
        val dest = File(tmp.root, "download.apk")
        val result = api(bytes).downloadApk("secret", path, dest, "0".repeat(64), bytes.size.toLong())
        assertTrue("expected Rejected, got $result", result is AgentResponse.Rejected)
        assertFalse("an unverifiable download must not survive", dest.exists())
    }

    @Test fun anOversizedStreamFailsWithinTheBound() {
        val dest = File(tmp.root, "download.apk")
        val result = api(ByteArray(4096)).downloadApk("secret", path, dest, "0".repeat(64), 1024)
        assertTrue("expected Retryable, got $result", result is AgentResponse.Retryable)
        assertFalse(dest.exists())
    }
}
