package id.cendoryx.agent.ui

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.store.AgentStore
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowAlertDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class KioskLauncherActivityTest {
    @Test fun fiveTapsAcrossLogoAndTitleOpenOnePinPrompt() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        dpm.setLockTaskPackages(admin, arrayOf(activity.packageName, "com.android.settings"))
        AgentStore(activity).savePolicy(kioskPolicy(activity.packageName))
        activity.packageManager.setComponentEnabledSetting(
            android.content.ComponentName(activity, KioskLauncherActivity::class.java),
            android.content.pm.PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            android.content.pm.PackageManager.DONT_KILL_APP,
        )
        controller.setup()
        val root = activity.findViewById<ViewGroup>(android.R.id.content)
        root.measure(View.MeasureSpec.makeMeasureSpec(1080, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(1920, View.MeasureSpec.EXACTLY))
        root.layout(0, 0, 1080, 1920)
        val logo = descendants(root).filterIsInstance<ImageView>().first()
        val title = descendants(root).filterIsInstance<TextView>().first { it.text == "Test kiosk" }
        val origin = IntArray(2).also(root::getLocationOnScreen)
        for (target in listOf(logo, title, logo, title, logo)) {
            val p = IntArray(2).also(target::getLocationOnScreen)
            for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
                val event = MotionEvent.obtain(0, 0, action, (p[0] - origin[0] + target.width / 2).toFloat(), (p[1] - origin[1] + target.height / 2).toFloat(), 0)
                root.dispatchTouchEvent(event)
                event.recycle()
            }
            shadowOf(activity.mainLooper).idle()
        }
        assertEquals(activity.getString(R.string.kiosk_exit_title), ShadowAlertDialog.getLatestAlertDialog()?.let { shadowOf(it).title })
    }

    @Test fun adminExitReleasesEveryLockTaskAppAndHomeNotOnlyTheLauncherTask() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        val launcher = android.content.ComponentName(activity, KioskLauncherActivity::class.java)
        shadowOf(dpm).setDeviceOwner(admin)
        dpm.setLockTaskPackages(admin, arrayOf(activity.packageName, "com.android.settings"))
        activity.packageManager.setComponentEnabledSetting(launcher,
            android.content.pm.PackageManager.COMPONENT_ENABLED_STATE_ENABLED, android.content.pm.PackageManager.DONT_KILL_APP)
        val store = AgentStore(activity)
        store.savePolicy(kioskPolicy(activity.packageName))
        // State right after a correct PIN (KioskExitGesture.onResult) while Settings still holds a lock-task task.
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000)
        controller.setup()
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(android.content.pm.PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            activity.packageManager.getComponentEnabledSetting(launcher))
        assertTrue(activity.isFinishing)
    }

    private fun descendants(view: View): Sequence<View> = sequence {
        yield(view)
        if (view is ViewGroup) for (i in 0 until view.childCount) yieldAll(descendants(view.getChildAt(i)))
    }
}

internal fun kioskPolicy(pkg: String) = PublishedAgentPolicy("kiosk-test", 1, "", mapOf("kiosk" to mapOf(
    "allowlist" to listOf(pkg, "com.android.settings"),
    "layout" to mapOf("header_title" to "Test kiosk", "show_logo" to true),
    "exit_pin" to mapOf("salt" to "AAAAAAAAAAAAAAAAAAAAAA==", "hash" to "69WnCQgyrXF/ZDfbTN0PgRdFlHpjpAiM0XZiTojKYRw=", "iterations" to 100_000),
)))
