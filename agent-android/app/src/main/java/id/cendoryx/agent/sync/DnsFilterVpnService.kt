package id.cendoryx.agent.sync

import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.VpnService
import android.os.ParcelFileDescriptor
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
        const val TUN_ADDRESS = "10.255.255.1"
        private const val HEADER_BYTES = 28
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
            tun = Builder()
                .addAddress(TUN_ADDRESS, 32)
                .addRoute(TUN_ADDRESS, 32)
                .addDnsServer(TUN_ADDRESS)
                .setSession("cendoryx-web-filter")
                .establish() ?: throw IllegalStateException("VPN establish returned null")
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
        protect(upstream)
        val upstreamAddr = InetAddress.getByName(upstreamHost)
        val pkt = ByteArray(65535)
        while (running.get()) {
            val n = try { input.read(pkt) } catch (e: Exception) {
                if (!running.get()) break
                continue
            }
            if (n < HEADER_BYTES) continue
            val version = (pkt[0].toInt() shr 4) and 0xF
            val ihl = (pkt[0].toInt() and 0xF) * 4
            val protocol = pkt[9].toInt() and 0xFF
            if (version != 4 || ihl < 20 || protocol != 17 || n < ihl + 8) continue
            val dns = ihl + 8
            val dnsLen = n - dns
            if (dnsLen < 12) continue
            val qname = QName.parse(pkt, dns, n) ?: continue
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
                writeBack(pkt, reply.data, reply.length, output)
            } catch (e: Exception) {
                // transient DNS failure, never a silent allow
            }
        }
        upstream.close()
    }

    private fun writeBack(request: ByteArray, answer: ByteArray, answerLen: Int, output: FileOutputStream) {
        if (request.size < HEADER_BYTES || answerLen < 12) return
        val reply = ByteArray(HEADER_BYTES + answerLen)
        reply[0] = request[0]
        reply[2] = ((HEADER_BYTES + answerLen) shr 8).toByte()
        reply[3] = ((HEADER_BYTES + answerLen) and 0xFF).toByte()
        reply[8] = 64.toByte()
        reply[9] = 17.toByte()
        System.arraycopy(request, 16, reply, 12, 4) // dst <- request src
        System.arraycopy(request, 12, reply, 16, 4) // src <- request dst
        reply[20] = request[22]; reply[21] = request[23]
        reply[22] = request[20]; reply[23] = request[21]
        val udpLen = answerLen + 8
        reply[24] = ((udpLen) shr 8).toByte(); reply[25] = (udpLen and 0xFF).toByte()
        System.arraycopy(answer, 0, reply, HEADER_BYTES, answerLen)
        try {
            output.write(reply, 0, HEADER_BYTES + answerLen)
            output.flush()
        } catch (e: Exception) {
        }
    }

    private fun writeNxDomainBack(request: ByteArray, dns: Int, output: FileOutputStream) {
        if (request.size < dns + 12) return
        val answer = ByteArray(12)
        answer[0] = request[dns]; answer[1] = request[dns + 1]
        answer[2] = (request[dns + 2].toInt() and 0x80 or 0x80).toByte()
        answer[3] = (request[dns + 3].toInt() and 0x01 or 0x03).toByte()
        answer[4] = request[dns + 4]; answer[5] = request[dns + 5]
        writeBack(request, answer, 12, output)
    }

    /** Discover the network's real DNS server (the emulator's is 10.0.2.3, not 8.8.8.8). */
    private fun systemDns(): String {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return UPSTREAM_HOST
        val active = cm.activeNetwork ?: return UPSTREAM_HOST
        val props = try { cm.getLinkProperties(active) } catch (e: Exception) { null } ?: return UPSTREAM_HOST
        val first = props.dnsServers.firstOrNull()
        return first?.hostAddress ?: UPSTREAM_HOST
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
