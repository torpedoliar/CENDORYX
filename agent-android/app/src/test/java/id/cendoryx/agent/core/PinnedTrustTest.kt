package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.util.Base64

/**
 * SPKI pinning (ADR 0032 §4): parsing, chain matching, and the fail-closed trust manager.
 * The two fixture certificates are fixed self-signed RSA certs generated once with openssl
 * (different keys); their pins are stable, so the assertions cannot drift silently.
 */
class PinnedTrustTest {
    private val fixturePins = Pair(
        "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
        "uv5+UWH320eUqJrZlUwU1MQau2bWO78/Te5UnkEvV+8=",
    )

    private fun certOf(pemBody: String): X509Certificate {
        val der = Base64.getMimeDecoder().decode(pemBody.replace("\n", "").replace("\r", ""))
        return CertificateFactory.getInstance("X.509").generateCertificate(der.inputStream()) as X509Certificate
    }

    private fun certA(): X509Certificate = certOf(FIXTURE_A)
    private fun certB(): X509Certificate = certOf(FIXTURE_B)

    @Test fun pinOfMatchesTheKnownFixturePins() {
        assertEquals(fixturePins.first, PinnedTrust.pinOf(certA()))
        assertEquals(fixturePins.second, PinnedTrust.pinOf(certB()))
    }

    @Test fun parsePinsAcceptsStandardAndUrlSafeBase64() {
        val standard = PinnedTrust.parsePins(fixturePins.first)
        assertEquals(1, standard.size)
        val urlSafe = PinnedTrust.parsePins(fixturePins.first.replace('/', '_').replace('+', '-').trimEnd('='))
        assertEquals(1, urlSafe.size)
        assertEquals(32, standard[0].size)
        // Both spellings decode to the same raw pin.
        assertTrue(standard[0].contentEquals(urlSafe[0]))
    }

    @Test fun parsePinsDeduplicatesAndCapsAtThree() {
        val one = PinnedTrust.parsePins("${fixturePins.first}, ${fixturePins.first}")
        assertEquals(1, one.size)
        val two = PinnedTrust.parsePins("${fixturePins.first},${fixturePins.second}")
        assertEquals(2, two.size)
        val three = PinnedTrust.parsePins("${fixturePins.first},${fixturePins.second},${"A".repeat(43)}=")
        assertEquals(3, three.size)
        assertThrows(IllegalArgumentException::class.java) {
            PinnedTrust.parsePins("${fixturePins.first},${fixturePins.second},${"A".repeat(43)}=,${"B".repeat(43)}=")
        }
    }

    @Test fun parsePinsRejectsGarbage() {
        assertThrows(IllegalArgumentException::class.java) { PinnedTrust.parsePins("not-base64!!") }
        // base64 of the wrong length decodes but is not a SHA-256 digest
        assertThrows(IllegalArgumentException::class.java) { PinnedTrust.parsePins("AAAA") }
        assertEquals(0, PinnedTrust.parsePins(null).size)
        assertEquals(0, PinnedTrust.parsePins("").size)
    }

    @Test fun verifyAcceptsThePinnedChainAndRejectsOthers() {
        val pins = PinnedTrust.parsePins(fixturePins.first)
        assertTrue(PinnedTrust.verify(arrayOf(certA()), pins))
        assertFalse("an unpinned key must not match", PinnedTrust.verify(arrayOf(certB()), pins))
        assertFalse(PinnedTrust.verify(arrayOf(certA()), emptyList()))
    }

    @Test fun sslContextWithoutPinsIsNullAndWithPinsIsUsable() {
        assertNull(PinnedTrust.sslContext(emptyList()))
        assertNull(PinnedTrust.trustManager(emptyList()))
        val ctx = PinnedTrust.sslContext(PinnedTrust.parsePins(fixturePins.first))
        assertNotNull(ctx)
        assertEquals("TLS", ctx!!.protocol)
    }

