package id.cendoryx.agent.ui

import android.Manifest
import android.app.Activity
import android.app.ActivityManager
import android.app.AlertDialog
import android.app.admin.DevicePolicyManager
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import android.widget.Toast
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.ShiftEvents
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.service.HeartbeatService
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AgentSync
import id.cendoryx.agent.work.AgentScheduler
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.concurrent.Executors

/**
 * Operator status screen. Schedule a sync, start the (cosmetic) foreground service,
 * confirm a pending `wipe` (two dialogs, ADR 0028 §4), and use Shift Check In / End Shift.
 * Shift status is a local queued state, not a server-confirmed custody claim.
 *
 * Never renders a token, credential, or stored shift employee ID: only "present/absent",
 * the masked enrollment token, and whether a shift is locally checked in.
 */
class StatusActivity : Activity() {
    private lateinit var store: AgentStore

    /** wipeData and the acknowledgement both block; neither may run on the main thread. */
    private val io = Executors.newSingleThreadExecutor()

    /**
     * True while a Check In / End Shift write is on the io executor. The shift marker is
     * persisted on that thread, so render()'s button state lags the tap: without this
     * guard a double-tap queues two logins (or two logouts) before the marker lands.
     */
    private var shiftBusy = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_status)
        store = AgentStore(this)

        findViewById<Button>(R.id.start_service).setOnClickListener {
            HeartbeatService.start(this)
            AgentScheduler.schedulePeriodic(this)
            AgentScheduler.syncNow(this)
            render()
        }
        findViewById<Button>(R.id.sync_now).setOnClickListener {
            AgentScheduler.schedulePeriodic(this)
            AgentScheduler.syncNow(this)
            toast(R.string.sync_scheduled)
        }
        findViewById<Button>(R.id.check_in).setOnClickListener { checkInDialog() }
        findViewById<Button>(R.id.end_shift).setOnClickListener { endShiftDialog() }
        findViewById<Button>(R.id.wipe_confirm).setOnClickListener { firstWipeDialog() }
        findViewById<Button>(R.id.wipe_dismiss).setOnClickListener {
            store.pendingWipeId()?.let { AgentSync.dismissWipe(this, it) }
            render()
        }
        requestNotificationPermissionIfNeeded()
    }

    override fun onResume() {
        super.onResume()
        render()
        applyKioskSelfPin()
    }

    /**
     * Kiosk single-app UX (ADR 0045 follow-up): a background worker cannot reliably launch
     * another app into lock task — Android's background-activity-launch rules silently drop
     * it — so the platform-standard pattern is used instead: the allowlisted app itself calls
     * startLockTask() when it is in front. With a single-package allowlist that names THIS
     * app, the status screen pins itself; any other shape releases the pin it set.
     */
    private fun applyKioskSelfPin() {
        val dpm = getSystemService(DevicePolicyManager::class.java) ?: return
        if (!dpm.isDeviceOwnerApp(packageName)) return
        val snapshot = store.policySnapshot() ?: return
        val rules = try {
            val obj = Json.parseObject(snapshot)
            @Suppress("UNCHECKED_CAST")
            (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
        } catch (e: JsonException) {
            return
        }
        val kiosk = PolicyRules.parse(rules).rules.filterIsInstance<KioskRule>().firstOrNull()
        val pinSelf = kiosk?.allowlist?.singleOrNull() == packageName
        val manager = getSystemService(ActivityManager::class.java)
        val locked = manager?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        try {
            if (pinSelf && !locked) {
                startLockTask() // the app is allowlisted by the applied policy, so this holds
            } else if (!pinSelf && locked) {
                stopLockTask()
            }
        } catch (e: Exception) {
            // Not allowlisted yet (policy still applying) or the platform refused; the next
            // resume retries, and the applied-state report already records the rule outcome.
        }
    }

    override fun onDestroy() {
        io.shutdown()
        super.onDestroy()
    }

    private fun render() {
        val state = store.state()
        val config = store.config()
        text(R.id.device_owner, R.string.status_device_owner, getString(if (CendoryxAdminReceiver.isDeviceOwner(this)) R.string.yes else R.string.no))
        text(R.id.server, R.string.status_server, store.serverUrl() ?: getString(R.string.not_configured))

        val phaseLabel = when (state.phase) {
            AgentPhase.ENROLLED -> R.string.phase_enrolled
            AgentPhase.REENROLL_REQUIRED -> R.string.phase_reenroll
            AgentPhase.UNENROLLED -> R.string.phase_unenrolled
        }
        text(R.id.phase, R.string.status_phase, getString(phaseLabel))

        val deviceId = store.deviceId() ?: getString(R.string.not_configured)
        text(R.id.enrollment, R.string.status_enrollment, deviceId)

        val credential = when {
            state.credential == null -> getString(R.string.credential_absent)
            state.credential.expiresAtEpochMs != null ->
                getString(R.string.credential_present_until, formatTime(state.credential.expiresAtEpochMs))
            else -> getString(R.string.credential_present)
        }
        text(R.id.credential, R.string.status_credential, credential)

        text(R.id.token, R.string.status_token, config?.let { EnrollmentConfig.mask(it.token) } ?: getString(R.string.absent))

        val lastRun = store.lastRun()
        val lastSync = if (lastRun == null) {
            getString(R.string.never)
        } else {
            getString(R.string.sync_entry, formatTime(lastRun.atEpochMs), lastRun.outcome) +
                (lastRun.detail?.let { " — " + it } ?: "")
        }
        text(R.id.last_sync, R.string.status_last_sync, lastSync)

        // Seen vs applied: seeing a version only means it was fetched and stored; applied
        // means every rule reached a terminal outcome (ADR 0038, ADR 0041).
        val seen = store.policyVersionSeen()
        val apply = store.policyApplyResult()
        val policyText = when {
            seen == null -> getString(R.string.absent)
            apply == null || apply.version != seen ->
                getString(R.string.status_policy_seen_only, seen)
            else -> getString(
                R.string.status_policy_applied, seen, apply.level(),
                apply.outcomes.joinToString { it.rule + "=" + it.state.wire },
            )
        }
        text(R.id.policy_apply, R.string.status_policy_apply, policyText)

        val error = state.lastError ?: store.configError()
        findViewById<TextView>(R.id.last_error).apply {
            visibility = if (error == null) View.GONE else View.VISIBLE
            if (error != null) text = getString(R.string.status_last_error, error)
        }
        text(R.id.service, R.string.status_service, getString(if (HeartbeatService.isRunning) R.string.running else R.string.stopped))

        val activeShift = store.activeShift() != null
        text(R.id.shift_status, R.string.shift_status, getString(if (activeShift) R.string.shift_active else R.string.shift_none))
        // Named Check In only exists on shared_login groups (ADR 0009): the server would
        // reject the login anywhere else with an alert, and until a heartbeat has named the
        // mode the screen stays closed (fail closed on an unknown mode). End Shift remains
        // so a locally queued shift can still be ended.
        val sharedLogin = store.deviceMode() == "shared_login"
        findViewById<EditText>(R.id.shift_employee).visibility = if (sharedLogin) View.VISIBLE else View.GONE
        findViewById<Button>(R.id.check_in).visibility = if (sharedLogin) View.VISIBLE else View.GONE
        findViewById<EditText>(R.id.shift_employee).isEnabled = !activeShift
        findViewById<Button>(R.id.check_in).isEnabled = !activeShift
        findViewById<Button>(R.id.end_shift).isEnabled = activeShift

        val pendingWipe = store.pendingWipeId()
        findViewById<View>(R.id.wipe_section).visibility = if (pendingWipe == null) View.GONE else View.VISIBLE
    }

    // ---- shift custody: the server resolves operators and custody state ----------------

    private fun checkInDialog() {
        if (store.activeShift() != null) return
        AlertDialog.Builder(this)
            .setTitle(R.string.shift_login_dialog_title)
            .setMessage(R.string.shift_login_dialog_message)
            .setNegativeButton(R.string.cancel, null)
            .setPositiveButton(R.string.shift_confirm) { _, _ -> submitCheckIn() }
            .show()
    }

    private fun submitCheckIn() {
        val employeeInput = findViewById<EditText>(R.id.shift_employee)
        val employeeId = employeeInput.text.toString().trim()
        try {
            ShiftEvents.loginPayload(employeeId)
        } catch (e: IllegalArgumentException) {
            employeeInput.error = getString(R.string.shift_invalid_employee)
            return
        }
        if (shiftBusy || store.activeShift() != null) return
        employeeInput.error = null
        val appContext = applicationContext
        // The outbox append does file I/O plus Keystore encryption and must not run on the
        // main thread (the dialog's click handler). A failure must surface, not vanish:
        // shiftLogin rolls its marker back, and a silent success toast here would claim
        // custody the server never heard about.
        shiftBusy = true
        io.execute {
            var failed = false
            try {
                AgentSync.shiftLogin(appContext, employeeId)
            } catch (e: Exception) {
                failed = true
                android.util.Log.w("CendoryxStatus", "shift login could not be queued", e)
            }
            runOnUiThread {
                shiftBusy = false
                if (failed) {
                    toast(R.string.shift_queue_failed)
                } else {
                    employeeInput.setText("")
                    toast(R.string.shift_queued)
                }
                render()
            }
        }
    }

    private fun endShiftDialog() {
        if (store.activeShift() == null) return
        AlertDialog.Builder(this)
            .setTitle(R.string.shift_logout_dialog_title)
            .setMessage(R.string.shift_logout_dialog_message)
            .setNegativeButton(R.string.cancel, null)
            .setPositiveButton(R.string.shift_confirm) { _, _ ->
                if (shiftBusy || store.activeShift() == null) return@setPositiveButton
                val appContext = applicationContext
                shiftBusy = true
                io.execute {
                    var failed = false
                    try {
                        AgentSync.shiftLogout(appContext)
                    } catch (e: Exception) {
                        failed = true
                        android.util.Log.w("CendoryxStatus", "shift logout could not be queued", e)
                    }
                    runOnUiThread {
                        shiftBusy = false
                        // On failure the marker was kept, so End Shift can simply be retried.
                        toast(if (failed) R.string.shift_queue_failed else R.string.shift_queued)
                        render()
                    }
                }
            }
            .show()
    }

    // ---- wipe: two dialogs, then the DevicePolicyManager call -----------------------------

    private fun firstWipeDialog() {
        if (store.pendingWipeId() == null) {
            toast(R.string.wipe_not_pending)
            render()
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.wipe_dialog_title)
            .setMessage(R.string.wipe_dialog_message)
            .setNegativeButton(R.string.cancel, null)
            .setPositiveButton(R.string.wipe_continue) { _, _ -> secondWipeDialog() }
            .show()
    }

    private fun secondWipeDialog() {
        AlertDialog.Builder(this)
            .setTitle(R.string.wipe_dialog_second_title)
            .setMessage(R.string.wipe_dialog_second)
            .setNegativeButton(R.string.cancel, null)
            .setPositiveButton(R.string.wipe_confirm_final) { _, _ -> startWipe() }
            .show()
    }

    private fun startWipe() {
        val commandId = store.pendingWipeId()
        if (commandId == null) {
            toast(R.string.wipe_not_pending)
            return
        }
        val appContext = applicationContext
        io.execute {
            // NetworkOnMainThreadException here would swallow the ack after a real wipe.
            val result = AgentSync.confirmWipe(appContext, commandId)
            runOnUiThread {
                toast(wipeMessage(result))
                render()
            }
        }
    }

    private fun wipeMessage(result: AgentSync.WipeResult): Int = when (result) {
        AgentSync.WipeResult.STARTED -> R.string.wipe_started
        AgentSync.WipeResult.NO_PENDING -> R.string.wipe_not_pending
        AgentSync.WipeResult.EXPIRED -> R.string.wipe_expired
        AgentSync.WipeResult.NOT_DEVICE_OWNER -> R.string.wipe_not_owner
        AgentSync.WipeResult.FAILED -> R.string.wipe_failed
    }

    // ---- helpers -------------------------------------------------------------------------

    private fun requestNotificationPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT < 33) return
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) return
        requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQUEST_NOTIFICATIONS)
    }

    private fun text(viewId: Int, fmt: Int, arg: String) {
        findViewById<TextView>(viewId).text = getString(fmt, arg)
    }

    private fun toast(message: Int) {
        Toast.makeText(this, message, Toast.LENGTH_LONG).show()
    }

    private fun formatTime(epochMs: Long): String =
        DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm", Locale.getDefault())
            .withZone(ZoneId.systemDefault())
            .format(Instant.ofEpochMilli(epochMs))

    private companion object {
        const val REQUEST_NOTIFICATIONS = 1
    }
}