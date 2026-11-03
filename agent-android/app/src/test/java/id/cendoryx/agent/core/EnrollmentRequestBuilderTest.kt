package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException
import java.time.Instant

class EnrollmentRequestBuilderTest {
    private val config = EnrollmentConfig("https://mdm.example.co.id/base", "tok_secret")
    private val facts = DeviceFacts("Zebra", "TC52 \"ax\"", 30, "11", "0.2.0", serialNumber = "S123")

    private fun deviceOf(body: String): Map<*, *> = Json.parseObject(body)["device"] as Map<*, *>

    @Test fun buildsPostWithBearerAndNestedDeviceBody() {
        val r = EnrollmentRequestBuilder.build(config, facts)
        assertEquals("POST", r.method)
        assertEquals("https://mdm.example.co.id/base/v1/agent/enroll", r.url)
        assertEquals("Bearer tok_secret", r.headers["Authorization"])
        assertEquals("application/json; charset=utf-8", r.headers["Content-Type"])
        assertEquals("CendoryxAgent/0.2.0 (Android 30)", r.headers["User-Agent"])
        assertFalse("token must not be in URL", r.url.contains("tok_secret"))
        assertFalse("token must not be in body", r.body.contains("tok_secret"))
        val device = deviceOf(r.body)
        assertEquals("Zebra", device["manufacturer"])
        assertEquals("TC52 \"ax\"", device["model"])
        assertEquals("android", device["platform"])
        assertEquals(30L, device["android_sdk_int"])
        assertEquals("11", device["android_release"])
        assertEquals("0.2.0", device["agent_version"])
        assertEquals("S123", device["serial_number"])
        assertEquals(DeviceKey.derive("S123"), device["device_key"])
    }

    @Test fun deviceKeyIsStableOpaqueAndWithinTheServerRule() {
        val key = DeviceKey.derive("S123")!!
        assertEquals("same serial must yield the same identity", key, DeviceKey.derive("S123"))
        assertNotEquals(key, DeviceKey.derive("S124"))
        assertTrue(key.startsWith(DeviceKey.PREFIX))
        assertEquals(DeviceKey.PREFIX.length + 64, key.length)
        assertFalse("the serial must not be recoverable from the key", key.contains("S123"))
        // The server accepts only [A-Za-z0-9:._-] and 8..200 characters.
        assertTrue(key.all { it.isLetterOrDigit() || it == ':' || it == '.' || it == '_' || it == '-' })
        assertTrue(key.length in 8..200)
        assertNull(DeviceKey.derive(null))
        assertNull(DeviceKey.derive("   "))
    }

    @Test fun honoursAKeyMintedWhenTheSerialIsUnreadable() {
        val minted = "agent-0123456789abcdef0123456789abcdef"
        val r = EnrollmentRequestBuilder.build(config, facts.copy(serialNumber = null, deviceKey = minted))
        assertEquals(minted, deviceOf(r.body)["device_key"])
    }

    @Test fun omitsSerialAndKeyWhenNeitherIsKnown() {
        val r = EnrollmentRequestBuilder.build(config, facts.copy(serialNumber = null, deviceKey = null))
        val device = deviceOf(r.body)
        assertFalse(device.containsKey("serial_number"))
        assertFalse(device.containsKey("device_key"))
    }

    @Test fun requestToStringHidesHeadersValues() {
        assertFalse(EnrollmentRequestBuilder.build(config, facts).toString().contains("tok_secret"))
    }

    @Test fun interpretsSuccessWithCredential() {
        val body = "{\"device_id\":\"dev-1\",\"tenant_id\":\"t-1\",\"group_id\":\"g-1\"," +
            "\"credential\":\"cred-abc\",\"credential_expires_at\":\"2027-01-01T00:00:00Z\",\"rotated\":true}"
        val enrolled = EnrollmentRequestBuilder.interpret(HttpResponse(201, body)) as EnrollmentResult.Enrolled
        assertEquals("dev-1", enrolled.response.deviceId)
        assertEquals("t-1", enrolled.response.tenantId)
        assertEquals("g-1", enrolled.response.groupId)
        assertEquals("cred-abc", enrolled.response.credential)
        assertEquals(Instant.parse("2027-01-01T00:00:00Z").toEpochMilli(), enrolled.response.credentialExpiresAtEpochMs)
        assertTrue(enrolled.response.rotated)
        assertEquals("cred-abc", enrolled.response.toCredential().secret)
    }

