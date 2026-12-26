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

    @Test fun singleAppKioskAutoLaunchesAfterDelayAndHeaderTapCancelsAndReportsCapability() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = shadowOf(activity.packageManager)
        val info = ApplicationInfo().apply { packageName = "id.u40s.cekstok"; nonLocalizedLabel = "Cek Stok"; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = info.packageName; applicationInfo = info })
        val main = ComponentName(info.packageName, "${info.packageName}.Main")
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = info.packageName; name = main.className; applicationInfo = info; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(main, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })

        val store = AgentStore(activity)
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-single",
                1,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to info.packageName)),
                        "layout" to mapOf("mode" to "single", "header_title" to "Single Kiosk"),
                    ),
                ),
            ),
        )
        assertTrue("kiosk_single_v1" in id.cendoryx.agent.sync.AgentSync.heartbeatFacts(activity).agentCapabilities)

        // 1. Header tap cancels auto-launch.
        controller.setup()
        assertEquals(null, shadowOf(activity).nextStartedActivity)
        val root = activity.findViewById<ViewGroup>(android.R.id.content)
        val title = descendants(root).filterIsInstance<TextView>().first { it.text == "Single Kiosk" }
        title.performClick()
        shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(6))
        assertEquals(null, shadowOf(activity).nextStartedActivity)
        val pausedLabels = descendants(root).filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue(activity.getString(R.string.kiosk_launch_paused) in pausedLabels)

        // 2. Without header tap, auto-launch fires after 5s.
        controller.pause().resume()
        assertEquals(null, shadowOf(activity).nextStartedActivity)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(5))
        assertEquals(info.packageName, shadowOf(activity).nextStartedActivity?.`package` ?: shadowOf(activity).nextStartedActivity?.component?.packageName)
    }

    @Test fun singleAppKioskShowsNotInstalledWhenDeletedAndHeaderTapKeepsUpdateRetry() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val store = AgentStore(activity)
        store.saveLastSafeKiosk(
            LastSafeKioskPlan(
                mode = KioskMode.LAUNCHER,
                tilePackages = listOf("id.u40s.deleted"),
                companionPackages = emptyList(),
                lockTaskPackages = listOf(activity.packageName, "id.u40s.deleted"),
                isAgentSelfPin = false,
                layout = KioskLayout(mode = "single", headerTitle = "Deleted Kiosk"),
                autoLaunchPackage = "id.u40s.deleted",
            ),
        )
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-del",
                1,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to "id.u40s.deleted")),
                        "layout" to mapOf("mode" to "single", "header_title" to "Deleted Kiosk"),
                    ),
                ),
            ),
        )
        controller.setup()
        val labels = descendants(activity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue(activity.getString(R.string.kiosk_not_installed) in labels)
        assertFalse(activity.getString(R.string.kiosk_app_updating) in labels)

        // Header tap while retrying must NOT show launch-paused message.
        val title = descendants(activity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().first { it.text == "Deleted Kiosk" }
        title.performClick()
        val afterTapLabels = descendants(activity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertFalse(activity.getString(R.string.kiosk_launch_paused) in afterTapLabels)

        // Five taps spread across a 2-second retry re-render must still open the PIN exit dialog.
        repeat(2) {
            descendants(activity.findViewById<ViewGroup>(android.R.id.content))
                .filterIsInstance<TextView>().first { it.text == "Deleted Kiosk" }.performClick()
        }
        shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(2))
        repeat(2) {
            descendants(activity.findViewById<ViewGroup>(android.R.id.content))
                .filterIsInstance<TextView>().first { it.text == "Deleted Kiosk" }.performClick()
        }
        assertEquals(
            activity.getString(R.string.kiosk_exit_no_pin),
            org.robolectric.shadows.ShadowToast.getTextOfLatestToast(),
        )
    }

    @Test fun bootReceiverOpensKioskLauncherLocallyWithoutNetwork() {
        val app = org.robolectric.RuntimeEnvironment.getApplication()
        val dpm = app.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(app)
        shadowOf(dpm).setDeviceOwner(admin)
        val store = AgentStore(app)
        app.getSharedPreferences("cendoryx_agent", android.content.Context.MODE_PRIVATE)
            .edit().putString("server_url", "https://mdm.example.test").commit()
        store.saveLastSafeKiosk(
            LastSafeKioskPlan(
                mode = KioskMode.LAUNCHER,
                tilePackages = listOf("id.u40s.cekstok"),
                companionPackages = emptyList(),
                lockTaskPackages = listOf(app.packageName, "id.u40s.cekstok"),
                isAgentSelfPin = false,
                layout = KioskLayout(mode = "single", headerTitle = "Single Kiosk"),
                autoLaunchPackage = "id.u40s.cekstok",
            ),
        )
        val config = androidx.work.Configuration.Builder().build()
        runCatching { androidx.work.WorkManager.initialize(app, config) }
        val receiver = id.cendoryx.agent.work.BootReceiver()
        receiver.onReceive(app, Intent(Intent.ACTION_MY_PACKAGE_REPLACED))
        assertEquals(
            KioskLauncherActivity::class.java.name,
            shadowOf(app).nextStartedActivity?.component?.className,
        )
    }

    @Test fun singleAppKioskCrashLoopShowsCrashingMessageAndStopsAutoLaunch() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = shadowOf(activity.packageManager)
        val info = ApplicationInfo().apply { packageName = "id.u40s.crash"; nonLocalizedLabel = "Crash App"; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = info.packageName; applicationInfo = info })
        val main = ComponentName(info.packageName, "${info.packageName}.Main")
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = info.packageName; name = main.className; applicationInfo = info; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(main, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })

        val store = AgentStore(activity)
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-crash",
                1,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to info.packageName)),
                        "layout" to mapOf("mode" to "single", "header_title" to "Crash Kiosk"),
                    ),
                ),
            ),
        )
        store.saveSingleAppGuardState(
            id.cendoryx.agent.core.KioskSingleAppGuard.State(
                packageName = info.packageName,
                lastLaunchAtMs = System.currentTimeMillis() - 500L,
                rapidReturnCount = 2,
            ),
        )
        controller.setup()
        assertTrue(id.cendoryx.agent.core.KioskSingleAppGuard.isInBackoff(store.singleAppGuardState(), info.packageName, System.currentTimeMillis()))
        val labels = descendants(activity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue(labels.any { it.contains("60") || it.contains("59") })
        assertFalse("Open now button must be hidden during crash backoff", activity.getString(R.string.kiosk_open_now) in labels)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10))
        assertEquals(null, shadowOf(activity).nextStartedActivity)
    }

    @Test fun singleAppKioskMissingLaunchIntentShowsUpdatingMessage() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = shadowOf(activity.packageManager)
        val updInfo = ApplicationInfo().apply { packageName = "id.u40s.updating"; nonLocalizedLabel = "Updating App"; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = updInfo.packageName; applicationInfo = updInfo })
        val store = AgentStore(activity)
        store.saveLastSafeKiosk(
            LastSafeKioskPlan(
                mode = KioskMode.LAUNCHER,
                tilePackages = listOf("id.u40s.updating"),
                companionPackages = emptyList(),
                lockTaskPackages = listOf(activity.packageName, "id.u40s.updating"),
                isAgentSelfPin = false,
                layout = KioskLayout(mode = "single", headerTitle = "Updating Kiosk"),
                autoLaunchPackage = "id.u40s.updating",
            ),
        )
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-upd",
                1,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to "id.u40s.updating")),
                        "layout" to mapOf("mode" to "single", "header_title" to "Updating Kiosk"),
                    ),
                ),
            ),
        )
        controller.setup()
        val labels = descendants(activity.findViewById<ViewGroup>(android.R.id.content))
            .filterIsInstance<TextView>().map { it.text.toString() }.toList()
        assertTrue(activity.getString(R.string.kiosk_app_updating) in labels)
        assertEquals(null, shadowOf(activity).nextStartedActivity)
    }

    @Test fun singleAppKioskSchedulesRecoverySyncAfterRelaunchingCrashingApp() {
        val controller = Robolectric.buildActivity(KioskLauncherActivity::class.java)
        val activity = controller.get()
        androidx.work.testing.WorkManagerTestInitHelper.initializeTestWorkManager(activity)
        val dpm = activity.getSystemService(DevicePolicyManager::class.java)
        val admin = CendoryxAdminReceiver.component(activity)
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = shadowOf(activity.packageManager)
        val info = ApplicationInfo().apply { packageName = "id.u40s.recover"; nonLocalizedLabel = "Recover App"; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = info.packageName; applicationInfo = info })
        val main = ComponentName(info.packageName, "${info.packageName}.Main")
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = info.packageName; name = main.className; applicationInfo = info; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(main, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })

        val store = AgentStore(activity)
        store.savePolicy(
            PublishedAgentPolicy(
                "kiosk-rec",
                1,
                "",
                mapOf(
                    "kiosk" to mapOf(
                        "items" to listOf(mapOf("type" to "package", "package" to info.packageName)),
                        "layout" to mapOf("mode" to "single", "header_title" to "Recover Kiosk"),
                    ),
                ),
            ),
        )
        store.saveSingleAppGuardState(
            id.cendoryx.agent.core.KioskSingleAppGuard.State(
                packageName = info.packageName,
                crashing = true,
            ),
        )

        controller.setup()
        shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(5))
        assertEquals(info.packageName, shadowOf(activity).nextStartedActivity?.`package` ?: shadowOf(activity).nextStartedActivity?.component?.packageName)
        val jobs = androidx.work.WorkManager.getInstance(activity)
            .getWorkInfosForUniqueWork(id.cendoryx.agent.work.AgentScheduler.ONE_SHOT_WORK).get()
        assertTrue("expected one-shot recovery sync scheduled after relaunch", jobs.any { it.state == androidx.work.WorkInfo.State.ENQUEUED })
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
