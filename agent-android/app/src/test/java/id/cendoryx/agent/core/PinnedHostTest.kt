package id.cendoryx.agent.core

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * A pin anchors the CA, not the name: without a name check, a server holding the pinned CA
 * certificate (public) plus a certificate for any name it chooses would be accepted, and a
 * DNS-hijacked connection would reach it. The REST transport gets this from the platform;
 * the hand-rolled WSS transport must ask for it explicitly (design task 12).
 */
class PinnedHostTest {
    @Test fun identityCheckIsRequestedForNamedHosts() {
        val params = PinnedTrust.identifiedTlsParameters("mdm-agent.example.com")
        assertTrue("endpoint identification must be enabled", params.endpointIdentificationAlgorithm.equals("HTTPS", true))
        assertTrue("SNI must still be sent", params.serverNames!!.isNotEmpty())
    }

    @Test fun identityCheckIsRequestedForIpLiteralHostsToo() {
        val params = PinnedTrust.identifiedTlsParameters("203.0.113.7")
        assertTrue("an IP target still needs its certificate to name the IP", params.endpointIdentificationAlgorithm.equals("HTTPS", true))
        assertTrue("no SNI for an IP literal", params.serverNames.isNullOrEmpty())
    }

    @Test fun theCurrentWssParametersLeaveIdentityUnchecked() {
        // Documents the gap the helper closes: SNI alone is not identity.
        val params = PinnedTrust.sniOnlyParameters("mdm-agent.example.com")
        assertFalse(params.endpointIdentificationAlgorithm.equals("HTTPS", true))
    }
}
