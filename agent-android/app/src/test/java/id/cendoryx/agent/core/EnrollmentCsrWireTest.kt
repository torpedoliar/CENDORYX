package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Enroll requests must carry csr_der exactly when the device produced one (ADR 0032 §3). */
class EnrollmentCsrWireTest {
    private val facts = DeviceFacts("Zebra", "TC22", 34, "14", "0.2.0", serialNumber = "S123", deviceKey = "sn-key")

    @Test fun csrIsEmittedWhenPresent() {
        val config = EnrollmentConfig("https://mdm.example", "tok", emptyList())
        val req = EnrollmentRequestBuilder.build(config, facts.copy(csrDerBase64 = "bWFkZS11cA=="))
        val device = Json.parseObject(req.body)["device"] as Map<*, *>
        assertEquals("bWFkZS11cA==", device["csr_der"])
    }

    @Test fun csrIsAbsentWhenNotProduced() {
        val config = EnrollmentConfig("https://mdm.example", "tok", emptyList())
        val device = Json.parseObject(EnrollmentRequestBuilder.build(config, facts.copy(csrDerBase64 = null)).body)["device"] as Map<*, *>
        assertNull(device["csr_der"])
    }

    @Test fun requestToStringHidesTheBodyButNeverTheToken() {
        val config = EnrollmentConfig("https://mdm.example", "s3cr3t-token", emptyList())
        val req = EnrollmentRequestBuilder.build(config, facts.copy(csrDerBase64 = "abcd"))
        assertTrue(req.toString().contains("HttpRequest"))
        assertTrue(!req.toString().contains("s3cr3t-token"))
    }
}