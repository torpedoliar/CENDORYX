package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** The SHA-256 the executor trusts must match the server's hashing byte for byte. */
class ApkDigestTest {
    @get:Rule val tmp = TemporaryFolder()

    @Test fun hashesKnownVectors() {
        val f = tmp.newFile("app.apk")
        f.writeText("abc")
        assertEquals("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", ApkDigest.sha256Hex(f))
        val empty = tmp.newFile("empty.apk")
        assertEquals("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", ApkDigest.sha256Hex(empty))
    }

    @Test fun hashesABinaryFile() {
        val f = tmp.newFile("binary.apk")
        f.writeBytes(ByteArray(9000) { (it % 251).toByte() })
        assertEquals(64, ApkDigest.sha256Hex(f).length)
    }
}
