package id.cendoryx.agent.core

/**
 * The DNS filtering decision (T12): given a hostname and the web_filter rule, is the
 * hostname blocked? Pure and JVM-tested; the VpnService only calls [blocked].
 *
 *  - off: nothing is ever blocked.
 *  - blocklist: a hostname that equals a listed domain, or is a subdomain of one, is blocked.
 *    Well-known encrypted-DNS endpoints ([ENCRYPTED_DNS_HOSTS]) are blocked too, so an app
 *    cannot bootstrap DNS-over-HTTPS by name and step around the filter.
 *  - allowlist: anything NOT under a listed domain is blocked (fail closed), which already
 *    covers the encrypted-DNS endpoints unless an admin lists one on purpose.
 */
object WebFilterPlan {
    /**
     * DNS-over-HTTPS/TLS endpoints of the big public resolvers, plus Firefox's canary
     * domain: answering NXDOMAIN for `use-application-dns.net` tells Firefox to keep using
     * the system resolver (this filter) instead of its built-in DoH.
     */
    val ENCRYPTED_DNS_HOSTS = listOf(
        "use-application-dns.net",
        "dns.google", "dns.google.com",
        "cloudflare-dns.com", "one.one.one.one", "1dot1dot1dot1.cloudflare-dns.com",
        "dns.quad9.net", "doh.opendns.com", "dns.opendns.com",
        "dns.adguard-dns.com", "dns.adguard.com", "dns.nextdns.io", "doh.cleanbrowsing.org",
    )

    /**
     * IPv4 addresses of public resolvers that apps hard-code. The VPN routes them into the
     * tunnel, so a query sent straight to 8.8.8.8:53 is filtered like any other, and DoH/DoT
     * or QUIC to those addresses (non-DNS traffic) is dropped.
     */
    val PUBLIC_RESOLVERS_V4 = listOf(
        "8.8.8.8", "8.8.4.4", "1.1.1.1", "1.0.0.1", "9.9.9.9", "149.112.112.112",
        "208.67.222.222", "208.67.220.220", "94.140.14.14", "94.140.15.15",
    )

    fun blocked(hostname: String, mode: String, domains: List<String>): Boolean {
        if (mode == "off" || mode.isEmpty()) return false
        val host = hostname.trim().lowercase().removeSuffix(".")
        if (host.isEmpty()) return false
        return when (mode) {
            "blocklist" -> domains.any { match(host, it) } || ENCRYPTED_DNS_HOSTS.any { match(host, it) }
            "allowlist" -> domains.none { match(host, it) }
            else -> false
        }
    }

    /**
     * Only UDP datagrams to port 53 are DNS. Anything else that reaches the tunnel (it can
     * only be traffic to a routed public resolver: DoT, DoH over QUIC) is dropped, never
     * parsed as a DNS query.
     */
    fun isDnsDatagram(destinationPort: Int): Boolean = destinationPort == 53

    private fun match(host: String, domain: String): Boolean =
        host == domain || host.endsWith("." + domain)
}
