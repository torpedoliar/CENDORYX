package id.cendoryx.agent.sync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import id.cendoryx.agent.R
import android.net.VpnService
import android.os.ParcelFileDescriptor
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import android.system.StructPollfd
import id.cendoryx.agent.core.DnsFilterLoop
import id.cendoryx.agent.core.DnsFilterSupervisor
import id.cendoryx.agent.core.DnsReply
import id.cendoryx.agent.core.WebFilterPlan
import id.cendoryx.agent.core.WebFilterRule
import id.cendoryx.agent.store.AgentStore
import java.io.FileDescriptor
import java.io.FileOutputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

/**
 * T12 web-filter transport: a Device Owner VPN that routes ONLY a reserved DNS-server
 * address through the tunnel. The layer-3 app parses each UDP DNS query, blocks it when
 * [WebFilterPlan] says so (a synthesised NXDOMAIN is written back), and otherwise forwards
 * the query to a real upstream resolver over a protected socket and relays the answer.
 * Routing only the DNS address means every other packet stays on the normal network — no
 * full NAT, no chance of breaking the plant network. The live rules (not the persisted
 * restart hint) are the apply state the policy applier reports.
 */
class DnsFilterVpnService : VpnService() {

    private val supervisor = DnsFilterSupervisor()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var pendingRetry: Runnable? = null
    private val filterThread = AtomicReference<Thread?>()
    private var activeSession: TunnelSession? = null
    @Volatile private var rules = WebFilterRule("off", emptyList())
    @Volatile private var upstreamAddr: InetAddress = InetAddress.getLoopbackAddress()
    private val failuresInARow = AtomicInteger(0)

    private class TunnelSession(
        val tun: ParcelFileDescriptor,
        val wakeRead: FileDescriptor,
        val wakeWrite: FileDescriptor,
    ) {
        private val wakeSignaled = AtomicBoolean(false)
        private val closed = AtomicBoolean(false)

        @Synchronized
        fun signalStop() {
            if (closed.get() || !wakeSignaled.compareAndSet(false, true)) return
            try {
                Os.write(wakeWrite, byteArrayOf(1), 0, 1)
            } catch (_: Exception) {
                // Pipe may already be closing; the loop also checks running.
            }
        }

        @Synchronized
        fun closeAll() {
            if (!closed.compareAndSet(false, true)) return
            runCatching { Os.close(wakeRead) }
            runCatching { Os.close(wakeWrite) }
            runCatching { tun.close() }
        }
    }

