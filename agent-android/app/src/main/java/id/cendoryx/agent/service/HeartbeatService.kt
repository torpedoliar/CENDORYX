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
            Log.i(TAG, "heartbeat service started non-DO (dataSync, no doorbell loop)")
            return START_NOT_STICKY
        }
        stopping = false
        isRunning = true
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
                    DoorbellLoop.NextAction.StopService -> {
                        Log.i(TAG, "doorbell loop stopping on unauthorized")
                        stopSelf()
                        return
                    }
                    DoorbellLoop.NextAction.WaitForNetwork -> {
                        waitForNetwork()
                    }
                    is DoorbellLoop.NextAction.HoldAgain -> {
                        failureStreak = 0
                        decision.cursorToSave?.let(store::saveDoorbellCursor)
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                    }
                    is DoorbellLoop.NextAction.SyncNow -> {
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                        val drain = DoorbellLoop.drainSync(
                            runSyncOnce = {
                                val report = AgentSync.runOnce(applicationContext)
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
                        } else {
                            val delay = DoorbellLoop.backoffSeconds(failureStreak)
                            failureStreak++
                            sleepInterruptibly(delay * 1000L)
                        }
                    }
                    is DoorbellLoop.NextAction.Backoff -> {
                        failureStreak = decision.nextFailureStreak
                        store.saveDoorbell(decision.nextHoldSeconds, decision.lastGoodSeconds, decision.lockedUntilEpochMs)
                        sleepInterruptibly(decision.delaySeconds * 1000L)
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
        }
    }

    private fun waitForNetwork() {
        val cm = getSystemService(ConnectivityManager::class.java)
        if (cm == null) {
            sleepInterruptibly(DoorbellLoop.BACKOFF_MIN_SECONDS * 1000L)
            return
        }
        val latch = CountDownLatch(1)
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                latch.countDown()
                synchronized(networkWaitLock) { networkWaitLock.notifyAll() }
            }
        }
        try {
            networkCallback = callback
            cm.registerDefaultNetworkCallback(callback)
            // Guard race where connectivity returned between the failed poll and registration.
            if (AgentSync.isNetworkConnected(applicationContext) || stopping) return
            synchronized(networkWaitLock) {
                while (!stopping && latch.count > 0 && !AgentSync.isNetworkConnected(applicationContext)) {
                    networkWaitLock.wait(30_000L)
                }
            }
        } catch (_: Exception) {
            sleepInterruptibly(DoorbellLoop.BACKOFF_MIN_SECONDS * 1000L)
        } finally {
            unregisterNetworkCallback()
        }
    }

    private fun unregisterNetworkCallback() {
        val cb = networkCallback ?: return
        networkCallback = null
        val cm = getSystemService(ConnectivityManager::class.java)
        runCatching { cm?.unregisterNetworkCallback(cb) }
    }

    private fun sleepInterruptibly(delayMs: Long) {
        if (delayMs <= 0L || stopping) return
        synchronized(networkWaitLock) {
            val end = System.currentTimeMillis() + delayMs
            while (!stopping) {
                val left = end - System.currentTimeMillis()
                if (left <= 0L) return
                networkWaitLock.wait(left)
            }
        }
    }

    override fun onDestroy() {
        stopping = true
        isRunning = false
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

    companion object {
        private const val TAG = "CendoryxHeartbeat"
        private const val CHANNEL_ID = "agent_status"
        private const val NOTIFICATION_ID = 1
        @Volatile var isRunning = false
            private set

        fun start(context: Context) {
            context.startForegroundService(Intent(context, HeartbeatService::class.java))
        }
    }
}
