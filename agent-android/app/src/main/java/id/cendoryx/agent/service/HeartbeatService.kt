package id.cendoryx.agent.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.os.SystemClock
import android.util.Log
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.DoorbellLoop
import id.cendoryx.agent.core.DoorbellWake
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AgentSync
import id.cendoryx.agent.work.AgentScheduler
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Owns the doorbell long-poll loop outside [AgentSync.runOnce]'s lock (A2, superseding
 * ADR 0035 §3). WorkManager (15 min) stays as a watchdog and single start point is the end
 * of [AgentSync.runOnce] when ENROLLED as Device Owner.
 *
 * Uses `systemExempted` on Android 14+ when Device Owner (avoiding Android 15 `dataSync`
 * 6-hour and BOOT_COMPLETED restrictions). Non-Device-Owner stays `dataSync` without a loop.
 * Note: under Doze without charger, network may still be deferred; no "instant" promise.
 */
class HeartbeatService : Service() {
    private val loopRunning = AtomicBoolean(false)
    @Volatile private var stopping = false
    @Volatile private var loopThread: Thread? = null
    private val networkWaitLock = Object()
    @Volatile private var networkCallback: ConnectivityManager.NetworkCallback? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        val n = Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.notif_title))
            .setContentText(getString(R.string.notif_text))
            .setSmallIcon(android.R.drawable.ic_lock_lock)
            .setOngoing(true)
            .build()
        val isDo = CendoryxAdminReceiver.isDeviceOwner(this)
        if (Build.VERSION.SDK_INT >= 34 && isDo) {
            startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
        } else if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIFICATION_ID, n)
        }
        AgentScheduler.schedulePeriodic(this)
        if (!isDo) {
            isRunning = false
            notifyStateChanged()
            Log.i(TAG, "heartbeat service started non-DO (dataSync, no doorbell loop)")
            return START_NOT_STICKY
        }
        stopping = false
        isRunning = true
        notifyStateChanged()
        if (loopRunning.compareAndSet(false, true)) {
            val thread = Thread({ runDoorbellLoop() }, "cendoryx-doorbell")
            loopThread = thread
            thread.start()
            Log.i(TAG, "heartbeat service started; doorbell loop owning signal")
        }
        return START_STICKY
    }

    private fun runDoorbellLoop() {
        try {
            val store = AgentStore(this)
            var failureStreak = 0
            while (!stopping) {
                if (store.state().phase != AgentPhase.ENROLLED) {
                    Log.i(TAG, "stopping doorbell loop: phase is not ENROLLED")
                    stopSelf()
                    return
                }
                val hold = store.doorbellHoldSeconds()
                val lastGood = store.doorbellLastGoodSeconds()
                val lockedUntil = store.doorbellLockedUntil()
                val result = AgentSync.signalOnce(applicationContext, hold)
                if (stopping) return
                val decision = DoorbellLoop.decide(
                    DoorbellLoop.SignalStep(
                        outcome = result.outcome,
                        reasons = result.reasons,
                        cursor = result.cursor,
                        elapsedSeconds = result.elapsedSeconds,
                        holdSeconds = hold,
                        lastGoodSeconds = lastGood,
                        lockedUntilEpochMs = lockedUntil,
                        failureStreak = failureStreak,
                        nowEpochMs = System.currentTimeMillis(),
                    ),
                )
                when (decision) {
                    is DoorbellLoop.NextAction.VerifyAuthThenBackoff -> {
                        val report = runSyncWithWakeLock { AgentSync.runOnce(applicationContext) }
                        if (report.kind == AgentSync.RunKind.REENROLL_REQUIRED || store.state().phase != AgentPhase.ENROLLED) {
                            Log.i(TAG, "doorbell loop stopping after runOnce confirmed re-enroll")
                            stopSelf()
                            return
                        }
                        failureStreak = decision.nextFailureStreak
                        sleepInterruptibly(decision.delayMs)
                    }
                    DoorbellLoop.NextAction.WaitForNetwork -> {
                        failureStreak = waitForNetwork(failureStreak)
                    }
                    is DoorbellLoop.NextAction.HoldAgain -> {
                        failureStreak = 0
                        decision.cursorToSave?.let(store::saveDoorbellCursor)
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                    }
                    is DoorbellLoop.NextAction.SyncNow -> {
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                        var policyFetchFailed = false
                        val drain = DoorbellLoop.drainSync(
                            runSyncOnce = {
                                val report = runSyncWithWakeLock { AgentSync.runOnce(applicationContext) }
                                if (report.sync?.policyFetchFailed == true) policyFetchFailed = true
                                (report.kind == AgentSync.RunKind.OK) to (report.sync?.claimed ?: 0)
                            },
                            isUnauthorized = { store.state().phase != AgentPhase.ENROLLED },
                        )
                        if (drain.stopService) {
                            stopSelf()
                            return
                        }
                        if (drain.ok) {
                            // Persist cursor ONLY after sync succeeds so a failed pass never loses the signal.
                            decision.cursorToSave?.let(store::saveDoorbellCursor)
                            failureStreak = 0
                            if (policyFetchFailed) {
                                // Retry policy fetch once with jitter without stalling outbox, commands, or hold.
                                AgentScheduler.scheduleRetryAfter(applicationContext, DoorbellLoop.backoffDelayMs(0))
                            }
                        } else {
                            val delayMs = DoorbellLoop.backoffDelayMs(failureStreak)
                            failureStreak++
                            sleepInterruptibly(delayMs)
                        }
                    }
                    is DoorbellLoop.NextAction.Backoff -> {
                        failureStreak = decision.nextFailureStreak
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                        sleepInterruptibly(decision.delayMs)
                    }
                }
            }
        } catch (_: InterruptedException) {
            // Clean shutdown.
        } catch (t: Throwable) {
            Log.w(TAG, "doorbell loop stopped unexpectedly: " + t.javaClass.simpleName)
        } finally {
            unregisterNetworkCallback()
            loopRunning.set(false)
            isRunning = false
            notifyStateChanged()
        }
    }

    private fun <T> runSyncWithWakeLock(block: () -> T): T {
        val pm = getSystemService(PowerManager::class.java)
        val wl = runCatching {
            pm?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "cendoryx:doorbell-sync")?.apply {
                setReferenceCounted(false)
                acquire(SYNC_WAKELOCK_TIMEOUT_MS)
            }
        }.getOrNull()
        return try {
            block()
        } finally {
            runCatching { if (wl?.isHeld == true) wl.release() }
        }
    }

    private fun waitForNetwork(failureStreak: Int): Int {
        val cm = getSystemService(ConnectivityManager::class.java)
        if (cm == null) {
            sleepInterruptibly(DoorbellLoop.backoffDelayMs(failureStreak))
            return failureStreak + 1
        }
        val latch = CountDownLatch(1)
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                latch.countDown()
                synchronized(networkWaitLock) { networkWaitLock.notifyAll() }
            }
        }
        var nextStreak = failureStreak
        try {
            networkCallback = callback
            cm.registerDefaultNetworkCallback(callback)
            // Guard race where connectivity returned between the failed poll and registration.
            if (!AgentSync.isNetworkConnected(applicationContext) && !stopping) {
                synchronized(networkWaitLock) {
                    while (!stopping && latch.count > 0 && !AgentSync.isNetworkConnected(applicationContext)) {
                        networkWaitLock.wait(30_000L)
                    }
                }
            }
            if (stopping) return nextStreak
            if (!AgentSync.isNetworkConnected(applicationContext)) {
                // onAvailable fired before activeNetwork became valid: jittered backoff prevents tight spins.
                sleepInterruptibly(DoorbellLoop.backoffDelayMs(nextStreak))
                nextStreak++
            } else {
                // Jittered reconnect delay prevents the fleet from hitting the server at once after an outage.
                sleepInterruptibly(DoorbellLoop.backoffDelayMs(0))
                nextStreak = 0
            }
        } catch (_: Exception) {
            sleepInterruptibly(DoorbellLoop.backoffDelayMs(nextStreak))
            nextStreak++
        } finally {
            unregisterNetworkCallback()
        }
        return nextStreak
    }

    private fun unregisterNetworkCallback() {
        val cb = networkCallback ?: return
        networkCallback = null
        val cm = getSystemService(ConnectivityManager::class.java)
        runCatching { cm?.unregisterNetworkCallback(cb) }
    }

    private fun sleepInterruptibly(delayMs: Long) {
        val boundedMs = delayMs.coerceAtMost(DoorbellLoop.BACKOFF_MAX_SECONDS * 1000L)
        if (boundedMs <= 0L || stopping) return
        synchronized(networkWaitLock) {
            val end = SystemClock.elapsedRealtime() + boundedMs
            while (!stopping) {
                val left = end - SystemClock.elapsedRealtime()
                if (left <= 0L) return
                networkWaitLock.wait(left)
            }
        }
    }

    override fun onDestroy() {
        stopping = true
        isRunning = false
        notifyStateChanged()
        unregisterNetworkCallback()
        synchronized(networkWaitLock) { networkWaitLock.notifyAll() }
        DoorbellWake.wake()
        loopThread?.interrupt()
        loopThread = null
        super.onDestroy()
    }

    private fun ensureChannel() {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL_ID, getString(R.string.channel_name), NotificationManager.IMPORTANCE_LOW))
        }
    }

    private fun notifyStateChanged() {
        sendBroadcast(Intent(ACTION_STATE_CHANGED).setPackage(packageName))
    }

    companion object {
        const val ACTION_STATE_CHANGED = "id.cendoryx.agent.HEARTBEAT_STATE_CHANGED"
        private const val TAG = "CendoryxHeartbeat"
        private const val CHANNEL_ID = "agent_status"
        private const val NOTIFICATION_ID = 1
        private const val SYNC_WAKELOCK_TIMEOUT_MS = 2 * 60_000L
        @Volatile var isRunning = false
            private set

        fun start(context: Context) {
            context.startForegroundService(Intent(context, HeartbeatService::class.java))
        }
    }
}
