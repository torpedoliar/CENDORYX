package id.cendoryx.agent.sync

import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.VpnService
import android.os.ParcelFileDescriptor
import id.cendoryx.agent.core.DnsReply
import id.cendoryx.agent.core.WebFilterPlan
import id.cendoryx.agent.store.AgentStore
import java.io.FileInputStream
import java.io.FileOutputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.util.concurrent.atomic.AtomicBoolean

/**
 * T12 web-filter transport: a Device Owner VPN that routes ONLY a reserved DNS-server
 * address through the tunnel. The layer-3 app parses each UDP DNS query, blocks it when
 * [WebFilterPlan] says so (a synthesised NXDOMAIN is written back), and otherwise forwards
 * the query to a real upstream resolver over a protected socket and relays the answer.
 * Routing only the DNS address means every other packet stays on the normal network — no
 * full NAT, no chance of breaking the plant network. The store's webFilterActive flag is
 * the honest apply state the policy applier reports.
 */
class DnsFilterVpnService : VpnService() {

    private val running = AtomicBoolean(false)
    private var tun: ParcelFileDescriptor? = null

    companion object {
        const val ACTION_START = "id.cendoryx.agent.DNS_FILTER_START"
        const val ACTION_STOP = "id.cendoryx.agent.DNS_FILTER_STOP"
        const val UPSTREAM_HOST = "8.8.8.8"
        const val UPSTREAM_PORT = 53
        // The device's own address on the tunnel. It must NOT be the DNS server address:
        // a query to an address assigned to the interface is delivered locally by the
        // kernel and never appears on the tun, so the filter would see zero queries and
        // every lookup would simply time out (which looks like "blocking works").
        const val TUN_ADDRESS = "10.255.255.2"
        const val DNS_SERVER = "10.255.255.53"
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> { teardown(); return START_NOT_STICKY }
            ACTION_START -> {
                if (running.compareAndSet(false, true)) Thread { runFilter() }.start()
                return START_STICKY
            }
        }
        return START_NOT_STICKY
    }

    private fun teardown() {
        AgentStore(this).setWebFilterActive(false)
        tun?.close()
        tun = null
        running.set(false)
        stopSelf()
    }

    private fun runFilter() {
        val store = AgentStore(this)
        val rules = currentWebFilter(store).takeIf { it.mode != "off" } ?: run { teardown(); return }
        // Capture the REAL network DNS BEFORE the VPN re-points the active network at the
        // tunnel — reading it after establish would hand us our own 10.255.255.1 and loop.
        val upstreamHost = systemDns()
        try {
            val builder = Builder()
                .addAddress(TUN_ADDRESS, 32)
                // Route only DNS destinations into the tunnel: our own resolver address plus
                // the public resolvers apps hard-code, so "dig @8.8.8.8" cannot skip the
                // filter. Everything else stays on the plant network (no full NAT).
                .addRoute(DNS_SERVER, 32)
                .addDnsServer(DNS_SERVER)
                .setSession("cendoryx-web-filter")
            for (resolver in WebFilterPlan.PUBLIC_RESOLVERS_V4) {
                try { builder.addRoute(resolver, 32) } catch (e: IllegalArgumentException) { /* skip */ }
            }
            tun = builder.establish() ?: throw IllegalStateException("VPN establish returned null")
            store.setWebFilterActive(true)
            interceptDns(rules, upstreamHost)
        } catch (e: Exception) {
            android.util.Log.w("CendoryxVpn", "filter loop failed", e)
        } finally {
            teardown()
        }
    }

    private fun interceptDns(rules: RuleSet, upstreamHost: String) {
        val fd = tun ?: return
        val input = FileInputStream(fd.fileDescriptor)
        val output = FileOutputStream(fd.fileDescriptor)
        val upstream = DatagramSocket(null) // unbound; binds lazily on the first send
        upstream.reuseAddress = true
        val protectedOk = protect(upstream)
        android.util.Log.i("CendoryxVpn", "upstream socket protected=" + protectedOk)
        var upstreamAddr = InetAddress.getByName(upstreamHost)
        var failuresInARow = 0
        val pkt = ByteArray(65535)
        var seen = 0
        while (running.get()) {
            val n = try { input.read(pkt) } catch (e: Exception) {
                if (!running.get()) break
                continue
            }
            if (n < DnsReply.HEADER_BYTES) continue
            val version = (pkt[0].toInt() shr 4) and 0xF
            val ihl = (pkt[0].toInt() and 0xF) * 4
            val protocol = pkt[9].toInt() and 0xFF
            if (version != 4 || ihl < 20 || protocol != 17 || n < ihl + 8) continue
            // Only port 53 is DNS. Other UDP that reaches the tunnel is traffic to a routed
            // public resolver (DoH over QUIC, DoT is TCP and already dropped above): drop it.
            val dstPort = ((pkt[ihl + 2].toInt() and 0xFF) shl 8) or (pkt[ihl + 3].toInt() and 0xFF)
            if (!WebFilterPlan.isDnsDatagram(dstPort)) continue
            val dns = ihl + 8
            val dnsLen = n - dns
            if (dnsLen < 12) continue
            val qname = QName.parse(pkt, dns, n) ?: continue
            if (seen < 20) { seen++; android.util.Log.i("CendoryxVpn", "query " + qname) }
            if (WebFilterPlan.blocked(qname, rules.mode, rules.domains)) {
                writeNxDomainBack(pkt, dns, output)
                continue
            }
            try {
                // DatagramPacket(buf, offset, length, addr, port): offset is the DNS message
                // start (dns), length is the DNS payload size (dnsLen). Swapping them shipped
                // the packet's trailing bytes as the query, so allowed domains never resolved.
                upstream.send(DatagramPacket(pkt, dns, dnsLen, upstreamAddr, UPSTREAM_PORT))
                val reply = DatagramPacket(ByteArray(65535), 65535)
                upstream.soTimeout = 5000
                upstream.receive(reply)
                android.util.Log.i("CendoryxVpn", "forwarded " + qname + " -> " + reply.length + " bytes from upstream")
                writeBack(pkt, reply.data, reply.length, output)
                failuresInARow = 0
            } catch (e: Exception) {
                // transient DNS failure, never a silent allow
                android.util.Log.w("CendoryxVpn", "forward " + qname + " failed: " + e.javaClass.simpleName + ": " + e.message)
                // The plant network may have changed (Wi-Fi roam, DHCP renew): after repeated
                // failures look up the network's resolver again instead of insisting on the
                // one captured at start. Offline on-prem networks never had 8.8.8.8 anyway.
                if (++failuresInARow >= 3) {
                    failuresInARow = 0
                    runCatching { InetAddress.getByName(systemDns()) }.getOrNull()?.let { upstreamAddr = it }
                }
            }
        }
        upstream.close()
    }

    private fun writeBack(request: ByteArray, answer: ByteArray, answerLen: Int, output: FileOutputStream) {
        val reply = DnsReply.build(request, answer, answerLen) ?: return
        try {
            output.write(reply, 0, reply.size)
            output.flush()
        } catch (e: Exception) {
        }
    }

    private fun writeNxDomainBack(request: ByteArray, dns: Int, output: FileOutputStream) {
        val answer = DnsReply.nxDomain(request, dns) ?: return
        writeBack(request, answer, answer.size, output)
    }

    /** Discover the network's real DNS server (the emulator's is 10.0.2.3, not 8.8.8.8). */
    private fun systemDns(): String {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return UPSTREAM_HOST
        // Scan every network and skip tunnel interfaces: right after setAlwaysOnVpnPackage the
        // "active" network can be momentarily null (the default is being re-evaluated) or can
        // already be our own tun, whose DNS is 10.255.255.53 — forwarding there would loop.
        val candidates = ArrayList<String>(4)
        for (network in cm.allNetworks) {
            val props = try { cm.getLinkProperties(network) } catch (e: Exception) { null } ?: continue
            val iface = props.interfaceName.orEmpty()
            if (iface.startsWith("tun") || iface.startsWith("ppp")) continue
            val dns = props.dnsServers.firstOrNull()?.hostAddress ?: continue
            if (!candidates.contains(dns)) candidates.add(dns)
        }
        val picked = candidates.firstOrNull() ?: UPSTREAM_HOST
        android.util.Log.i("CendoryxVpn", "upstream DNS " + picked + " (candidates=" + candidates + ")")
        return picked
    }

    private data class RuleSet(val mode: String, val domains: List<String>)

    private fun currentWebFilter(store: AgentStore): RuleSet {
        val snapshot = store.policySnapshot() ?: return RuleSet("off", emptyList())
        val rules = try {
            val obj = id.cendoryx.agent.core.Json.parseObject(snapshot)
            @Suppress("UNCHECKED_CAST")
            (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
        } catch (e: id.cendoryx.agent.core.JsonException) {
            return RuleSet("off", emptyList())
        }
        val parsed = id.cendoryx.agent.core.PolicyRules.parse(rules)
        val wf = parsed.rules.filterIsInstance<id.cendoryx.agent.core.WebFilterRule>().firstOrNull()
        return wf?.let { RuleSet(it.mode, it.domains) } ?: RuleSet("off", emptyList())
    }
}

object QName {
    fun parse(packet: ByteArray, dnsStart: Int, dnsEnd: Int): String? {
        var off = dnsStart + 12
        val labels = ArrayList<String>(8)
        var total = 0
        while (off < dnsEnd) {
            val len = packet[off].toInt() and 0xFF
            off++
            if (len == 0) break
            if (len > 63 || off + len > dnsEnd || total + len > 253) return null
            val label = String(packet, off, len, Charsets.UTF_8)
            if (label.any { !(it.isLetterOrDigit() || it == '-' || it == '_') }) return null
            labels.add(label)
            off += len
            total += len + 1
        }
        if (labels.isEmpty()) return null
        return labels.joinToString(".").lowercase()
    }
}
