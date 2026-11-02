package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class EnrollmentConfigTest {
    private val token = "tok_abc123-XYZ.def"
    private fun ok(r: ParseResult): EnrollmentConfig = (r as ParseResult.Ok).config
    private fun err(r: ParseResult): ConfigError = (r as ParseResult.Invalid).error

    @Test fun parsesValidHttpsExtras() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "https://mdm.example.co.id", "token" to token)))
        assertEquals("https://mdm.example.co.id", c.serverUrl)
        assertEquals(token, c.token)
    }

    @Test fun normalizesSchemeHostCaseTrailingSlashAndWhitespace() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "  HTTPS://MDM.Example.co.id:8443/base/  ", "token" to " $token ")))
        assertEquals("https://mdm.example.co.id:8443/base", c.serverUrl)
        assertEquals(token, c.token)
    }

    @Test fun nullOrEmptyBundleIsMissing() {
        assertEquals(ParseResult.Missing, EnrollmentConfig.parse(null))
        assertEquals(ParseResult.Missing, EnrollmentConfig.parse(emptyMap()))
        assertEquals(ParseResult.Missing, EnrollmentConfig.parse(mapOf("unrelated" to "x")))
    }

    @Test fun missingOrBlankFieldsAreReported() {
        assertEquals(ConfigError.SERVER_MISSING, err(EnrollmentConfig.parse(mapOf("token" to token))))
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b"))))
        assertEquals(ConfigError.SERVER_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "  ", "token" to token))))
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b", "token" to ""))))
    }

    @Test fun nonStringValuesAreRejected() {
        assertEquals(ConfigError.SERVER_MISSING, err(EnrollmentConfig.parse(mapOf("server" to 42, "token" to token))))
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b", "token" to 7L))))
    }

    @Test fun cleartextRejectedInRelease() {
        assertEquals(ConfigError.SERVER_NOT_HTTPS, err(EnrollmentConfig.parse(mapOf("server" to "http://mdm.example.co.id", "token" to token))))
        assertEquals(ConfigError.SERVER_NOT_HTTPS, err(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780", "token" to token))))
    }

    @Test fun cleartextAllowedOnlyForDevHostsInDebug() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780", "token" to token), allowCleartextDev = true))
        assertEquals("http://10.0.2.2:18780", c.serverUrl)
        assertEquals(ConfigError.SERVER_NOT_HTTPS,
            err(EnrollmentConfig.parse(mapOf("server" to "http://mdm.example.co.id", "token" to token), allowCleartextDev = true)))
    }

    @Test fun malformedOrUnsafeUrlsAreInvalid() {
        for (bad in listOf("mdm.example.co.id", "ftp://a.b", "https://", "https://user:pw@a.b", "https://a.b/?t=1", "https://a.b/#x", "https://a b", "javascript:alert(1)")) {
            assertEquals(bad, ConfigError.SERVER_INVALID, err(EnrollmentConfig.parse(mapOf("server" to bad, "token" to token))))
        }
    }

    @Test fun malformedTokensAreRejected() {
        for (bad in listOf("has space", "new\nline", "quote\"", "x".repeat(EnrollmentConfig.MAX_TOKEN_LENGTH + 1))) {
            assertEquals(ConfigError.TOKEN_MALFORMED, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b", "token" to bad))))
        }
    }

    @Test fun toStringNeverLeaksToken() {
        val s = EnrollmentConfig("https://a.b", "supersecrettoken").toString()
        assertFalse(s.contains("supersecrettoken"))
        assertTrue(s.contains("supe"))
    }
}
