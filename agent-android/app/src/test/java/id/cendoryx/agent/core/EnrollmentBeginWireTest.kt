package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The attestation nonce handshake (ADR 0032 §2) and the facts it enables. */
class EnrollmentBeginWireTest {
    private val facts = DeviceFacts("Zebra", "TC22", 34, "14", "0.2.0", serialNumber = "S1", deviceKey = "sn-k")

    @Test fun beginRequestCarriesTheToken() {
        val req = AgentWire.beginEnrollment("https://mdm.example", "tok", "ua/1")
        assertEquals("https://mdm.example" + AgentWire.ENROLL_BEGIN_PATH, req.url)
        assertEquals("Bearer tok", req.headers["Authorization"])
        assertEquals("{}", req.body)
    }

    @Test fun interpretBeginReadsTheNonceAndTheFlag() {
        val result = AgentWire.interpretBegin(HttpResponse(200, """{"enrollment_nonce":"abc","expires_at":"2026-11-03T10:00:00Z","attestation_required":true}""".trimIndent()))
        assertTrue(result is AgentResponse.Success)
        val challenge = (result as AgentResponse.Success).value
        assertEquals("abc", challenge.nonce)
        assertTrue(challenge.attestationRequired)
        assertFalse("the challenge must not print the nonce", challenge.toString().contains("abc"))
    }

    @Test fun interpretBeginDefaultsTheFlagToFalse() {
        val result = AgentWire.interpretBegin(HttpResponse(200, """{"enrollment_nonce":"abc"}""".trimIndent()))
        val challenge = (result as AgentResponse.Success).value
        assertFalse(challenge.attestationRequired)
    }

    @Test fun interpretBeginMapsFailures() {
        assertTrue(AgentWire.interpretBegin(HttpResponse(403, "{}")) is AgentResponse.Unauthorized)
        assertTrue(AgentWire.interpretBegin(HttpResponse(503, "{}")) is AgentResponse.Retryable)
        assertTrue(AgentWire.interpretBegin(HttpResponse(200, "nope")) is AgentResponse.Rejected)
    }

    @Test fun factsCarryTheNonceAndChainIntoTheEnrollBody() {
        val config = EnrollmentConfig("https://mdm.example", "tok", emptyList())
        val body = Json.parseObject(
            EnrollmentRequestBuilder.build(config, facts.copy(enrollmentNonce = "nonce-1", attestationChain = "PEM")).body,
        )["device"] as Map<*, *>
        assertEquals("nonce-1", body["enrollment_nonce"])
        assertEquals("PEM", body["attestation_chain"])
    }
}