    @Test fun aSuccessWithoutCredentialIsAFailure() {
        // Never report "enrolled" for a device that could not call heartbeat.
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(201, "{\"device_id\":\"d\"}")) is EnrollmentResult.Failed)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(200, "{}")) is EnrollmentResult.Failed)
    }

    @Test fun aCertificateOnlyResponseIsAcceptedWithAnEmptySecret() {
        // The server blanks the bearer once it issues a client certificate (ADR 0032 §3);
        // refusing that shape made the agent re-enroll in a loop on every mTLS enrollment.
        val body = "{\"device_id\":\"dev-1\",\"credential\":\"\",\"certificate\":\"-----BEGIN CERTIFICATE-----\\\\nMIIB\\\\n-----END CERTIFICATE-----\\\\n\",\"certificate_expires_at\":\"2027-01-01T00:00:00Z\"}"
        val enrolled = EnrollmentRequestBuilder.interpret(HttpResponse(201, body)) as EnrollmentResult.Enrolled
        assertEquals("", enrolled.response.credential)
        assertEquals("", enrolled.response.toCredential().secret)
        assertTrue(enrolled.response.clientCertificate!!.startsWith("-----BEGIN CERTIFICATE-----"))
    }

    @Test fun aBlankCredentialWithoutACertificateIsStillAFailure() {
        assertTrue(
            EnrollmentRequestBuilder.interpret(
                HttpResponse(201, "{\"device_id\":\"dev-1\",\"credential\":\"\",\"certificate\":\"\"}"),
            ) is EnrollmentResult.Failed,
        )
    }

    @Test fun responseToStringNeverLeaksTheCredential() {
        val body = "{\"device_id\":\"dev-1\",\"credential\":\"cred-abc\"}"
        val enrolled = EnrollmentRequestBuilder.interpret(HttpResponse(201, body)) as EnrollmentResult.Enrolled
        assertFalse(enrolled.response.toString().contains("cred-abc"))
        assertFalse(enrolled.response.toCredential().toString().contains("cred-abc"))
    }

    @Test fun interpretsStatusClasses() {
        for (s in listOf(401, 403, 404, 410)) {
            assertEquals(EnrollmentResult.Rejected(s), EnrollmentRequestBuilder.interpret(HttpResponse(s, "")))
        }
        for (s in listOf(408, 429, 500, 503)) {
            assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(s, "")) is EnrollmentResult.Retryable)
        }
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(400, "")) is EnrollmentResult.Failed)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(302, "")) is EnrollmentResult.Failed)
    }

    @Test fun malformedSuccessBodyFails() {
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(200, "not json")) is EnrollmentResult.Failed)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(200, "{}")) is EnrollmentResult.Failed)
        val r = EnrollmentRequestBuilder.interpret(HttpResponse(200, "{\"device_id\":\"d\",\"credential\":\"c\",\"credential_expires_at\":\"bukan tanggal\"}"))
        assertNull((r as EnrollmentResult.Enrolled).response.credentialExpiresAtEpochMs)
    }

    @Test fun clientMapsIoErrorToRetryableAndSendsBuiltRequest() {
        var seen: HttpRequest? = null
        val ok = EnrollmentClient { req -> seen = req; HttpResponse(200, "{\"device_id\":\"d\",\"credential\":\"c\"}") }.enroll(config, facts)
        assertTrue(ok is EnrollmentResult.Enrolled)
        assertEquals(EnrollmentRequestBuilder.build(config, facts), seen)
        val io = EnrollmentClient { throw IOException("timeout") }.enroll(config, facts)
        assertTrue(io is EnrollmentResult.Retryable)
    }

    @Test fun jsonRoundTripEscapes() {
        val src = linkedMapOf("s" to "a\"b\\c\n\u0001ü", "n" to 1L, "b" to true, "z" to null, "l" to listOf(1L, "x"))
        assertEquals(src, Json.parse(Json.encode(src)))
    }
}
