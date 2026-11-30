package id.cendoryx.agent.sync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.MediaPlayer
import android.media.RingtoneManager
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.ResultReceiver
import android.os.SystemClock
import android.util.Log
import id.cendoryx.agent.R
import id.cendoryx.agent.core.ExecutionResult
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/** Keeps the process out of the cached-app freezer until the ring and its cleanup finish. */
class RingService : Service() {
    private val handler = Handler(Looper.getMainLooper())
    private var playback: RingPlayback? = null
    private var startResult: ResultReceiver? = null

    override fun onBind(intent: Intent?): IBinder? = null

    @Suppress("DEPRECATION") // The untyped getter also works on API 26–32; this service is private.
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val result = intent?.getParcelableExtra<ResultReceiver>(EXTRA_RESULT)
        if (playback != null) {
            result?.reply("alarm already active")
            return START_NOT_STICKY
        }
        startResult = result
        try {
            goForeground()
            val deadline = intent?.getLongExtra(EXTRA_DEADLINE, 0L) ?: 0L
            val timeLeft = deadline - SystemClock.elapsedRealtime()
            if (timeLeft <= 0) {
                finish("alarm start timed out")
            } else {
                handler.postDelayed({ finish("alarm start timed out") }, timeLeft)
                preparePlayback(deadline)
            }
        } catch (e: Exception) {
            finish("alarm could not play: ${e.javaClass.simpleName}")
        }
        return START_NOT_STICKY
    }

    private fun preparePlayback(deadline: Long) {
        val audio = getSystemService(AudioManager::class.java) ?: return finish("audio service unavailable")
        val type = if (RingtoneManager.getActualDefaultRingtoneUri(this, RingtoneManager.TYPE_ALARM) != null) {
            RingtoneManager.TYPE_ALARM
        } else RingtoneManager.TYPE_RINGTONE
        // The symbolic URI lets Android use the cached sound even for a custom alarm tone.
        val uri = RingtoneManager.getDefaultUri(type)
        val player = MediaPlayer()
        val stream = AudioManager.STREAM_ALARM
        val ring = RingPlayback({ audio.getStreamVolume(stream) }, { audio.setStreamVolume(stream, it, 0) }, player::release)
        playback = ring
        player.setAudioAttributes(AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_ALARM)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
            .build())
        // Keep the timeout runnable even if the screen turns off while the alarm plays.
        player.setWakeMode(this, PowerManager.PARTIAL_WAKE_LOCK)
        player.setDataSource(this, uri)
        player.isLooping = true
        player.setOnErrorListener { _, what, extra ->
            finish("alarm playback error ($what/$extra)")
            true
        }
        player.setOnPreparedListener {
            if (SystemClock.elapsedRealtime() >= deadline) {
                finish("alarm start timed out")
            } else {
                try {
                    ring.start(audio.getStreamMaxVolume(stream), player::start)
                    handler.removeCallbacksAndMessages(null)
                    handler.postDelayed({ finish() }, RING_DURATION_MS)
                    replyStarted()
                } catch (e: Exception) {
                    finish("alarm could not play: ${e.javaClass.simpleName}")
                }
            }
        }
        player.prepareAsync()
    }

    private fun goForeground() {
        val manager = getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL_ID, getString(R.string.channel_name), NotificationManager.IMPORTANCE_LOW))
        startForeground(NOTIFICATION_ID, Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.ring_notification_title))
            .setSmallIcon(android.R.drawable.ic_lock_lock)
            .setOngoing(true)
            .build())
    }

    private fun finish(error: String? = null) {
        cleanup()
        replyStarted(error)
        stopSelf()
    }

    private fun cleanup() {
        handler.removeCallbacksAndMessages(null)
        runCatching { playback?.close() }.onFailure { Log.w("CendoryxRing", "alarm cleanup failed", it) }
        playback = null
    }

    private fun replyStarted(error: String? = null) {
        val receiver = startResult
        startResult = null
        receiver?.reply(error)
    }

    override fun onDestroy() {
        cleanup()
        replyStarted("alarm service stopped before playback")
        super.onDestroy()
    }

    companion object {
        private const val CHANNEL_ID = "agent_status"
        private const val NOTIFICATION_ID = 3
        private const val RING_DURATION_MS = 30_000L
        private const val START_TIMEOUT_MS = 10_000L
        private const val EXTRA_DEADLINE = "deadline"
        private const val EXTRA_RESULT = "result"
        private const val EXTRA_ERROR = "error"

        // The sync worker is off-main. A Device Owner may start a foreground service from
        // the background; don't report success until the service actually starts playback.
        internal fun play(context: Context): ExecutionResult {
            val started = CompletableFuture<ExecutionResult>()
            val receiver = object : ResultReceiver(null) {
                override fun onReceiveResult(resultCode: Int, resultData: Bundle?) {
                    started.complete(if (resultCode == 0) ExecutionResult.Succeeded
                    else ExecutionResult.Failed(resultData?.getString(EXTRA_ERROR) ?: "alarm could not play"))
                }
            }
            val intent = Intent(context, RingService::class.java)
                .putExtra(EXTRA_DEADLINE, SystemClock.elapsedRealtime() + START_TIMEOUT_MS)
                .putExtra(EXTRA_RESULT, receiver)
            return try {
                context.startForegroundService(intent)
                started.get(START_TIMEOUT_MS, TimeUnit.MILLISECONDS)
            } catch (e: InterruptedException) {
                Thread.currentThread().interrupt()
                ExecutionResult.Failed("alarm start interrupted")
            } catch (e: java.util.concurrent.TimeoutException) {
                ExecutionResult.Failed("alarm start timed out")
            } catch (e: RuntimeException) {
                ExecutionResult.Failed("alarm service could not start: ${e.javaClass.simpleName}")
            }
        }

        private fun ResultReceiver.reply(error: String?) =
            send(if (error == null) 0 else 1, error?.let { Bundle().apply { putString(EXTRA_ERROR, it) } })
    }
}
