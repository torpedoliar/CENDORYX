package id.cendoryx.agent.ui

import android.app.Activity
import android.app.AlertDialog
import android.text.InputType
import android.util.Log
import android.view.View
import android.widget.EditText
import android.widget.Toast
import id.cendoryx.agent.R
import id.cendoryx.agent.core.AppsRule
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AgentSync
import id.cendoryx.agent.work.AgentScheduler
import java.util.concurrent.Executor

/**
 * Leaving the kiosk on the device (design-system §12b, ADR 0055): five taps on the header
 * within three seconds open a PIN prompt; the admin's PIN pauses the kiosk hold for
 * [PAUSE_MS] so IT can work on the device, after which the next resume locks it again.
 * Wrong PINs are throttled (five misses → five minutes).
 */
class KioskExitGesture(
    private val activity: Activity,
    private val store: AgentStore,
    private val outbox: id.cendoryx.agent.core.EventOutbox = AgentSync.outbox(activity),
    private val onTap: (() -> Unit)? = null,
    private val onExit: () -> Unit,
) {
    private var taps = 0
    private var firstTapMs = 0L
    internal var backgroundExecutor: Executor = Executor { task -> Thread(task).start() }

    fun attach(view: View) {
        view.setOnClickListener {
            onTap?.invoke()
            val now = System.currentTimeMillis()
            if (now - firstTapMs > WINDOW_MS) { taps = 0; firstTapMs = now }
            taps++
            if (taps >= TAPS) { taps = 0; prompt() }
        }
    }

    private fun prompt() {
        val pin = kioskRule(store)?.exitPin ?: store.lastSafeKiosk()?.exitPin
        if (pin == null) {
            toast(R.string.kiosk_exit_no_pin)
            return
        }
        if (store.exitPinThrottle().locked(System.currentTimeMillis())) {
            toast(R.string.kiosk_exit_locked)
            return
        }
        val input = EditText(activity).apply {
            inputType = InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_VARIATION_PASSWORD
            textSize = 24f
            minHeight = (56 * resources.displayMetrics.density).toInt()
            setHint(R.string.kiosk_exit_hint)
        }
        AlertDialog.Builder(activity)
            .setTitle(R.string.kiosk_exit_title)
            .setView(input)
            .setNegativeButton(R.string.cancel, null)
            .setPositiveButton(R.string.kiosk_exit_ok) { _, _ ->
                val typed = input.text.toString()
                // PBKDF2 with 100k+ iterations takes a moment: never on the main thread.
                backgroundExecutor.execute {
                    val ok = pin.matches(typed)
                    val event = if (ok) "kiosk_exit" else "kiosk_exit_pin_failed"
                    // No PIN or verifier in telemetry. A disk/Keystore error must not trap
                    // an authorized technician inside an otherwise unusable kiosk.
                    runCatching {
                        outbox.append("agent_lifecycle", mapOf("event" to event), System.currentTimeMillis())
                        AgentScheduler.syncNow(activity.applicationContext)
                    }.onFailure { Log.e("CendoryxKiosk", "could not queue kiosk telemetry: " + it.javaClass.simpleName) }
                    activity.runOnUiThread { onResult(ok) }
                }
            }
            .show()
    }

    private fun onResult(ok: Boolean) {
        val now = System.currentTimeMillis()
        if (ok) {
            store.setExitPinThrottle(id.cendoryx.agent.core.ExitPinThrottle())
            store.setKioskPausedUntil(now + PAUSE_MS, now, android.os.SystemClock.elapsedRealtime())
            toast(R.string.kiosk_exit_done)
            onExit()
        } else {
            store.setExitPinThrottle(store.exitPinThrottle().afterFailure(now))
            toast(R.string.kiosk_exit_wrong)
        }
    }

    private fun toast(res: Int) = Toast.makeText(activity, res, Toast.LENGTH_LONG).show()

    companion object {
        const val TAPS = 5
        const val WINDOW_MS = 3_000L
        const val PAUSE_MS = 15 * 60 * 1000L

        fun paused(store: AgentStore): Boolean = store.isKioskPaused()

        fun kioskRule(store: AgentStore): KioskRule? {
            val snapshot = store.policySnapshot() ?: return null
            val rules = try {
                @Suppress("UNCHECKED_CAST")
                (Json.parseObject(snapshot)["rules"] as? Map<String, Any?>) ?: emptyMap()
            } catch (e: JsonException) {
                return null
            }
            return PolicyRules.parse(rules).rules.filterIsInstance<KioskRule>().firstOrNull()
        }

        fun policyRulesMap(store: AgentStore): Map<String, Any?> {
            val snapshot = store.policySnapshot() ?: return emptyMap()
            return try {
                @Suppress("UNCHECKED_CAST")
                (Json.parseObject(snapshot)["rules"] as? Map<String, Any?>) ?: emptyMap()
            } catch (e: JsonException) {
                emptyMap()
            }
        }

        fun blockedPackages(store: AgentStore): Set<String> =
            PolicyRules.parse(policyRulesMap(store)).rules
                .filterIsInstance<AppsRule>()
                .firstOrNull()?.blocked?.toSet() ?: emptySet()
    }
}
