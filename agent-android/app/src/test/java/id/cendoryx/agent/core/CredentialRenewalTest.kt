package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Certificate renewal: when it triggers (ADR 0032 §3) and the wire it uses. */
class CredentialRenewalTest {
    private val day = 24L * 60 * 60 * 1000

    @Test fun renewsWithinTheWindow() {
        val now = 1_000_000_000_000L
        assertTrue(CredentialRenewal.needsRenewal(now + 9 * day, now))
        assertTrue("exactly at the window edge", CredentialRenewal.needsRenewal(now + CredentialRenewal.RENEW_WINDOW_MS, now))
        assertTrue("already expired still renews", CredentialRenewal.needsRenewal(now - day, now))
    }

    @Test fun doesNotRenewOutsideTheWindow() {
        val now = 1_000_000_000_000L
        assertFalse(CredentialRenewal.needsRenewal(now + 11 * day, now))
        assertFalse("no expiry means nothing to renew", CredentialRenewal.needsRenewal(null, now))
    }

    @Test fun renewalRequestCarriesTheCsrAndAuthentication() {
        val req = AgentWire.renew("https://mdm.example", "secret", "Y3Ny", "ua/1")
        assertEquals("https://mdm.example" + AgentWire.RENEW_PATH, req.url)
        assertEquals("Bearer secret", req.headers["Authorization"])
        assertTrue(req.body.contains("Y3Ny"))
    }

    @Test fun interpretRenewParsesTheCertificate() {
        val body = """{"certificate":"-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----","expires_at":"2027-01-31T23:59:59Z"}"""
        val result = AgentWire.interpretRenew(HttpResponse(200, body))
        assertTrue(result is AgentResponse.Success)
        val grant = (result as AgentResponse.Success).value
        assertTrue(grant.certificatePEM.contains("BEGIN CERTIFICATE"))
        assertTrue(grant.expiresAtEpochMs != null && grant.expiresAtEpochMs!! > 0)
        assertFalse("the grant must not print the certificate", grant.toString().contains("BEGIN CERTIFICATE"))
    }

    @Test fun interpretRenewMapsFailures() {
        assertTrue(AgentWire.interpretRenew(HttpResponse(401, "{}")) is AgentResponse.Unauthorized)
        assertTrue(AgentWire.interpretRenew(HttpResponse(503, "{}")) is AgentResponse.Retryable)
        assertTrue(AgentWire.interpretRenew(HttpResponse(400, "{}")) is AgentResponse.Rejected)
        assertTrue(AgentWire.interpretRenew(HttpResponse(200, "not json")) is AgentResponse.Rejected)
    }
}