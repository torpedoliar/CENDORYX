package id.cendoryx.agent.ui

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.provider.MediaStore
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.KioskLayout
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

    @Test fun rendersResolvedCategoryTileWithoutCompanionTilesAndFallsBackToLastSafe() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = shadowOf(activity.packageManager)

        fun installApp(pkg: String, label: String, filter: IntentFilter? = null) {
            val info = ApplicationInfo().apply { packageName = pkg; nonLocalizedLabel = label; enabled = true }
            pm.installPackage(PackageInfo().apply { packageName = pkg; applicationInfo = info })
            val main = ComponentName(pkg, "$pkg.Main")
            pm.addOrUpdateActivity(ActivityInfo().apply {
                packageName = pkg; name = main.className; applicationInfo = info; enabled = true; exported = true
            })
            pm.addIntentFilterForActivity(main, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })
            if (filter != null) {
                val h = ComponentName(pkg, "$pkg.Handler")
                pm.addOrUpdateActivity(ActivityInfo().apply {
                    packageName = pkg; name = h.className; applicationInfo = info; enabled = true; exported = true
                })
                filter.addCategory(Intent.CATEGORY_DEFAULT)
                pm.addIntentFilterForActivity(h, filter)
            }
        }

        installApp("com.vendor.camera", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE))
        installApp("com.google.android.permissioncontroller", "Permission Controller")
        installApp("com.google.android.providers.media.module", "Media Storage")

        val store = AgentStore(activity)
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-cat",
                2,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "category", "category" to "camera")),
                        "layout" to mapOf("mode" to "multi", "header_title" to "Cat Kiosk"),
                    ),
                ),
            ),
        )
        controller.setup()
        val root = activity.findViewById<ViewGroup>(android.R.id.content)
        val labels = descendants(root).filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue("Vendor Camera tile must render", "Vendor Camera" in labels)
        assertFalse("Permission Controller companion must never render as tile", "Permission Controller" in labels)
        assertFalse("Media Storage companion must never render as tile", "Media Storage" in labels)

        // When a newer policy fails resolution while lastSafeKiosk is LAUNCHER, activity stays active with safe tiles.
        store.saveLastSafeKiosk(
            LastSafeKioskPlan(
                mode = KioskMode.LAUNCHER,
                tilePackages = listOf("com.vendor.camera"),
                companionPackages = listOf("com.google.android.permissioncontroller"),
                lockTaskPackages = listOf(activity.packageName, "com.vendor.camera", "com.google.android.permissioncontroller"),
                isAgentSelfPin = false,
                layout = KioskLayout(mode = "multi", headerTitle = "Safe Kiosk"),
            ),
        )
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-cat",
                3,
                "",
                mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "notes")))),
            ),
        )
        val fallbackController = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val fallbackActivity = fallbackController.get()
        fallbackController.setup()
        assertFalse("Activity must stay active with last-known-safe tiles", fallbackActivity.isFinishing)
        val safeLabels = descendants(fallbackActivity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue("Vendor Camera fallback tile must render", "Vendor Camera" in safeLabels)
        assertTrue("Safe Kiosk header must render", "Safe Kiosk" in safeLabels)

        // With prerequisites while lastSafeKiosk exists: fallback still renders previous safe kiosk.
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-prereq",
                4,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                        "prerequisites" to listOf(
                            mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to "11111111-1111-4111-8111-111111111111"),
                        ),
                    ),
                ),
            ),
        )
        val upgradeController = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val upgradeActivity = upgradeController.get()
        upgradeController.setup()
        assertFalse("Upgrade with prerequisites must preserve lastSafeKiosk launcher", upgradeActivity.isFinishing)
        val upgradeLabels = descendants(upgradeActivity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue("Vendor Camera fallback must render during prereq wait", "Vendor Camera" in upgradeLabels)

        // First activation with prerequisites and NO lastSafeKiosk: launcher finishes cleanly.
        store.clearLastSafeKiosk()
        val firstInstallController = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val firstInstallActivity = firstInstallController.get()
        firstInstallController.setup()
        assertTrue("First activation with no lastSafeKiosk must finish launcher", firstInstallActivity.isFinishing)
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