    companion object {
        const val ACTION_START = "id.cendoryx.agent.DNS_FILTER_START"
        const val ACTION_STOP = "id.cendoryx.agent.DNS_FILTER_STOP"
        private val liveService = java.util.concurrent.atomic.AtomicReference<DnsFilterVpnService?>()

        /** A running tunnel must have loaded this policy, not just some previous rules. */
        fun isFiltering(rule: WebFilterRule? = null): Boolean =
            liveService.get()?.rules?.let { rule == null || it == rule } ?: false

        const val UPSTREAM_HOST = "8.8.8.8"
        const val UPSTREAM_PORT = 53
        private const val FORWARD_THREADS = 4
        private const val FORWARD_QUEUE = 64
        private const val STOP_JOIN_TIMEOUT_MS = 1_000L
        // The device's own address on the tunnel. It must NOT be the DNS server address:
        // a query to an address assigned to the interface is delivered locally by the
        // kernel and never appears on the tun, so the filter would see zero queries and
        // every lookup would simply time out (which looks like "blocking works").
        const val TUN_ADDRESS = "10.255.255.2"
        const val DNS_SERVER = "10.255.255.53"
        // Same channel as the agent status notification; its own id so both can show.
        private const val CHANNEL_ID = "agent_status"
        private const val NOTIFICATION_ID = 2

        /**
         * Starts (or reloads) the filter. startForegroundService is allowed from the
         * background for a Device Owner (Android 12 FGS exemptions); startService is not.
         */
        fun start(context: Context) {
            context.startForegroundService(Intent(context, DnsFilterVpnService::class.java).setAction(ACTION_START))
        }

        fun stop(context: Context) {
            context.startForegroundService(Intent(context, DnsFilterVpnService::class.java).setAction(ACTION_STOP))
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // Every start goes foreground first: the agent starts this service with
        // startForegroundService (a plain startService from the background sync worker is
        // refused on Android 8+), which obliges startForeground within seconds even for STOP.
        // Foreground also keeps the cached-app freezer from parking the DNS loop.
        goForeground()
        when (intent?.action) {
            ACTION_STOP -> { teardown(); return START_NOT_STICKY }
            // ACTION_START comes from every sync pass. A null intent is the system restarting
            // this START_STICKY service after the process died, and SERVICE_INTERFACE is the
            // system bringing the always-on VPN up at boot. All three mean "filter per the
            // stored policy": reload the rules so a changed domain list takes effect without
            // a restart, and start the loop if it is not running.
            ACTION_START, null, SERVICE_INTERFACE -> {
                val next = currentWebFilter(AgentStore(this))
                if (next.mode == "off") { teardown(); return START_NOT_STICKY }
                rules = next
                synchronized(this) {
                    val gen = supervisor.beginStart()
                    if (gen != null) {
                        cancelPendingRetryLocked()
                        startFilterThreadLocked(gen)
                    }
                }
                return START_STICKY
            }
        }
        return START_NOT_STICKY
    }

    /** The user or the system took the VPN away: report the filter as down, honestly. */
    override fun onRevoke() {
        teardown()
    }

    override fun onDestroy() {
        releaseTunnel()
        super.onDestroy()
    }

    private fun startFilterThreadLocked(gen: Int) {
        val thread = Thread({ runFilter(gen) }, "cendoryx-dns-filter")
        filterThread.set(thread)
        thread.start()
    }

    private fun cancelPendingRetryLocked() {
        val r = pendingRetry ?: return
        pendingRetry = null
        mainHandler.removeCallbacks(r)
    }

    private fun scheduleRetryLocked(retryGen: Int, delayMs: Long) {
        cancelPendingRetryLocked()
        val runnable = object : Runnable {
            override fun run() {
                val next = currentWebFilter(AgentStore(this@DnsFilterVpnService))
                var stopForOffRule = false
                synchronized(this@DnsFilterVpnService) {
                    if (pendingRetry !== this) return
                    pendingRetry = null
                    if (next.mode == "off") {
                        if (supervisor.currentGeneration() != retryGen) return
                        stopForOffRule = true
                    } else {
                        rules = next
                        val gen = supervisor.beginRetry(retryGen) ?: return
                        startFilterThreadLocked(gen)
                    }
                }
                if (stopForOffRule) teardown()
            }
        }
        pendingRetry = runnable
        mainHandler.postDelayed(runnable, delayMs)
        android.util.Log.w("CendoryxVpn", "scheduling filter restart in " + delayMs + "ms")
    }

    private fun teardown() {
        releaseTunnel()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun releaseTunnel() {
        val session: TunnelSession?
        val thread: Thread?
        synchronized(this) {
            cancelPendingRetryLocked()
            supervisor.cancel()
            liveService.compareAndSet(this, null)
            AgentStore(this).setWebFilterActive(false)
            session = activeSession
            activeSession = null
            thread = filterThread.getAndSet(null)
        }
        session?.signalStop()
        if (thread != null && thread !== Thread.currentThread()) {
            try {
                thread.join(STOP_JOIN_TIMEOUT_MS)
            } catch (_: InterruptedException) {
                Thread.currentThread().interrupt()
            }
        }
        session?.closeAll()
    }

    private fun finishRun(gen: Int, failed: Boolean, elapsedMs: Long) {
        val action: DnsFilterSupervisor.FinishAction
        val session: TunnelSession?
        synchronized(this) {
            action = supervisor.finish(gen, failed, ruleActive = rules.mode != "off", elapsedMs = elapsedMs)
            if (action is DnsFilterSupervisor.FinishAction.Ignored) return
            liveService.compareAndSet(this, null)
            AgentStore(this).setWebFilterActive(false)
            session = activeSession
            activeSession = null
            filterThread.set(null)
            if (action is DnsFilterSupervisor.FinishAction.Retry) {
                showState(active = false)
                scheduleRetryLocked(action.retryGen, action.delayMs)
            } else {
                cancelPendingRetryLocked()
            }
        }
        session?.closeAll()
        if (action is DnsFilterSupervisor.FinishAction.Stopped) {
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
        }
    }

    private fun goForeground() {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL_ID, getString(R.string.channel_name), NotificationManager.IMPORTANCE_LOW))
        }
        // Every start passes here, also during a retry wait: say "active" only with a tunnel up.
        val n = notification(active = liveService.get() === this)
        try {
            if (Build.VERSION.SDK_INT >= 34) {
                startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
            } else {
                startForeground(NOTIFICATION_ID, n)
            }
        } catch (e: Exception) {
            // Not fatal for a start the system itself made (always-on); the loop still runs,
            // it is just exposed to background limits again.
            android.util.Log.w("CendoryxVpn", "startForeground failed: " + e.javaClass.simpleName)
        }
    }

    private fun notification(active: Boolean): Notification = Notification.Builder(this, CHANNEL_ID)
        .setContentTitle(getString(if (active) R.string.web_filter_notif_title else R.string.web_filter_notif_down_title))
        .setContentText(getString(if (active) R.string.web_filter_notif_text else R.string.web_filter_notif_down_text))
        .setSmallIcon(android.R.drawable.ic_lock_lock)
        .setOngoing(true)
        .build()

    internal fun showState(active: Boolean) {
        getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification(active))
    }

    private fun runFilter(gen: Int) {
        val store = AgentStore(this)
        val startedAtMs = SystemClock.elapsedRealtime()
        var failed = false
        if (rules.mode == "off") {
            finishRun(gen, failed = false, elapsedMs = 0L)
            return
        }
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
                // Keep the tun fd non-blocking; Os.poll handles waiting with a wake pipe so
                // idle tunnels sleep at 0% CPU and shutdown wakes immediately.
                .setBlocking(false)
            for (resolver in WebFilterPlan.PUBLIC_RESOLVERS_V4) {
                try { builder.addRoute(resolver, 32) } catch (e: IllegalArgumentException) { /* skip */ }
            }
            val fd = builder.establish() ?: throw IllegalStateException("VPN establish returned null")
            val pipe = try {
                Os.pipe()
            } catch (e: Exception) {
                runCatching { fd.close() }
                throw e
            }
            val session = TunnelSession(fd, pipe[0], pipe[1])
            synchronized(this) {
                if (!supervisor.canAttach(gen)) {
                    session.closeAll()
                    return
                }
                activeSession = session
                liveService.set(this)
                store.setWebFilterActive(true)
                showState(active = true)
            }
            val exitReason = interceptDns(session, upstreamHost, gen)
            if (exitReason != DnsFilterLoop.ExitReason.STOPPED) {
                failed = true
            }
        } catch (e: Exception) {
            failed = true
            android.util.Log.w("CendoryxVpn", "filter loop failed", e)
        } finally {
            finishRun(gen, failed = failed, elapsedMs = SystemClock.elapsedRealtime() - startedAtMs)
        }
    }

    private fun interceptDns(session: TunnelSession, upstreamHost: String, gen: Int): DnsFilterLoop.ExitReason {
        val output = FileOutputStream(session.tun.fileDescriptor)
        upstreamAddr = InetAddress.getByName(upstreamHost)
        // Forwarding runs on a small pool: one slow or lost upstream answer (5 s timeout)
        // used to stall every other lookup on the device behind it. Each query gets its own
        // protected socket, so answers can never be matched to the wrong question.
        val forwarders = java.util.concurrent.ThreadPoolExecutor(
            FORWARD_THREADS, FORWARD_THREADS, 30L, java.util.concurrent.TimeUnit.SECONDS,
            java.util.concurrent.ArrayBlockingQueue(FORWARD_QUEUE),
            java.util.concurrent.ThreadPoolExecutor.DiscardPolicy(), // overload: drop, the client retries
        )
        val pollFds = arrayOf(
            StructPollfd().apply {
                fd = session.tun.fileDescriptor
                events = OsConstants.POLLIN.toShort()
            },
            StructPollfd().apply {
                fd = session.wakeRead
                events = OsConstants.POLLIN.toShort()
            },
        )
        val fatalTunEvents = OsConstants.POLLERR or OsConstants.POLLHUP or OsConstants.POLLNVAL
        val pkt = ByteArray(65535)
        try {
            val exitReason = DnsFilterLoop.run(
                isRunning = { synchronized(this) { supervisor.canAttach(gen) } },
                poll = {
                    pollFds[0].revents = 0
                    pollFds[1].revents = 0
                    try {
                        Os.poll(pollFds, -1)
                        DnsFilterLoop.pollOutcome(
                            pollFds[1].revents.toInt(), pollFds[0].revents.toInt(), fatalTunEvents, OsConstants.POLLIN,
                        )
                    } catch (e: ErrnoException) {
                        if (e.errno == OsConstants.EINTR) DnsFilterLoop.PollOutcome.IDLE else DnsFilterLoop.PollOutcome.ERROR
                    } catch (_: Exception) {
                        DnsFilterLoop.PollOutcome.ERROR
                    }
                },
                read = {
                    try {
                        val n = Os.read(session.tun.fileDescriptor, pkt, 0, pkt.size)
                        if (n <= 0) -1 else n
                    } catch (e: ErrnoException) {
                        when (e.errno) {
                            OsConstants.EAGAIN, OsConstants.EINTR -> 0
                            else -> throw e
                        }
                    }
                },
                onPacket = { n -> handlePacket(pkt, n, output, forwarders) },
            )
            if (exitReason != DnsFilterLoop.ExitReason.STOPPED) {
                android.util.Log.w("CendoryxVpn", "filter loop stopped: " + exitReason)
            }
            return exitReason
        } finally {
            forwarders.shutdownNow()
            session.closeAll()
        }
    }

    private fun handlePacket(
        pkt: ByteArray,
        n: Int,
        output: FileOutputStream,
        forwarders: java.util.concurrent.ThreadPoolExecutor,
    ) {
        if (n < DnsReply.HEADER_BYTES) return
        val version = (pkt[0].toInt() shr 4) and 0xF
        val ihl = (pkt[0].toInt() and 0xF) * 4
        val protocol = pkt[9].toInt() and 0xFF
        if (version != 4 || ihl < 20 || protocol != 17 || n < ihl + 8) return
        // Only port 53 is DNS. Other UDP that reaches the tunnel is traffic to a routed
        // public resolver (DoH over QUIC; DoT is TCP and never answered): drop it.
        val dstPort = ((pkt[ihl + 2].toInt() and 0xFF) shl 8) or (pkt[ihl + 3].toInt() and 0xFF)
        if (!WebFilterPlan.isDnsDatagram(dstPort)) return
        val dns = ihl + 8
        val dnsLen = n - dns
        if (dnsLen < 12) return
        val qname = QName.parse(pkt, dns, n) ?: return
        // Read the volatile rule set per query: a policy update swaps it in place.
        // Query names are never logged: they are the operator's browsing history.
        val current = rules
        if (WebFilterPlan.blocked(qname, current.mode, current.domains)) {
            writeNxDomainBack(pkt, dns, output)
            return
        }
        // The read buffer is reused for the next packet: the task owns a copy.
        val request = pkt.copyOf(n)
        forwarders.execute { forward(request, dns, dnsLen, output) }
    }

    private fun forward(request: ByteArray, dns: Int, dnsLen: Int, output: FileOutputStream) {
        val socket = DatagramSocket()
        try {
            if (!protect(socket)) {
                // An unprotected socket would route back into this tunnel and loop.
                android.util.Log.w("CendoryxVpn", "could not protect an upstream socket")
                return
            }
            socket.soTimeout = 5000
            // DatagramPacket(buf, offset, length, addr, port): offset is the DNS message
            // start (dns), length is the DNS payload size (dnsLen).
            socket.send(DatagramPacket(request, dns, dnsLen, upstreamAddr, UPSTREAM_PORT))
            val reply = DatagramPacket(ByteArray(65535), 65535)
            socket.receive(reply)
            writeBack(request, reply.data, reply.length, output)
            failuresInARow.set(0)
        } catch (e: Exception) {
            // A transient DNS failure, never a silent allow: the client times out and retries.
            // The plant network may have changed (Wi-Fi roam, DHCP renew): after repeated
            // failures look the network's resolver up again instead of insisting on the one
            // captured at start.
            if (failuresInARow.incrementAndGet() >= 3) {
                failuresInARow.set(0)
                android.util.Log.w("CendoryxVpn", "upstream DNS failing (" + e.javaClass.simpleName + "); re-reading the network resolver")
                runCatching { InetAddress.getByName(systemDns()) }.getOrNull()?.let { upstreamAddr = it }
            }
        } finally {
            socket.close()
        }
    }

    private fun writeBack(request: ByteArray, answer: ByteArray, answerLen: Int, output: FileOutputStream) {
        val reply = DnsReply.build(request, answer, answerLen) ?: return
        try {
            // Forwarders answer concurrently; one tun write must not interleave with another.
            synchronized(output) {
                output.write(reply, 0, reply.size)
                output.flush()
            }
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

    private fun currentWebFilter(store: AgentStore): WebFilterRule {
        val off = WebFilterRule("off", emptyList())
        val snapshot = store.policySnapshot() ?: return off
        val rules = try {
            val obj = id.cendoryx.agent.core.Json.parseObject(snapshot)
            @Suppress("UNCHECKED_CAST")
            (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
        } catch (e: id.cendoryx.agent.core.JsonException) {
            return off
        }
        return id.cendoryx.agent.core.PolicyRules.parse(rules).rules.filterIsInstance<WebFilterRule>().firstOrNull() ?: off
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
