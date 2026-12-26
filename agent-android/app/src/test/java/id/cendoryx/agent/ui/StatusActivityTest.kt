package id.cendoryx.agent.ui

import android.app.ActivityManager
import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.view.View
import android.widget.Button
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.LastSafeKioskPlan
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.store.AgentStore
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.android.controller.ActivityController
import org.robolectric.annotation.Config
import java.util.concurrent.Executor

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class StatusActivityTest {
    private val app = RuntimeEnvironment.getApplication()
    private val admin = CendoryxAdminReceiver.component(app)
    private val dpm = app.getSystemService(DevicePolicyManager::class.java)
    private val am = app.getSystemService(ActivityManager::class.java)
    private val store = AgentStore(app)
    private val kioskComponent = ComponentName(app, KioskLauncherActivity::class.java)
    private val stockHome = ComponentName("com.test.stockhome", "com.test.stockhome.StockHome")

    init {
        val pm = shadowOf(app.packageManager)
        val stockApp = ApplicationInfo().apply {
            packageName = stockHome.packageName
            flags = ApplicationInfo.FLAG_SYSTEM
            enabled = true
        }
        pm.installPackage(PackageInfo().apply { packageName = stockHome.packageName; applicationInfo = stockApp })
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = stockHome.packageName
            name = stockHome.className
            applicationInfo = stockApp
            enabled = true
            exported = true
        })
        pm.addIntentFilterForActivity(
            stockHome,
            IntentFilter(Intent.ACTION_MAIN).apply {
                addCategory(Intent.CATEGORY_HOME)
                addCategory(Intent.CATEGORY_DEFAULT)
            },
        )
    }

    private fun buildStatusController(): ActivityController<StatusActivity> =
        Robolectric.buildActivity(StatusActivity::class.java).setup().also {
            it.get().backgroundExecutor = Executor { task -> task.run() }
        }

    private fun buildStatusActivity(): StatusActivity = buildStatusController().get()

    private fun saveMultiAppKioskPolicy(version: Long = 1L) {
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "kiosk-multi",
                version = version,
                publishedAt = "",
                rules = mapOf(
                    "kiosk" to mapOf(
                        "allowlist" to listOf(app.packageName, "com.android.settings"),
                        "layout" to mapOf("mode" to "multi", "header_title" to "Test kiosk"),
                    ),
                ),
            ),
        )
    }

    @Test
    fun returnButtonVisibleOnlyWhenActiveMultiAppKioskAndDeviceOwner() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(System.currentTimeMillis() + KioskExitGesture.PAUSE_MS)

        val controller = buildStatusController()
        val activity = controller.get()
        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)
        assertEquals(View.VISIBLE, btn.visibility)
        assertTrue(btn.isEnabled)

        // Still visible if pause already elapsed while user sits on StatusActivity.
        store.setKioskPausedUntil(0L)
        controller.pause().resume()
        assertEquals(View.VISIBLE, btn.visibility)
        assertTrue(btn.isEnabled)
    }

    @Test
    fun returnButtonHiddenWhenNoPolicyDeletedPolicyDisabledOrSingleApp() {
        shadowOf(dpm).setDeviceOwner(admin)
        val controller = buildStatusController()
        val activity = controller.get()
        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)

        // 1. No policy snapshot.
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)

        // 2. Policy exists with kiosk rule removed (deleted).
        store.savePolicy(PublishedAgentPolicy("no-kiosk", 2L, "", emptyMap()))
        controller.pause().resume()
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)

        // 3. Kiosk rule disabled (empty allowlist).
        store.savePolicy(PublishedAgentPolicy("kiosk-empty", 3L, "", mapOf("kiosk" to mapOf("allowlist" to emptyList<String>()))))
        controller.pause().resume()
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)

        // 4. Single-app agent-only ADR 0045 policy.
        store.savePolicy(PublishedAgentPolicy("kiosk-single-agent", 4L, "", mapOf("kiosk" to mapOf("allowlist" to listOf(app.packageName)))))
        controller.pause().resume()
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)

        // 5. Single-app other app policy.
        store.savePolicy(PublishedAgentPolicy("kiosk-single-other", 5L, "", mapOf("kiosk" to mapOf("allowlist" to listOf(stockHome.packageName)))))
        controller.pause().resume()
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)
    }

    @Test
    fun returnButtonHiddenWhenAgentIsNotDeviceOwner() {
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)

        val activity = buildStatusActivity()
        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)
    }

    @Test
    fun clickingReturnToKioskClearsPauseAppliesKioskAndLaunchesKioskLauncher() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(System.currentTimeMillis() + KioskExitGesture.PAUSE_MS)

        val activity = buildStatusActivity()
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        activity.findViewById<Button>(R.id.return_to_kiosk).performClick()
        shadowOf(activity.mainLooper).idle()

        assertEquals(0L, store.kioskPausedUntil())
        assertTrue(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            app.packageManager.getComponentEnabledSetting(kioskComponent),
        )
        val launched = shadowOf(app).nextStartedActivity ?: shadowOf(activity).nextStartedActivity
        assertEquals(kioskComponent, launched?.component)
        assertTrue(activity.isFinishing)
        assertEquals(15 * 60 * 1000L, KioskExitGesture.PAUSE_MS)
    }

    @Test
    fun clickingReturnRefusesWhenPolicyWasRemovedAfterRenderAndDoesNotReenableKiosk() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy(version = 1L)
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)

        val activity = buildStatusActivity()
        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)
        assertEquals(View.VISIBLE, btn.visibility)

        // Background sync deletes kiosk rule before the user taps the stale button.
        store.savePolicy(PublishedAgentPolicy("kiosk-removed", 2L, "", emptyMap()))
        btn.performClick()
        shadowOf(activity.mainLooper).idle()

        assertEquals(View.GONE, btn.visibility)
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertFalse(activity.isFinishing)
        val feedback = activity.findViewById<TextView>(R.id.kiosk_feedback)
        assertEquals(View.VISIBLE, feedback.visibility)
        assertEquals(activity.getString(R.string.kiosk_return_unavailable), feedback.text.toString())
    }

    @Test
    fun clickingReturnSurfacesFailureAndRestoresPauseWhenLockTaskFails() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        val pausedUntil = System.currentTimeMillis() + KioskExitGesture.PAUSE_MS
        store.setKioskPausedUntil(pausedUntil)
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val activity = buildStatusActivity()
        activity.findViewById<Button>(R.id.return_to_kiosk).performClick()
        shadowOf(activity.mainLooper).idle()

        assertFalse(activity.isFinishing)
        assertEquals(pausedUntil, store.kioskPausedUntil())
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            app.packageManager.getComponentEnabledSetting(kioskComponent),
        )
        val feedback = activity.findViewById<TextView>(R.id.kiosk_feedback)
        assertEquals(View.VISIBLE, feedback.visibility)
        assertTrue(feedback.text.toString().isNotBlank())
    }

    @Test
    fun applyKioskSelfPinReleasesLockTaskWhenKioskRuleRemovedWhileLocked() {
        shadowOf(dpm).setDeviceOwner(admin)
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "kiosk-single-agent",
                version = 1L,
                publishedAt = "",
                rules = mapOf("kiosk" to mapOf("allowlist" to listOf(app.packageName))),
            ),
        )
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val controller = buildStatusController()
        val activity = controller.get()
        assertTrue(shadowOf(activity).isLockTask)

        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        store.savePolicy(PublishedAgentPolicy("no-kiosk", 2L, "", emptyMap()))
        controller.pause().resume()

        assertFalse(shadowOf(activity).isLockTask)
    }

    @Test
    fun kioskFailureFeedbackSurvivesOnPauseAndOnResume() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(System.currentTimeMillis() + KioskExitGesture.PAUSE_MS)
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val controller = buildStatusController()
        val activity = controller.get()
        activity.findViewById<Button>(R.id.return_to_kiosk).performClick()
        shadowOf(activity.mainLooper).idle()

        val feedback = activity.findViewById<TextView>(R.id.kiosk_feedback)
        assertEquals(View.VISIBLE, feedback.visibility)
        val shownText = feedback.text.toString()
        assertTrue(shownText.isNotBlank())

        controller.pause().resume()
        assertEquals(View.VISIBLE, feedback.visibility)
        assertEquals(shownText, feedback.text.toString())
    }

    @Test
    @Config(sdk = [34], application = Application::class, qualifiers = "in")
    fun backgroundPolicyRevocationAndDoubleClickGuardUseLocalizedUnavailableMessage() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy(version = 1L)
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)

        val controller = buildStatusController()
        val activity = controller.get()
        val pending = ArrayList<Runnable>()
        activity.backgroundExecutor = Executor { task -> pending.add(task) }

        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)
        btn.performClick()
        assertFalse(btn.isEnabled)
        btn.performClick()
        assertEquals(1, pending.size)

        // Policy revoked after click, before background worker executes.
        store.savePolicy(PublishedAgentPolicy("kiosk-removed", 2L, "", emptyMap()))
        pending.removeAt(0).run()
        shadowOf(activity.mainLooper).idle()

        assertFalse(activity.isFinishing)
        assertEquals(View.GONE, btn.visibility)
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        val feedback = activity.findViewById<TextView>(R.id.kiosk_feedback)
        assertEquals(View.VISIBLE, feedback.visibility)
        assertEquals(activity.getString(R.string.kiosk_return_unavailable), feedback.text.toString())
        assertFalse(feedback.text.toString().contains("multi-app kiosk policy is not active"))
    }

    @Test
    fun returnButtonHiddenWhenMultiAppAllowlistMissingAgentPackage() {
        shadowOf(dpm).setDeviceOwner(admin)
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "kiosk-missing-agent",
                version = 1L,
                publishedAt = "",
                rules = mapOf("kiosk" to mapOf("allowlist" to listOf("com.android.settings", stockHome.packageName))),
            ),
        )
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)

        val activity = buildStatusActivity()
        val btn = activity.findViewById<Button>(R.id.return_to_kiosk)
        assertEquals(View.GONE, btn.visibility)
        assertFalse(btn.isEnabled)
    }

    @Test
    fun clickingReturnToKioskLaunchesKioskLauncherOnceWithoutDoubleLaunch() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(System.currentTimeMillis() + KioskExitGesture.PAUSE_MS)

        val activity = buildStatusActivity()
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        while (shadowOf(app).nextStartedActivity != null || shadowOf(activity).nextStartedActivity != null) {
            // Drain onCreate permission prompt before measuring click launches.
        }
        activity.findViewById<Button>(R.id.return_to_kiosk).performClick()
        shadowOf(activity.mainLooper).idle()

        val started = generateSequence {
            shadowOf(app).nextStartedActivity ?: shadowOf(activity).nextStartedActivity
        }.toList()
        assertEquals(listOf(kioskComponent), started.map { it.component })
        assertTrue(activity.isFinishing)
    }

    @Test
    fun applyKioskSelfPinDoesNotStopLockTaskInMultiAppKioskOrLastSafeLauncherFallbackWithoutPause() {
        shadowOf(dpm).setDeviceOwner(admin)
        saveMultiAppKioskPolicy()
        store.setKioskPausedUntil(0L)

        val controller = Robolectric.buildActivity(StatusActivity::class.java).create()
        val activity = controller.get()
        activity.backgroundExecutor = Executor { task -> task.run() }
        activity.startLockTask()
        assertTrue(shadowOf(activity).isLockTask)
        shadowOf(am).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)

        // Active multi-app LAUNCHER policy without pause must NOT call stopLockTask().
        controller.start().resume()
        assertTrue(shadowOf(activity).isLockTask)

        // Resolution failure with lastSafeKiosk LAUNCHER fallback without pause must NOT call stopLockTask().
        store.saveLastSafeKiosk(
            LastSafeKioskPlan(
                mode = KioskMode.LAUNCHER,
                tilePackages = listOf("com.android.settings"),
                companionPackages = emptyList(),
                lockTaskPackages = listOf(app.packageName, "com.android.settings"),
                isAgentSelfPin = false,
            ),
        )
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "kiosk-broken-category",
                version = 2L,
                publishedAt = "",
                rules = mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "notes")))),
            ),
        )
        controller.pause().resume()
        assertTrue(shadowOf(activity).isLockTask)

        // Removing the kiosk rule still releases lock task via stopLockTask().
        store.savePolicy(PublishedAgentPolicy("no-kiosk", 3L, "", emptyMap()))
        controller.pause().resume()
        assertFalse(shadowOf(activity).isLockTask)
    }

    @Test
    fun sentinelPolicyVersionRendersAsNoPolicyAndRedrawsOnSyncComplete() {
        val controller = buildStatusController()
        val activity = controller.get()

        // Sentinel version (2147483647) with apply result triggers live redraw via SharedPreferences listener.
        store.savePolicy(PublishedAgentPolicy("00000000-0000-0000-0000-000000000000", 2147483647L, "", emptyMap()))
        store.saveRun("REENROLL_REQUIRED", "credential rejected", System.currentTimeMillis())
        shadowOf(android.os.Looper.getMainLooper()).idle()

        val policyView = activity.findViewById<TextView>(R.id.policy_apply)
        assertEquals(
            activity.getString(R.string.status_policy_apply, activity.getString(R.string.status_policy_none)),
            policyView.text.toString(),
        )
        val lastSync = activity.findViewById<TextView>(R.id.last_sync).text.toString()
        assertTrue("expected REENROLL_REQUIRED in last_sync, got: $lastSync", lastSync.contains("REENROLL_REQUIRED"))
    }

    @Test
    fun shiftDispositionsConfirmAcceptedClearRejectedAndKeepUnmatched() {
        store.saveDeviceMode("shared_login")
        store.saveActiveShift("P999", "evt-reject")
        val controller = buildStatusController()
        val activity = controller.get()

        // Queued initially.
        assertEquals(
            activity.getString(R.string.shift_active),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )

        // Unmatched disposition leaves active shift untouched.
        id.cendoryx.agent.sync.AgentSync.applyShiftDispositions(
            store,
            listOf(id.cendoryx.agent.core.EventDisposition("other-evt", "REJECTED", "unknown_operator")),
        )
        assertEquals("P999" to "evt-reject", store.activeShift())

        // Rejected active shift clears local marker, re-enables Check In, and shows reason live.
        id.cendoryx.agent.sync.AgentSync.applyShiftDispositions(
            store,
            listOf(id.cendoryx.agent.core.EventDisposition("evt-reject", "REJECTED", "unknown_operator")),
        )
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(null, store.activeShift())
        assertTrue(activity.findViewById<Button>(R.id.check_in).isEnabled)
        assertEquals(
            activity.getString(R.string.shift_rejected_unknown_operator),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )

        // Re-check-in P001 clears rejection and DUPLICATE/ACCEPTED confirms without "(queued)".
        store.saveActiveShift("P001", "evt-ok")
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            activity.getString(R.string.shift_active),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )
        id.cendoryx.agent.sync.AgentSync.applyShiftDispositions(
            store,
            listOf(id.cendoryx.agent.core.EventDisposition("evt-ok", "ACCEPTED", null)),
        )
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals("P001" to "evt-ok", store.activeShift())
        assertEquals(
            activity.getString(R.string.shift_active_confirmed),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )
    }

    @Test
    fun shiftTitleShowsUnavailableWhenNotSharedLoginAndNoActiveShift() {
        store.saveDeviceMode("dedicated")
        store.clearActiveShift()
        val controller = buildStatusController()
        val activity = controller.get()

        assertEquals(
            activity.getString(R.string.shift_unavailable_title),
            activity.findViewById<TextView>(R.id.shift_title).text.toString(),
        )
        assertEquals(View.VISIBLE, activity.findViewById<View>(R.id.shift_title).visibility)

        // Switching to shared_login updates title live to shift_start_title.
        store.saveDeviceMode("shared_login")
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            activity.getString(R.string.shift_start_title),
            activity.findViewById<TextView>(R.id.shift_title).text.toString(),
        )

        // On non-shared_login group, stale rejection is cleared/hidden rather than shown.
        store.saveDeviceMode("dedicated")
        store.saveShiftRejected("unknown_operator")
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            activity.getString(R.string.shift_none),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )

        // Switching mode clears any stored shift rejection reason (even when entering shared_login).
        store.saveDeviceMode("shared_login")
        assertEquals(null, store.shiftRejectReason())
        store.saveShiftRejected("unknown_operator")
        assertEquals(
            activity.getString(R.string.shift_rejected_unknown_operator),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )
        store.saveDeviceMode("shared_anonymous")
        assertEquals(null, store.shiftRejectReason())
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            activity.getString(R.string.shift_none),
            activity.findViewById<TextView>(R.id.shift_status).text.toString(),
        )
    }

    @Test
    fun releasedDeviceSurvivesCredentialWipeOnReal401FlowWhilePartialAndReenrollStayNormal() {
        val emptySentinel = 2147483647L
        val cred = id.cendoryx.agent.core.AgentCredential(
            deviceId = "dev-1",
            tenantId = "t-1",
            groupId = "g-1",
            secret = "tok-1",
            expiresAtEpochMs = null,
        )
        val enrolled = id.cendoryx.agent.core.AgentState(id.cendoryx.agent.core.AgentPhase.ENROLLED, cred, null)

        val prefs = app.getSharedPreferences("cendoryx_agent", android.content.Context.MODE_PRIVATE)

        // 1. Real release flow: enrolled -> apply empty sentinel (level=applied) -> 401 wipes KEY_POLICY_APPLY -> open screen.
        prefs.edit().putString("phase", id.cendoryx.agent.core.AgentPhase.ENROLLED.name).commit()
        store.savePolicy(PublishedAgentPolicy("00000000-0000-0000-0000-000000000000", emptySentinel, "", emptyMap()))
        store.savePolicyApply(
            id.cendoryx.agent.core.PolicyApplyResult(
                emptySentinel,
                listOf(id.cendoryx.agent.core.RuleOutcome("kiosk", id.cendoryx.agent.core.RuleApplyState.APPLIED, null)),
            ),
        )
        store.saveState(id.cendoryx.agent.core.AgentStateMachine.onUnauthorized(enrolled, "heartbeat refused (HTTP 401)"))
        assertEquals(null, store.policyApplyResult())

        val releasedController = buildStatusController()
        val releasedActivity = releasedController.get()
        assertEquals(View.VISIBLE, releasedActivity.findViewById<View>(R.id.enroll_progress).visibility)
        assertEquals(
            releasedActivity.getString(R.string.released_title),
            releasedActivity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )
        val releasedBody = releasedActivity.findViewById<TextView>(R.id.enroll_body).text.toString()
        assertEquals(releasedActivity.getString(R.string.released_body), releasedBody)
        assertFalse("released copy must not tell user to keep Wi-Fi on", releasedBody.contains("Wi-Fi", ignoreCase = true))
        assertEquals(View.GONE, releasedActivity.findViewById<View>(R.id.enroll_step_owner).visibility)
        assertTrue(
            releasedActivity.findViewById<TextView>(R.id.phase).text.toString()
                .contains(releasedActivity.getString(R.string.phase_released)),
        )

        // Subsequent 401 while already REENROLL_REQUIRED (KEY_POLICY_APPLY already wiped) keeps released marker.
        store.saveState(id.cendoryx.agent.core.AgentState(id.cendoryx.agent.core.AgentPhase.REENROLL_REQUIRED, null, "HTTP 401"))
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            releasedActivity.getString(R.string.released_title),
            releasedActivity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )

        // 2. Re-enroll clears released flag.
        prefs.edit().putString("phase", id.cendoryx.agent.core.AgentPhase.ENROLLED.name).commit()
        store.saveState(id.cendoryx.agent.core.AgentState(id.cendoryx.agent.core.AgentPhase.UNENROLLED, null, null))
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            releasedActivity.getString(R.string.enroll_title),
            releasedActivity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )
        assertEquals(View.VISIBLE, releasedActivity.findViewById<View>(R.id.enroll_step_owner).visibility)

        // 3. Partial empty policy (level=partial) + 401 must NOT show released screen.
        prefs.edit().putString("phase", id.cendoryx.agent.core.AgentPhase.ENROLLED.name).commit()
        store.savePolicy(PublishedAgentPolicy("00000000-0000-0000-0000-000000000000", emptySentinel, "", emptyMap()))
        store.savePolicyApply(
            id.cendoryx.agent.core.PolicyApplyResult(
                emptySentinel,
                listOf(id.cendoryx.agent.core.RuleOutcome("kiosk", id.cendoryx.agent.core.RuleApplyState.FAILED, "err")),
            ),
        )
        store.saveState(id.cendoryx.agent.core.AgentStateMachine.onUnauthorized(enrolled, "heartbeat refused (HTTP 401)"))
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            releasedActivity.getString(R.string.enroll_title),
            releasedActivity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )
        assertEquals(
            releasedActivity.getString(R.string.enroll_body),
            releasedActivity.findViewById<TextView>(R.id.enroll_body).text.toString(),
        )
        assertEquals(View.VISIBLE, releasedActivity.findViewById<View>(R.id.enroll_step_owner).visibility)
        assertTrue(
            releasedActivity.findViewById<TextView>(R.id.phase).text.toString()
                .contains(releasedActivity.getString(R.string.phase_reenroll)),
        )

        // 4. Normal non-empty policy (v5) + 401 must NOT show released screen.
        prefs.edit().putString("phase", id.cendoryx.agent.core.AgentPhase.ENROLLED.name).commit()
        store.savePolicy(PublishedAgentPolicy("p-5", 5L, "", emptyMap()))
        store.savePolicyApply(
            id.cendoryx.agent.core.PolicyApplyResult(
                5L,
                listOf(id.cendoryx.agent.core.RuleOutcome("kiosk", id.cendoryx.agent.core.RuleApplyState.APPLIED, null)),
            ),
        )
        store.saveState(id.cendoryx.agent.core.AgentStateMachine.onUnauthorized(enrolled, "heartbeat refused (HTTP 401)"))
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(
            releasedActivity.getString(R.string.enroll_title),
            releasedActivity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )
        assertTrue(
            releasedActivity.findViewById<TextView>(R.id.phase).text.toString()
                .contains(releasedActivity.getString(R.string.phase_reenroll)),
        )
    }

    @Test
    fun openStatusScreenUpdatesImmediatelyWhenReleasedWhilePausedOrHeartbeatChanges() {
        val emptySentinel = 2147483647L
        val cred = id.cendoryx.agent.core.AgentCredential(
            deviceId = "dev-live",
            tenantId = "t-1",
            groupId = "g-1",
            secret = "tok-live",
            expiresAtEpochMs = null,
        )
        val enrolled = id.cendoryx.agent.core.AgentState(id.cendoryx.agent.core.AgentPhase.ENROLLED, cred, null)
        // Set phase directly in prefs because Robolectric has no AndroidKeyStore for writeCredential.
        val prefs = app.getSharedPreferences("cendoryx_agent", android.content.Context.MODE_PRIVATE)
        prefs.edit().putString(AgentStore.KEY_PHASE, id.cendoryx.agent.core.AgentPhase.ENROLLED.name).commit()

        val controller = buildStatusController()
        val activity = controller.get()
        assertFalse(
            activity.findViewById<TextView>(R.id.phase).text.toString()
                .contains(activity.getString(R.string.phase_released)),
        )

        // Activity remains visible behind a dialog/overlay (started, paused).
        controller.pause()
        store.savePolicy(PublishedAgentPolicy("00000000-0000-0000-0000-000000000000", emptySentinel, "", emptyMap()))
        store.savePolicyApply(
            id.cendoryx.agent.core.PolicyApplyResult(
                emptySentinel,
                listOf(id.cendoryx.agent.core.RuleOutcome("kiosk", id.cendoryx.agent.core.RuleApplyState.APPLIED, null)),
            ),
        )
        store.saveState(id.cendoryx.agent.core.AgentStateMachine.onUnauthorized(enrolled, "command claim refused (HTTP 401)"))
        shadowOf(android.os.Looper.getMainLooper()).idle()

        assertTrue(
            "open screen must immediately show released while visible/paused",
            activity.findViewById<TextView>(R.id.phase).text.toString()
                .contains(activity.getString(R.string.phase_released)),
        )
        assertEquals(
            activity.getString(R.string.released_title),
            activity.findViewById<TextView>(R.id.enroll_title).text.toString(),
        )
        assertEquals(
            activity.getString(R.string.released_body),
            activity.findViewById<TextView>(R.id.enroll_body).text.toString(),
        )

        // HeartbeatService state broadcast also refreshes the open screen immediately.
        assertEquals(
            "id.cendoryx.agent.HEARTBEAT_STATE_CHANGED",
            id.cendoryx.agent.service.HeartbeatService.ACTION_STATE_CHANGED,
        )
        app.sendBroadcast(android.content.Intent(id.cendoryx.agent.service.HeartbeatService.ACTION_STATE_CHANGED).setPackage(app.packageName))
        shadowOf(android.os.Looper.getMainLooper()).idle()
        controller.stop()
    }
}
