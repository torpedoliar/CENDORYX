package id.cendoryx.agent.ui

import android.content.Context
import android.media.AudioManager
import android.media.ToneGenerator
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager

/**
 * Three-channel operator feedback (design-system §8): the caller shows the colour, this
 * class adds vibration and a tone. Success is one short buzz and a high ack tone; failure is
 * a double buzz and a low nack tone, so a gloved operator on a loud floor can tell them
 * apart without looking. Every channel is best effort: a device without a vibrator or with
 * the notification stream muted still gets the visual signal.
 */
class OperatorFeedback(context: Context) {
    private val appContext = context.applicationContext
    private val main = Handler(Looper.getMainLooper())

    fun success() {
        vibrate(longArrayOf(0, 80))
        tone(ToneGenerator.TONE_PROP_ACK, 150)
    }

    fun failure() {
        vibrate(longArrayOf(0, 120, 100, 120))
        tone(ToneGenerator.TONE_PROP_NACK, 300)
    }

    private fun vibrate(pattern: LongArray) {
        try {
            val vibrator: Vibrator? = if (Build.VERSION.SDK_INT >= 31) {
                appContext.getSystemService(VibratorManager::class.java)?.defaultVibrator
            } else {
                @Suppress("DEPRECATION")
                appContext.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
            }
            if (vibrator == null || !vibrator.hasVibrator()) return
            vibrator.vibrate(VibrationEffect.createWaveform(pattern, -1))
        } catch (_: Exception) {
            // Feedback must never break the shift flow.
        }
    }

    private fun tone(type: Int, durationMs: Int) {
        try {
            val gen = ToneGenerator(AudioManager.STREAM_NOTIFICATION, 80)
            gen.startTone(type, durationMs)
            main.postDelayed({ gen.release() }, durationMs + 100L)
        } catch (_: Exception) {
            // ToneGenerator can fail when the audio service is busy; colour + vibration remain.
        }
    }
}
