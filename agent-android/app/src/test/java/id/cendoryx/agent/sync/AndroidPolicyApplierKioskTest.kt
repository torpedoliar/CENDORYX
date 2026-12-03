package id.cendoryx.agent.sync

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
import android.provider.MediaStore
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AppsRule
import id.cendoryx.agent.core.KioskItem
import id.cendoryx.agent.core.KioskLayout
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.ui.KioskLauncherActivity
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class AndroidPolicyApplierKioskTest {
    private val app = RuntimeEnvironment.getApplication()
    private val admin = CendoryxAdminReceiver.component(app)
    private val dpm = app.getSystemService(DevicePolicyManager::class.java)
    private val store = AgentStore(app)
    private val applier = AndroidPolicyApplier(app, admin, store)
    private val kioskComp = ComponentName(app, KioskLauncherActivity::class.java)
    private val stockComp = ComponentName("com.test.stockhome", "com.test.stockhome.StockHome")
    private val homeFilter = IntentFilter(Intent.ACTION_MAIN).apply {
        addCategory(Intent.CATEGORY_HOME)
        addCategory(Intent.CATEGORY_DEFAULT)
    }
    private val pm = shadowOf(app.packageManager)

    init {
        shadowOf(dpm).setDeviceOwner(admin)
        val stockApp = ApplicationInfo().apply { packageName = stockComp.packageName; flags = ApplicationInfo.FLAG_SYSTEM; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = stockComp.packageName; applicationInfo = stockApp })
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = stockComp.packageName; name = stockComp.className; applicationInfo = stockApp; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(stockComp, homeFilter)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
    }

    private fun installLaunchableApp(pkg: String, label: String, extraFilter: IntentFilter? = null, system: Boolean = false) {
        val info = ApplicationInfo().apply {
            packageName = pkg
            nonLocalizedLabel = label
            enabled = true
            if (system) flags = ApplicationInfo.FLAG_SYSTEM
        }
        pm.installPackage(PackageInfo().apply {
            packageName = pkg
            versionName = "1.0"
            @Suppress("DEPRECATION")
            versionCode = 1
            applicationInfo = info
        })
        val mainComp = ComponentName(pkg, "$pkg.Main")
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = pkg; name = mainComp.className; applicationInfo = info; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(mainComp, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })
        if (extraFilter != null) {
            val handler = ComponentName(pkg, "$pkg.Handler")
            pm.addOrUpdateActivity(ActivityInfo().apply {
                packageName = pkg; name = handler.className; applicationInfo = info; enabled = true; exported = true
            })
            extraFilter.addCategory(Intent.CATEGORY_DEFAULT)
            pm.addIntentFilterForActivity(handler, extraFilter)
        }
    }

    @Test fun categoryPolicyAppliesWithMinimalCompanionsAndPreservesLastSafeOnFailure() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        installLaunchableApp("com.google.android.providers.media.module", "Media", system = true)
        installLaunchableApp("com.android.settings", "Settings", system = true)

        val safeRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("camera")),
            hasItems = true,
        )
        val ok = applier.applyAll(listOf(safeRule))
        assertEquals(RuleApplyState.APPLIED, ok.first { it.rule == "kiosk" }.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.providers.media.module"))
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertNotNull(store.lastSafeKiosk())
        assertEquals(listOf("com.vendor.cam"), store.lastSafeKiosk()!!.tilePackages)

        // Now push a newer policy whose category ("notes") fails resolution -> MUST preserve last-known-safe kiosk!
        val failingRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("notes")),
            hasItems = true,
        )
        val failed = applier.applyAll(listOf(failingRule))
        val kioskOutcome = failed.first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, kioskOutcome.state)
        assertTrue(kioskOutcome.reason!!.contains("notes"))
        // Last safe lock-task packages, HOME component, and persisted safe plan stay intact!
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertEquals(listOf("com.vendor.cam"), store.lastSafeKiosk()!!.tilePackages)

        // Rollback without APK downgrade: republish a package-only allowlist policy -> succeeds and replaces safe state.
        installLaunchableApp("com.sli.qc", "QC Inspect")
        val rollbackRule = KioskRule(
            allowlist = listOf(app.packageName, "com.sli.qc"),
            items = listOf(KioskItem.Package("com.sli.qc")),
            hasItems = true,
        )
        val rolledBack = applier.applyAll(listOf(rollbackRule))
        assertEquals(RuleApplyState.APPLIED, rolledBack.first { it.rule == "kiosk" }.state)
        assertTrue(dpm.isLockTaskPermitted("com.sli.qc"))
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(listOf("com.sli.qc"), store.lastSafeKiosk()!!.tilePackages)

        // Explicit revocation (items: []) -> clears kiosk AND clears lastSafeKiosk.
        val revoked = applier.applyAll(listOf(KioskRule(emptyList(), items = emptyList(), hasItems = true)))
        assertEquals(RuleApplyState.APPLIED, revoked.first { it.rule == "kiosk" }.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.sli.qc"))
        assertNull(store.lastSafeKiosk())
    }

    @Test fun freshDeviceFailureDoesNotPartiallyLockAndSingleModeStaysSelfPin() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)

        // Fresh device with failing policy stays unlocked.
        val failFresh = applier.applyAll(listOf(KioskRule(emptyList(), items = listOf(KioskItem.Category("notes")), hasItems = true)))
        assertEquals(RuleApplyState.FAILED, failFresh.first { it.rule == "kiosk" }.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertNull(store.lastSafeKiosk())

        // SINGLE mode with 1 category + companion stays SELF_PIN (does NOT launch KioskLauncherActivity HOME).
        val singleRes = applier.applyAll(
            listOf(
                KioskRule(
                    allowlist = emptyList(),
                    layout = KioskLayout(mode = "single"),
                    items = listOf(KioskItem.Category("camera")),
                    hasItems = true,
                ),
            ),
        )
        assertEquals(RuleApplyState.APPLIED, singleRes.first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.SELF_PIN, store.lastSafeKiosk()?.mode)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))
        assertFalse(dpm.isLockTaskPermitted(app.packageName))

        // apps.blocked filters out the camera app -> resolution fails and preserves prior safe single-pin.
        val blockedRes = applier.applyAll(
            listOf(
                AppsRule(listOf("com.vendor.cam")),
                KioskRule(
                    allowlist = emptyList(),
                    layout = KioskLayout(mode = "single"),
                    items = listOf(KioskItem.Category("camera")),
                    hasItems = true,
                ),
            ),
        )
        assertEquals(RuleApplyState.FAILED, blockedRes.first { it.rule == "kiosk" }.state)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
    }
}
