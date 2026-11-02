package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException

class EnrollmentRequestBuilderTest {
    private val config = EnrollmentConfig("https://mdm.example.co.id/base", "tok_secret")
    private val facts = DeviceFacts("Zebra", "TC52 \"ax\"", 30, "11", "0.1.0", serialNumber = "S123")

    @Test fun buildsPostWithBearerAndJsonBody() {
        val r = EnrollmentRequestBuilder.build(config, facts)
        assertEquals("POST", r.method)
        assertEquals("https://mdm.example.co.id/base/v1/agent/enroll", r.url)
        assertEquals("Bearer tok_secret", r.headers["Authorization"])
        assertEquals("application/json; charset=utf-8", r.headers["Content-Type"])
        assertEquals("CendoryxAgent/0.1.0 (Android 30)", r.headers["User-Agent"])
        assertFalse("token must not be in URL", r.url.contains("tok_secret"))
        assertFalse("token must not be in body", r.body.contains("tok_secret"))
        val device = Json.parseObject(r.body)["device"] as Map<*, *>
        assertEquals("Zebra", device["manufacturer"])
        assertEquals("TC52 \"ax\"", device["model"])
        assertEquals(30L, device["android_sdk_int"])
        assertEquals("11", device["android_release"])
        assertEquals("0.1.0", device["agent_version"])
        assertEquals("S123", device["serial_number"])
    }

    @Test fun omitsSerialWhenUnknown() {
        val r = EnrollmentRequestBuilder.build(config, facts.copy(serialNumber = null))
        assertFalse((Json.parseObject(r.body)["device"] as Map<*, *>).containsKey("serial_number"))
    }

    @Test fun requestToStringHidesHeadersValues() {
        assertFalse(EnrollmentRequestBuilder.build(config, facts).toString().contains("tok_secret"))
    }

    @Test fun interpretsSuccess() {
        val res = EnrollmentRequestBuilder.interpret(HttpResponse(201, "{\"device_id\":\"dev-1\",\"tenant_id\":\"t-1\",\"heartbeat_interval_seconds\":60}"))
        assertEquals(EnrollmentResult.Enrolled(EnrollmentResponse("dev-1", "t-1", 60L)), res)
    }

    @Test fun interpretsStatusClasses() {
        for (s in listOf(401, 403, 404, 410)) assertEquals(EnrollmentResult.Rejected(s), EnrollmentRequestBuilder.interpret(HttpResponse(s, "")))
        for (s in listOf(408, 429, 500, 503)) assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(s, "")) is EnrollmentResult.Retryable)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(400, "")) is EnrollmentResult.Failed)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(302, "")) is EnrollmentResult.Failed)
    }

    @Test fun malformedSuccessBodyFails() {
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(200, "not json")) is EnrollmentResult.Failed)
        assertTrue(EnrollmentRequestBuilder.interpret(HttpResponse(200, "{}")) is EnrollmentResult.Failed)
        val r = EnrollmentRequestBuilder.interpret(HttpResponse(200, "{\"device_id\":\"d\",\"heartbeat_interval_seconds\":-5}"))
        assertNull((r as EnrollmentResult.Enrolled).response.heartbeatIntervalSeconds)
    }

    @Test fun clientMapsIoErrorToRetryableAndSendsBuiltRequest() {
        var seen: HttpRequest? = null
        val ok = EnrollmentClient { req -> seen = req; HttpResponse(200, "{\"device_id\":\"d\"}") }.enroll(config, facts)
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