    @Test fun trustManagerAcceptsThePinnedChainOnly() {
        val trust = PinnedTrust.trustManager(PinnedTrust.parsePins(fixturePins.first))!!
        trust.checkServerTrusted(arrayOf(certA()), "RSA")
        var rejected = false
        try {
            trust.checkServerTrusted(arrayOf(certB()), "RSA")
        } catch (e: CertificateException) {
            rejected = true
        }
        assertTrue("an unpinned chain must fail closed", rejected)
        var emptyRejected = false
        try {
            trust.checkServerTrusted(arrayOf(), "RSA")
        } catch (e: CertificateException) {
            emptyRejected = true
        }
        assertTrue(emptyRejected)
        var clientRejected = false
        try {
            trust.checkClientTrusted(arrayOf(certA()), "RSA")
        } catch (e: CertificateException) {
            clientRejected = true
        }
        assertTrue("no client leaf installed: everything must be refused", clientRejected)

        // With the issued leaf installed, the agent's own mTLS chain is the one thing that
        // may pass checkClientTrusted (Android validates the local chain in the handshake).
        val withClient = PinnedTrust.trustManager(PinnedTrust.parsePins(fixturePins.first), certA())!!
        withClient.checkClientTrusted(arrayOf(certA()), "RSA")
        var wrongLeafRejected = false
        try {
            withClient.checkClientTrusted(arrayOf(certB()), "RSA")
        } catch (e: CertificateException) {
            wrongLeafRejected = true
        }
        assertTrue("a different client chain must not pass", wrongLeafRejected)
    }

    @Test fun clientLeafOfParsesTheStoredPemAndRejectsGarbage() {
        val pem = "-----BEGIN CERTIFICATE-----\n" +
            java.util.Base64.getMimeEncoder(64, "\n".toByteArray()).encodeToString(certA().encoded) +
            "\n-----END CERTIFICATE-----\n"
        val leaf = PinnedTrust.clientLeafOf(pem)
        assertTrue(leaf!!.encoded.contentEquals(certA().encoded))
        assertTrue(PinnedTrust.clientLeafOf(null) == null)
        assertTrue(PinnedTrust.clientLeafOf("") == null)
        assertTrue(PinnedTrust.clientLeafOf("not a pem") == null)
    }

    @Test fun trustManagerAcceptsEitherOfTwoPins() {
        val trust = PinnedTrust.trustManager(PinnedTrust.parsePins("${fixturePins.first},${fixturePins.second}"))!!
        trust.checkServerTrusted(arrayOf(certA()), "RSA")
        trust.checkServerTrusted(arrayOf(certB()), "RSA")
    }

