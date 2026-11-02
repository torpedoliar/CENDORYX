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

/**
 * Foreground service placeholder for the future heartbeat / command channel.
 * STUB: no network loop, no scheduling. It only keeps the agent visible as a
 * managed-device notification so the wiring (type, permission, channel) is proven.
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
        Log.i(TAG, "heartbeat service started (stub, no network loop)")
        // TODO(ADR 0030 / stream F): schedule heartbeat per agent-server protocol.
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
