package id.cendoryx.agent.ui

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.app.ActivityManager
import android.app.AlertDialog
import android.app.admin.DevicePolicyManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.view.KeyEvent
import android.view.View
import android.view.inputmethod.EditorInfo
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import android.widget.Toast
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.AppsRule
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskResolver
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.OemCompatibility
import id.cendoryx.agent.core.PolicyRuleNames
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.RuleOutcome
import id.cendoryx.agent.core.ScanInput
import id.cendoryx.agent.core.ShiftEvents
import id.cendoryx.agent.service.HeartbeatService
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AgentSync
import id.cendoryx.agent.sync.AndroidPolicyApplier
import id.cendoryx.agent.sync.KioskCategoryMatcher
import id.cendoryx.agent.sync.RemoteSessionService
import id.cendoryx.agent.work.AgentScheduler
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.concurrent.Executor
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
    private val policyApplier by lazy {
        AndroidPolicyApplier(applicationContext, CendoryxAdminReceiver.component(this), store)
    }
    private val feedback by lazy { OperatorFeedback(this) }

    /** wipeData and the acknowledgement both block; neither may run on the main thread. */
    private val io = Executors.newSingleThreadExecutor()
    internal var backgroundExecutor: Executor = io

    /**
     * True while a Check In / End Shift write is on the io executor. The shift marker is
     * persisted on that thread, so render()'s button state lags the tap: without this
     * guard a double-tap queues two logins (or two logouts) before the marker lands.
     */
    private var shiftBusy = false
    private var kioskReturnBusy = false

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
        findViewById<Button>(R.id.remote_stop).setOnClickListener {
            RemoteSessionService.requestStop(this)
            renderRemoteBanner()
        }
        // Scan first (design §8): one tap or one scan checks in — no confirmation dialog in
        // the way of a gloved operator. A keyboard-wedge scanner types the ID and sends
        // Enter, which submits like the button does.
        findViewById<Button>(R.id.check_in).setOnClickListener { submitCheckIn() }
        // Single-app kiosk on this screen: five taps on the title open the admin exit PIN.
        KioskExitGesture(this, store) { applyKioskSelfPin() }.attach(findViewById(R.id.shift_title))
        findViewById<EditText>(R.id.shift_employee).setOnEditorActionListener { _, actionId, event ->
            val enter = event?.keyCode == KeyEvent.KEYCODE_ENTER && event.action == KeyEvent.ACTION_DOWN
            if (actionId == EditorInfo.IME_ACTION_DONE || enter) { submitCheckIn(); true } else false
        }
        findViewById<Button>(R.id.end_shift).setOnClickListener { endShiftDialog() }
        findViewById<Button>(R.id.return_to_kiosk).setOnClickListener { returnToKiosk() }
        findViewById<TextView>(R.id.kiosk_feedback).setOnClickListener { it.visibility = View.GONE }
        findViewById<Button>(R.id.open_accessibility_settings).setOnClickListener {
            try {
                startActivity(Intent(android.provider.Settings.ACTION_ACCESSIBILITY_SETTINGS))
            } catch (_: android.content.ActivityNotFoundException) {
                toast(R.string.accessibility_settings_unavailable)
            }
        }
        renderAccessibilityOnboarding()
        findViewById<Button>(R.id.open_battery_settings).setOnClickListener { openBatteryExemption() }
        findViewById<Button>(R.id.open_xiaomi_autostart).setOnClickListener { openXiaomiAutostart() }
        renderBatteryOnboarding()
        requestNotificationPermissionIfNeeded()
    }

    override fun onStart() {
        super.onStart()
        // Register before render() so a release/sync finishing during start/resume (or while
        // the activity stays visible behind a dialog/overlay) updates the screen immediately.
        store.registerChangeListener(prefsListener)
        registerHeartbeatReceiver()
        render()
    }

    override fun onResume() {
        super.onResume()
        render()
        renderRemoteBanner()
        renderAccessibilityOnboarding()
        renderBatteryOnboarding()
        applyKioskSelfPin()
        registerScanReceiver()
        registerRemoteReceiver()
    }

    override fun onPause() {
        try { unregisterReceiver(scanReceiver) } catch (_: IllegalArgumentException) { /* not registered */ }
        try { unregisterReceiver(remoteReceiver) } catch (_: IllegalArgumentException) { /* not registered */ }
        super.onPause()
    }

    override fun onStop() {
        store.unregisterChangeListener(prefsListener)
        try { unregisterReceiver(heartbeatReceiver) } catch (_: IllegalArgumentException) { /* not registered */ }
        super.onStop()
    }

    private val prefsListener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
        if (key == null || AgentStore.isStatusKey(key)) {
            runOnUiThread {
                if (!isDestroyed && !isFinishing) render()
            }
        }
    }

    private val heartbeatReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (!isDestroyed && !isFinishing) render()
        }
    }

    @SuppressLint("UnspecifiedRegisterReceiverFlag")
    private fun registerHeartbeatReceiver() {
        val filter = IntentFilter(HeartbeatService.ACTION_STATE_CHANGED)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(heartbeatReceiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(heartbeatReceiver, filter)
        }
    }

    private val remoteReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            renderRemoteBanner()
        }
    }

    @SuppressLint("UnspecifiedRegisterReceiverFlag")
    private fun registerRemoteReceiver() {
        val filter = IntentFilter(RemoteSessionService.ACTION_STATE_CHANGED)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(remoteReceiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(remoteReceiver, filter)
        }
    }

    private fun renderRemoteBanner() {
        findViewById<View>(R.id.remote_active_banner).visibility =
            if (RemoteSessionService.isRunning) View.VISIBLE else View.GONE
    }

    private fun renderAccessibilityOnboarding() {
        val show = !id.cendoryx.agent.sync.RemoteControlAccessibilityService.isEnabled(this)
        val v = if (show) View.VISIBLE else View.GONE
        findViewById<View>(R.id.accessibility_onboarding_hint).visibility = v
        findViewById<View>(R.id.open_accessibility_settings).visibility = v
    }

    private fun renderBatteryOnboarding() {
        val pm = getSystemService(PowerManager::class.java)
        val ignoring = pm?.isIgnoringBatteryOptimizations(packageName) == true
        val showHint = OemCompatibility.shouldShowBatteryOnboarding(Build.MANUFACTURER, ignoring)
        findViewById<View>(R.id.battery_onboarding_hint).visibility = if (showHint) View.VISIBLE else View.GONE
        findViewById<View>(R.id.open_battery_settings).visibility = if (!ignoring) View.VISIBLE else View.GONE
        findViewById<View>(R.id.open_xiaomi_autostart).visibility =
            if (OemCompatibility.isXiaomi(Build.MANUFACTURER)) View.VISIBLE else View.GONE
    }

    @SuppressLint("BatteryLife")
    private fun openBatteryExemption() {
        val direct = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
        val fallback = Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)
        runCatching { startActivity(direct) }.onFailure {
            runCatching { startActivity(fallback) }.onFailure { toast(R.string.accessibility_settings_unavailable) }
        }
    }

    private fun openXiaomiAutostart() {
        val candidates = listOf(
            Intent(OemCompatibility.MIUI_AUTOSTART_ACTION),
            Intent().setComponent(android.content.ComponentName(OemCompatibility.MIUI_SECURITY_PKG, OemCompatibility.MIUI_AUTOSTART_ACTIVITY)),
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")),
        )
        for (i in candidates) {
            if (runCatching { startActivity(i) }.isSuccess) return
        }
        toast(R.string.accessibility_settings_unavailable)
    }

    /**
     * Scanner broadcasts ([ScanInput.ACTION]) while this screen is in front: DataWedge or a
     * Honeywell intent wedge delivers the ID card barcode. The receiver must be exported for
     * the scanner service to reach it, and Android does not tell a receiver which app sent a
     * broadcast, so the sender cannot be authenticated from inside the agent. The scan is
     * therefore untrusted input: it fills the ID and asks the person at the device to confirm
     * before a shift starts (the scanner has already proven presence; a stranger's broadcast
     * has not).
     */
    private val scanReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (intent.action != ScanInput.ACTION) return
            val employeeId = ScanInput.employeeIdFrom { intent.getStringExtra(it) } ?: return
            if (store.deviceMode() != "shared_login" || store.activeShift() != null) return
            findViewById<EditText>(R.id.shift_employee).setText(employeeId)
            AlertDialog.Builder(this@StatusActivity)
                .setMessage(ScanInput.confirmationText(employeeId))
                .setPositiveButton(android.R.string.ok) { _, _ -> submitCheckIn() }
                .setNegativeButton(android.R.string.cancel) { _, _ ->
                    findViewById<EditText>(R.id.shift_employee).setText("")
                }
                .show()
        }
    }

    // Below API 33 the flag does not exist and runtime receivers are exported, which is what
    // the scanner service needs; API 33+ passes RECEIVER_EXPORTED explicitly.
    @SuppressLint("UnspecifiedRegisterReceiverFlag")
    private fun registerScanReceiver() {
        val filter = IntentFilter(ScanInput.ACTION).apply { addCategory(Intent.CATEGORY_DEFAULT) }
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(scanReceiver, filter, Context.RECEIVER_EXPORTED)
        } else {
            registerReceiver(scanReceiver, filter)
        }
    }

    /**
     * Agent self-pin UX (ADR 0045 / ADR 0049): when the kiosk allowlist names ONLY this agent,
     * the status screen pins itself. Single-app kiosks targeting another app use
     * KioskLauncherActivity as the HOME lock-task holder and auto-launch the target app.
     */
    private fun applyKioskSelfPin() {
        val dpm = getSystemService(DevicePolicyManager::class.java) ?: return
        if (!dpm.isDeviceOwnerApp(packageName)) return
        val snapshot = store.policySnapshot()
        val rules = if (snapshot == null) {
            emptyMap()
        } else {
            try {
                val obj = Json.parseObject(snapshot)
                @Suppress("UNCHECKED_CAST")
                (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
            } catch (e: JsonException) {
                return
            }
        }
        val parsed = PolicyRules.parse(rules)
        val kiosk = parsed.rules.filterIsInstance<KioskRule>().firstOrNull()
        val blocked = parsed.rules.filterIsInstance<AppsRule>().firstOrNull()?.blocked?.toSet() ?: emptySet()
        val resolved = kiosk?.let {
            val installed = KioskCategoryMatcher.collect(this)
            KioskResolver.resolve(
                rule = it,
                blockedPackages = blocked,
                manufacturer = Build.MANUFACTURER ?: "",
                model = Build.MODEL ?: "",
                installedApps = installed,
                agentPackage = packageName,
                installedPackages = installed.mapTo(HashSet()) { app -> app.packageName },
            )
        }
        // A correct admin exit PIN pauses the hold (ADR 0055); resolution failure preserves last safe self-pin.
        val fallbackSafe = if (resolved?.decision?.mode == KioskMode.FAILED || (kiosk == null && rules.containsKey("kiosk"))) {
            store.lastSafeKiosk()
        } else null
        val isMultiAppLauncher = when {
            fallbackSafe != null -> fallbackSafe.mode == KioskMode.LAUNCHER
            resolved != null -> resolved.decision.mode == KioskMode.LAUNCHER
            else -> false
        }
        val shouldSelfPin = when {
            fallbackSafe != null -> fallbackSafe.mode == KioskMode.SELF_PIN && fallbackSafe.isAgentSelfPin
            resolved != null -> resolved.decision.mode == KioskMode.SELF_PIN && resolved.isAgentSelfPin
            else -> false
        }
        val paused = KioskExitGesture.paused(store)
        val pinSelf = shouldSelfPin && !paused
        val keepLauncherLock = isMultiAppLauncher && !paused
        val manager = getSystemService(ActivityManager::class.java)
        val locked = manager?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        try {
            if (pinSelf && !locked) {
                startLockTask() // the app is allowlisted by the applied policy, so this holds
            } else if (!pinSelf && !keepLauncherLock && locked) {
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

        val seen = store.policyVersionSeen()
        val apply = store.policyApplyResult()
        val released = state.phase == AgentPhase.REENROLL_REQUIRED && store.isDeviceReleased()

        val phaseLabel = when {
            released -> R.string.phase_released
            state.phase == AgentPhase.ENROLLED -> R.string.phase_enrolled
            state.phase == AgentPhase.REENROLL_REQUIRED -> R.string.phase_reenroll
            else -> R.string.phase_unenrolled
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
        val policyText = when {
            seen == null -> getString(R.string.absent)
            seen == AgentStore.NO_POLICY_VERSION -> getString(R.string.status_policy_none)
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
        val sharedLogin = store.deviceMode() == "shared_login"
        val shiftRejection = if (!activeShift && sharedLogin) store.shiftRejectReason() else null
        val shiftStatusText = when {
            activeShift && store.shiftSyncState() == AgentStore.SHIFT_STATE_ACCEPTED ->
                getString(R.string.shift_active_confirmed)
            activeShift -> getString(R.string.shift_active)
            shiftRejection == "unknown_operator" -> getString(R.string.shift_rejected_unknown_operator)
            shiftRejection != null -> getString(R.string.shift_rejected_other, shiftRejection)
            else -> getString(R.string.shift_none)
        }
        text(R.id.shift_status, R.string.shift_status, shiftStatusText)
        // Named Check In only exists on shared_login groups (ADR 0009): the server would
        // reject the login anywhere else with an alert, and until a heartbeat has named the
        // mode the screen stays closed (fail closed on an unknown mode). End Shift remains
        // so a locally queued shift can still be ended.
        findViewById<EditText>(R.id.shift_employee).visibility = if (sharedLogin) View.VISIBLE else View.GONE
        findViewById<Button>(R.id.check_in).visibility = if (sharedLogin) View.VISIBLE else View.GONE
        findViewById<EditText>(R.id.shift_employee).isEnabled = !activeShift
        findViewById<Button>(R.id.check_in).isEnabled = !activeShift
        findViewById<Button>(R.id.end_shift).isEnabled = activeShift
        findViewById<TextView>(R.id.shift_title).setText(
            when {
                activeShift -> R.string.shift_active_title
                sharedLogin -> R.string.shift_start_title
                else -> R.string.shift_unavailable_title
            },
        )
        findViewById<View>(R.id.shift_scan_hint).visibility = if (sharedLogin && !activeShift) View.VISIBLE else View.GONE
        // Keep the ID field focused so a keyboard-wedge scanner types straight into it.
        if (sharedLogin && !activeShift) findViewById<EditText>(R.id.shift_employee).requestFocus()

        val canReturnToKiosk = policyApplier.hasActiveMultiAppKiosk()
        findViewById<Button>(R.id.return_to_kiosk).apply {
            visibility = if (canReturnToKiosk) View.VISIBLE else View.GONE
            isEnabled = canReturnToKiosk && !kioskReturnBusy
        }

        renderEnrollProgress(
            enrolled = state.phase == AgentPhase.ENROLLED,
            hasCredential = state.credential != null,
            policyApplied = apply != null && apply.version == seen,
            released = released,
        )

    }

    /**
     * Screen 15 (design-system §12): enrollment progress, visible until the device is
     * enrolled with a credential and its policy is applied. When the last applied policy is
     * the empty sentinel and the server rejected the credential, the device has been released
     * rather than awaiting setup. Each step reflects stored agent state, never a guess.
     */
    private fun renderEnrollProgress(enrolled: Boolean, hasCredential: Boolean, policyApplied: Boolean, released: Boolean) {
        val container = findViewById<View>(R.id.enroll_progress)
        val title = findViewById<TextView>(R.id.enroll_title)
        val body = findViewById<TextView>(R.id.enroll_body)
        val stepIds = listOf(
            R.id.enroll_step_owner,
            R.id.enroll_step_server,
            R.id.enroll_step_identity,
            R.id.enroll_step_policy,
        )
        if (released) {
            container.visibility = View.VISIBLE
            title.setText(R.string.released_title)
            body.setText(R.string.released_body)
            for (viewId in stepIds) findViewById<View>(viewId).visibility = View.GONE
            return
        }
        val steps = listOf(
            R.id.enroll_step_owner to (R.string.enroll_step_owner to CendoryxAdminReceiver.isDeviceOwner(this)),
            R.id.enroll_step_server to (R.string.enroll_step_server to (store.serverUrl() != null)),
            R.id.enroll_step_identity to (R.string.enroll_step_identity to (enrolled && hasCredential)),
            R.id.enroll_step_policy to (R.string.enroll_step_policy to policyApplied),
        )
        val allDone = steps.all { it.second.second }
        container.visibility = if (allDone) View.GONE else View.VISIBLE
        if (allDone) return
        title.setText(R.string.enroll_title)
        body.setText(R.string.enroll_body)
        for ((viewId, step) in steps) {
            val (label, done) = step
            findViewById<TextView>(viewId).apply {
                visibility = View.VISIBLE
                text = getString(if (done) R.string.enroll_step_done else R.string.enroll_step_todo, getString(label))
                setTextColor(getColor(if (done) R.color.op_ok else R.color.op_ink2))
            }
        }
    }

    // ---- shift custody: the server resolves operators and custody state ----------------

    private fun submitCheckIn() {
        if (store.deviceMode() != "shared_login") return
        val employeeInput = findViewById<EditText>(R.id.shift_employee)
        val employeeId = employeeInput.text.toString().trim()
        try {
            ShiftEvents.loginPayload(employeeId)
        } catch (e: IllegalArgumentException) {
            employeeInput.error = getString(R.string.shift_invalid_employee)
            showFeedback(ok = false, getString(R.string.shift_invalid_employee))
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
                    showFeedback(ok = false, getString(R.string.shift_queue_failed))
                } else {
                    employeeInput.setText("")
                    // Honest wording: the check in is queued locally; only the server's
                    // current_shift confirms custody (runbooks/shift-custody.md).
                    showFeedback(ok = true, getString(R.string.shift_feedback_ok))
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
                        showFeedback(
                            ok = !failed,
                            getString(if (failed) R.string.shift_queue_failed else R.string.shift_feedback_ended),
                        )
                        render()
                    }
                }
            }
            .show()
    }

    private fun returnToKiosk() {
        if (kioskReturnBusy) return
        findViewById<TextView>(R.id.kiosk_feedback).visibility = View.GONE
        if (!policyApplier.hasActiveMultiAppKiosk()) {
            render()
            showKioskError(getString(R.string.kiosk_return_unavailable))
            return
        }
        kioskReturnBusy = true
        render()
        backgroundExecutor.execute {
            val outcome = try {
                policyApplier.returnToKioskFromStatus()
            } catch (e: Exception) {
                RuleOutcome(PolicyRuleNames.KIOSK, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
            }
            runOnUiThread {
                kioskReturnBusy = false
                if (isFinishing || isDestroyed) return@runOnUiThread
                if (outcome.state == RuleApplyState.APPLIED) {
                    findViewById<TextView>(R.id.kiosk_feedback).visibility = View.GONE
                    finish()
                } else {
                    render()
                    val eligibilityFailure = outcome.reason == AndroidPolicyApplier.REASON_DPM_UNAVAILABLE ||
                        outcome.reason == AndroidPolicyApplier.REASON_DEVICE_OWNER_REQUIRED ||
                        outcome.reason == AndroidPolicyApplier.REASON_KIOSK_NOT_ACTIVE ||
                        !policyApplier.hasActiveMultiAppKiosk()
                    val message = if (eligibilityFailure) {
                        getString(R.string.kiosk_return_unavailable)
                    } else {
                        getString(R.string.kiosk_return_failed, outcome.reason ?: outcome.state.wire)
                    }
                    showKioskError(message)
                }
            }
        }
    }

    private fun showKioskError(message: String) {
        findViewById<TextView>(R.id.kiosk_feedback).apply {
            text = message
            visibility = View.VISIBLE
        }
        feedback.failure()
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

    /** Three-channel feedback: colour banner here, vibration + tone in [OperatorFeedback]. */
    private fun showFeedback(ok: Boolean, message: String) {
        findViewById<TextView>(R.id.shift_feedback).apply {
            text = message
            setBackgroundColor(getColor(if (ok) R.color.op_ok else R.color.op_danger))
            visibility = View.VISIBLE
            removeCallbacks(hideFeedback)
            postDelayed(hideFeedback, FEEDBACK_MS)
        }
        if (ok) feedback.success() else feedback.failure()
    }

    private val hideFeedback = Runnable { findViewById<TextView>(R.id.shift_feedback).visibility = View.GONE }

    private fun toast(message: Int) {
        Toast.makeText(this, message, Toast.LENGTH_LONG).show()
    }

    private fun formatTime(epochMs: Long): String =
        DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm", Locale.getDefault())
            .withZone(ZoneId.systemDefault())
            .format(Instant.ofEpochMilli(epochMs))

    private companion object {
        const val REQUEST_NOTIFICATIONS = 1
        const val FEEDBACK_MS = 3_000L
    }
}
