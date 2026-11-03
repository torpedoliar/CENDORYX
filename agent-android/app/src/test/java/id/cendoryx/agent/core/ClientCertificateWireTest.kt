package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Enrollment responses may now carry a client certificate (ADR 0032 §3); the parser must
 * surface it without ever treating it as secret. */
class ClientCertificateWireTest {
    private val pem = "-----BEGIN CERTIFICATE-----\nMIIBxTCCAWugAwIBAgIEPqWAajANBgkqhkiG9w0BAQsFADAaMRgwFgYDVQQDDA9j\neG5kb3J5eC10ZXN0MB4XDTI2MTEwMjIzNDgxNloXDTM2MTAzMDIzNDgxNlowGjEY\nMBYGA1UEAwwPY2VuZG9yeXgtdGVzdDBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IA\nBHPwdnNtC4wBBQYDsJVDvZ0hVcnYMFkZ3FPDb3zrS0KvfL8YfVEBp7VlkUVqzBq/\nWQwcgkDAxcWHDTvVKTkVfBejUDBOMAwGA1UdEwEB/wQFMAMBAf8wHQYDVR0OBBYE\nFN8TvnQ5FhCgKMuY4t/GXFt3pOHeMA8GA1UdEQQIMAaGBAqImwYwDQYJKoZIhvcN\nAQELBQADgYEAuKXidXoDhT5Qqzf1Z1m9EizVWOM2CgG8d7VJmD0GZ0gmtU2R2e0\nwP+K6TKPd0ZJDGek2bVq0EfVZ5fpVQ0vSsd9B9mZBm9qYd9zM5mC4qJmK3tDZ4\nKpUis5vPJmUtbVf3Jq6QqzZg9qIjAwwD5qJvNPaD3C7y2==\n-----END CERTIFICATE-----"

    @Test fun enrollmentResponseCarriesTheCertificate() {
        val body = Json.encode(linkedMapOf(
            "device_id" to "dev-1", "tenant_id" to "t-1", "group_id" to "g-1", "credential" to "secret",
            "credential_expires_at" to "2027-01-01T00:00:00Z", "rotated" to false,
            "certificate" to pem, "certificate_expires_at" to "2027-01-31T23:59:59Z",
        ))
        val result = EnrollmentRequestBuilder.interpret(HttpResponse(201, body))
        assertTrue(result is EnrollmentResult.Enrolled)
        val resp = (result as EnrollmentResult.Enrolled).response
        assertEquals(pem, resp.clientCertificate)
        assertNotNull(resp.certificateExpiresAtEpochMs)
        assertTrue(resp.certificateExpiresAtEpochMs!! > 0)
        assertNotNull(resp.credential)
    }

    @Test fun enrollmentWithoutCertificateLeavesItNull() {
        val body = Json.encode(linkedMapOf(
            "device_id" to "dev-1", "credential" to "secret",
            "credential_expires_at" to "2027-01-01T00:00:00Z", "rotated" to false,
        ))
        val result = EnrollmentRequestBuilder.interpret(HttpResponse(201, body))
        val resp = (result as EnrollmentResult.Enrolled).response
        assertNull(resp.clientCertificate)
        assertNull(resp.certificateExpiresAtEpochMs)
    }

    @Test fun grantCarriesTheCertificateThroughToTheEngine() {
        val grant = EnrollmentGrant(
            AgentCredential("dev-1", null, null, "secret", null),
            rotated = false,
            clientCertificate = pem,
            certificateExpiresAtEpochMs = 1821335999000L,
        )
        assertEquals(pem, grant.clientCertificate)
        assertTrue(grant.toString().contains("cert=true"))
        assertTrue(!grant.toString().contains("BEGIN CERTIFICATE"))
    }
}