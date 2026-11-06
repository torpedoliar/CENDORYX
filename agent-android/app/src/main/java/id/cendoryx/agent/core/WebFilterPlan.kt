package id.cendoryx.agent.core

/**
 * The DNS filtering decision (T12): given a hostname and the web_filter rule, is the
 * hostname blocked? Pure and JVM-tested; the VpnService only calls [blocked].
 *
 *  - off: nothing is ever blocked.
 *  - blocklist: a hostname that equals a listed domain, or is a subdomain of one, is blocked.
 *  - allowlist: anything NOT under a listed domain is blocked (fail closed).
 */
object WebFilterPlan {
    fun blocked(hostname: String, mode: String, domains: List<String>): Boolean {
        if (mode == "off" || mode.isEmpty()) return false
        val host = hostname.trim().lowercase().removeSuffix(".")
        if (host.isEmpty()) return false
        return when (mode) {
            "blocklist" -> domains.any { match(host, it) }
            "allowlist" -> domains.none { match(host, it) }
            else -> false
        }
    }

    private fun match(host: String, domain: String): Boolean =
        host == domain || host.endsWith("." + domain)
}
