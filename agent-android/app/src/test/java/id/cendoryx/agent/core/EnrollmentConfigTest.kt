package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class EnrollmentConfigTest {
    private val token = "tok_abc123-XYZ.def"
    // ADR 0032 section 4 via ADR 0042: an https server needs pinned Cendoryx CA anchors;
    // without them provisioning is refused (no TOFU). Dev cleartext http stays pinless.
    private val pin = "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="
    private fun https(overrides: Map<String, Any?> = emptyMap()): Map<String, Any?> =
        // Pins come last so the default anchor survives every token override; a test that
        // genuinely needs different pins passes its own in overrides.
        mapOf("token" to token) + overrides + mapOf("server_spki_pins" to pin)
    private fun ok(r: ParseResult): EnrollmentConfig = (r as ParseResult.Ok).config
    private fun err(r: ParseResult): ConfigError = (r as ParseResult.Invalid).error

    @Test fun parsesValidHttpsExtras() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "https://mdm.example.co.id") + https()))
        assertEquals("https://mdm.example.co.id", c.serverUrl)
        assertEquals(token, c.token)
        assertEquals(listOf(pin), c.pins)
    }

    @Test fun normalizesSchemeHostCaseTrailingSlashAndWhitespace() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "  HTTPS://MDM.Example.co.id:8443/base/  ") + https(mapOf("token" to " $token "))))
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
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b", "server_spki_pins" to pin))))
        assertEquals(ConfigError.SERVER_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "  ") + https())))
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b") + https(mapOf("token" to "")))))
    }

    @Test fun nonStringValuesAreRejected() {
        assertEquals(ConfigError.SERVER_MISSING, err(EnrollmentConfig.parse(mapOf("server" to 42) + https())))
        assertEquals(ConfigError.TOKEN_MISSING, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b") + https(mapOf("token" to 7L)))))
    }

    @Test fun cleartextRejectedInRelease() {
        assertEquals(ConfigError.SERVER_NOT_HTTPS, err(EnrollmentConfig.parse(mapOf("server" to "http://mdm.example.co.id") + https())))
        assertEquals(ConfigError.SERVER_NOT_HTTPS, err(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780") + https())))
    }

    @Test fun cleartextAllowedOnlyForDevHostsInDebug() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780") + https(), allowCleartextDev = true))
        assertEquals("http://10.0.2.2:18780", c.serverUrl)
        assertEquals(ConfigError.SERVER_NOT_HTTPS,
            err(EnrollmentConfig.parse(mapOf("server" to "http://mdm.example.co.id") + https(), allowCleartextDev = true)))
    }

    @Test fun malformedOrUnsafeUrlsAreInvalid() {
        for (bad in listOf("mdm.example.co.id", "ftp://a.b", "https://", "https://user:pw@a.b", "https://a.b/?t=1", "https://a.b/#x", "https://a b", "javascript:alert(1)")) {
            assertEquals(bad, ConfigError.SERVER_INVALID, err(EnrollmentConfig.parse(mapOf("server" to bad) + https())))
        }
    }

    @Test fun malformedTokensAreRejected() {
        for (bad in listOf("has space", "new\nline", "quote\"", "x".repeat(EnrollmentConfig.MAX_TOKEN_LENGTH + 1))) {
            assertEquals(ConfigError.TOKEN_MALFORMED, err(EnrollmentConfig.parse(mapOf("server" to "https://a.b") + https(mapOf("token" to bad)))))
        }
    }

    @Test fun toStringNeverLeaksToken() {
        val s = EnrollmentConfig("https://a.b", "supersecrettoken", listOf("abc")).toString()
        assertFalse(s.contains("supersecrettoken"))
        assertTrue(s.contains("supe"))
    }

    @Test fun httpsWithoutPinsIsRefusedNoTofu() {
        assertEquals(ConfigError.PINS_MISSING,
            err(EnrollmentConfig.parse(mapOf("server" to "https://mdm.example.co.id", "token" to token))))
    }

    @Test fun malformedPinsAreRefusedAtProvisioning() {
        val base = mapOf("server" to "https://mdm.example.co.id", "token" to token)
        assertEquals(ConfigError.PINS_MALFORMED, err(EnrollmentConfig.parse(base + mapOf("server_spki_pins" to "not-base64!!"))))
        assertEquals(ConfigError.PINS_MALFORMED, err(EnrollmentConfig.parse(base + mapOf("server_spki_pins" to "AAAA"))))
        // Dev cleartext stays allowed without pins; a bad pin is still an error anywhere.
        assertEquals(ConfigError.PINS_MALFORMED,
            err(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780", "token" to token, "server_spki_pins" to "!!"), allowCleartextDev = true)))
    }

    @Test fun devCleartextNeedsNoPins() {
        val c = ok(EnrollmentConfig.parse(mapOf("server" to "http://10.0.2.2:18780", "token" to token), allowCleartextDev = true))
        assertEquals("http://10.0.2.2:18780", c.serverUrl)
        assertTrue(c.pins.isEmpty())
    }

    @Test fun usbProvisionRequiresDeviceOwnerAndUnenrolledState() {
        assertTrue(EnrollmentConfig.canAcceptUsbProvision(isDeviceOwner = true, AgentPhase.UNENROLLED, hasCredential = false))
        assertTrue(EnrollmentConfig.canAcceptUsbProvision(isDeviceOwner = true, AgentPhase.REENROLL_REQUIRED, hasCredential = false))
        assertTrue(!EnrollmentConfig.canAcceptUsbProvision(isDeviceOwner = false, AgentPhase.UNENROLLED, hasCredential = false))
        assertTrue(!EnrollmentConfig.canAcceptUsbProvision(isDeviceOwner = true, AgentPhase.ENROLLED, hasCredential = true))
    }
}
