package id.cendoryx.agent.core

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The DNS blocking decision (T12): pure, so the VpnService can trust it in one call. */
class WebFilterPlanTest {
    @Test fun offNeverBlocks() {
        assertFalse(WebFilterPlan.blocked("ads.example.com", "off", listOf("example.com")))
    }

    @Test fun blocklistMatchesExactAndSubdomains() {
        assertTrue(WebFilterPlan.blocked("ads.example.com", "blocklist", listOf("ads.example.com")))
        assertTrue(WebFilterPlan.blocked("a.b.example.com", "blocklist", listOf("example.com")))
        assertFalse(WebFilterPlan.blocked("corp.example.com", "blocklist", listOf("ads.example.com")))
        // A suffix match only at a label boundary: "ample.com" must NOT match "example.com".
        assertFalse(WebFilterPlan.blocked("example.com", "blocklist", listOf("ample.com")))
    }

    @Test fun allowlistFailsClosed() {
        assertFalse(WebFilterPlan.blocked("corp.example.com", "allowlist", listOf("corp.example.com")))
        assertFalse(WebFilterPlan.blocked("app.corp.example.com", "allowlist", listOf("corp.example.com")))
        assertTrue(WebFilterPlan.blocked("badsite.example", "allowlist", listOf("corp.example.com")))
        assertTrue(WebFilterPlan.blocked("corp.example.org", "allowlist", listOf("corp.example.com")))
    }

    @Test fun blocklistAlsoStopsEncryptedDnsBootstrap() {
        assertTrue(WebFilterPlan.blocked("dns.google", "blocklist", listOf("ads.example.com")))
        assertTrue(WebFilterPlan.blocked("mozilla.cloudflare-dns.com", "blocklist", emptyList()))
        // Firefox canary: NXDOMAIN keeps Firefox on the system resolver.
        assertTrue(WebFilterPlan.blocked("use-application-dns.net", "blocklist", emptyList()))
        assertFalse(WebFilterPlan.blocked("google.com", "blocklist", emptyList()))
        // Off still means off: no hidden blocking without a rule.
        assertFalse(WebFilterPlan.blocked("dns.google", "off", emptyList()))
    }

    @Test fun allowlistBlocksEncryptedDnsUnlessListed() {
        assertTrue(WebFilterPlan.blocked("cloudflare-dns.com", "allowlist", listOf("corp.example.com")))
        assertFalse(WebFilterPlan.blocked("dns.google", "allowlist", listOf("dns.google")))
    }

    @Test fun onlyPort53IsTreatedAsDns() {
        assertTrue(WebFilterPlan.isDnsDatagram(53))
        assertFalse(WebFilterPlan.isDnsDatagram(443))
        assertFalse(WebFilterPlan.isDnsDatagram(853))
    }

    @Test fun hostnameIsNormalized() {
        assertTrue(WebFilterPlan.blocked("Ads.Example.Com.", "blocklist", listOf("example.com")))
    }
}
