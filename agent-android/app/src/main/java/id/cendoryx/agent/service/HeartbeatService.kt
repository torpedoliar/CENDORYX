package id.cendoryx.agent.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.util.Log
import id.cendoryx.agent.R
import id.cendoryx.agent.work.AgentScheduler

/**
 * The agent's visible "this device is managed" notification, and a manual kick for the sync.
 *
 * HONEST SCOPE (ADR 0035): this service does **not** own the heartbeat loop. WorkManager owns
 * it (15-minute minimum period, survives reboot, Doze-friendly); a foreground service is a
 * poor scheduler under Android 12+ background limits and Android 15 dataSync time limits.
 * Starting this service schedules the periodic work and runs one pass immediately.
 */
class HeartbeatService : Service() {
    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        val n = Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.notif_title))
            .setContentText(getString(R.string.notif_text))
            .setSmallIcon(android.R.drawable.ic_lock_lock)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIFICATION_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIFICATION_ID, n)
        }
        isRunning = true
        AgentScheduler.schedulePeriodic(this)
        AgentScheduler.syncNow(this)
        Log.i(TAG, "heartbeat service started; periodic sync scheduled")
        return START_STICKY
    }

    override fun onDestroy() {
        isRunning = false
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
