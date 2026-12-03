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
}