    private companion object {
        // Generated once: openssl req -x509 -newkey rsa:2048 -nodes -days 3650
        //   A: CN=cendoryx-dev-test, B: CN=cendoryx-other-test (different keys).
        private const val FIXTURE_A =
            "MIIDGTCCAgGgAwIBAgIUUBBIDOZxX1AdzUpVnrKJntd/bfowDQYJKoZIhvcNAQEL" +
            "BQAwHDEaMBgGA1UEAwwRY2VuZG9yeXgtZGV2LXRlc3QwHhcNMjYxMTAyMjM0ODE2" +
            "WhcNMzYxMDMwMjM0ODE2WjAcMRowGAYDVQQDDBFjZW5kb3J5eC1kZXYtdGVzdDCC" +
            "ASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoCggEBANeq4/gj1yVejnY7RbvNjxlG" +
            "aXwQqSeURqOojudic+xbkT6koK0NHC1N80/Zz/N6PWXbzVpG8+K0mPrhjlVJrdb4" +
            "HLcWk7224CTOZ13jWca24cab0CXStVW8IKRPyIz3eGeA/tLYEPLbWqMnT1SWyQTU" +
            "JLSDMrTDSwiAtvDw3H+r6hZAEM5cnbzQynO61nb0/kHJhTQAo9aqfofa3Kay7z1L" +
            "xy9H4ihNXgSxeb/Ug//8WpjYZ6G9IEbqfSbCBcFFbG7koaCthUHh/hc5NlgYYIlN" +
            "nxj5CSAGsAttNlcyUWhSNhT8msS8uc2X2Lcg6IOCjcSkdeDJHGcxR6lb+ZPKvNUC" +
            "AwEAAaNTMFEwHQYDVR0OBBYEFH7vAowdJKOARTEO67F2ZPvgz1+yMB8GA1UdIwQY" +
            "MBaAFH7vAowdJKOARTEO67F2ZPvgz1+yMA8GA1UdEwEB/wQFMAMBAf8wDQYJKoZI" +
            "hvcNAQELBQADggEBAGsUC4hn//68GgpD63+6z+8SZi29bo0dKVU2UQe2vQgvce67" +
            "ESp75ewAsL7xaU4rNAj20VGxoqm9WmqKnBhK4ZFsbiohsr7esk+1KzfQB0IiMMLw" +
            "Ff/K67gecmDPa6m3f4gxEslajZlZG+lArcEBeiozsrqW546q3JtfELTRwh/keaOd" +
            "e7YWV6JZfjUhoTSTHbjwWzp6oFNECFbkiHTZhgtRAjGxRs4bZRreyMiijPppk6eY" +
            "iEfFAh3Af2lAdhTT03axCnGbwYRpBwgX3TcnzzmARaVaMIntfGFvkU8XsXnJvakH" +
            "WOJB9nvx3ZmA+6BGP8viTzYOgVdMVdQ/i3nGjw8="
        private const val FIXTURE_B =
            "MIIDHTCCAgWgAwIBAgIUMfsW64gm6M5bonGbYO+N78rvOT8wDQYJKoZIhvcNAQEL" +
            "BQAwHjEcMBoGA1UEAwwTY2VuZG9yeXgtb3RoZXItdGVzdDAeFw0yNjExMDIyMzQ5" +
            "MzhaFw0zNjEwMzAyMzQ5MzhaMB4xHDAaBgNVBAMME2NlbmRvcnl4LW90aGVyLXRl" +
            "c3QwggEiMA0GCSqGSIb3DQEBAQUAA4IBDwAwggEKAoIBAQCszO046Z62YJ0adGyb" +
            "4ry9F8z9w0r758OnOCBiNHm/U2Hd/GkFr/WsqqRLgSJ+Gfz4UYHrhktLGSuBRxrR" +
            "kwtBL3FGqyFBxcH8BliwVjurp4ayr8Q145StEALK5wG9LjFjKtd8UaLVz03ws9YH" +
            "IuZN8hnrCFzxX0lRgxivJwi9S9O4fVNR8cr69u8saoLbZfbtvljXsTZoD2uz6y1b" +
            "BS3yMyySLJMoTXnOxlNoBK13F9l2qkwKj39RTKuYXeev5IDgQN1YGEAjrGrOmTab" +
            "GfyrhxGGZe6vBsYR9XV1Jl0NF7yHEFdJ7ILm0JZyReH/wEhGAC4AXA6Jyxzt3Wm6" +
            "npftAgMBAAGjUzBRMB0GA1UdDgQWBBS6IhsAgYxOob+QFMRPFczYnQARuzAfBgNV" +
            "HSMEGDAWgBS6IhsAgYxOob+QFMRPFczYnQARuzAPBgNVHRMBAf8EBTADAQH/MA0G" +
            "CSqGSIb3DQEBCwUAA4IBAQCNPivq2jNOGHY8G+51SDxhpqWQAHgbfy8pLW4I7/WK" +
            "n7anVizi6CIbGhIZTBOxpzc2XJSezjpLFRMbssIlsQVcgDRCbJPmKoypqtP2gMch" +
            "FLYPWDqPFpvu6BHeAnjQAEMFj+NBzBFbJldzxWJei/Mfuku46t55Ob1GCUqfrMdG" +
            "itZTqPqaJ1w8vTK/Cx29B/PB33IS5Ar8rFRPsqP9vsR/hpK1VsVftPdEfMdVv//Y" +
            "GyQwAdmgxFC/BQa4Swu9Xn0KzlH3yztEcJumnZBVDFskNBMDYjlCpZdsKDHt5/sQ" +
            "xo2Z8I5hIUrXoKuzzuGEE5cWuJq+d2bf3kniWe1xzEox"
    }
}
