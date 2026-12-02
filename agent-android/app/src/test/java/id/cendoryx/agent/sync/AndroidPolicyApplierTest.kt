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
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.WebFilterRule
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.ui.KioskLauncherActivity
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class AndroidPolicyApplierTest {
    private val app = RuntimeEnvironment.getApplication()
    private val admin = CendoryxAdminReceiver.component(app)
    private val dpm = app.getSystemService(DevicePolicyManager::class.java)
    private val store = AgentStore(app)
    private val applier = AndroidPolicyApplier(app, admin, store)
    private val kiosk = ComponentName(app, KioskLauncherActivity::class.java)
    private val stock = ComponentName("com.test.stockhome", "com.test.stockhome.StockHome")
    private val home = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME)
    private val pm = shadowOf(app.packageManager)
    private val filter = IntentFilter(Intent.ACTION_MAIN).apply {
        addCategory(Intent.CATEGORY_HOME)
        addCategory(Intent.CATEGORY_DEFAULT)
    }

    init {
        shadowOf(dpm).setDeviceOwner(admin)
        val stockApp = ApplicationInfo().apply { packageName = stock.packageName; flags = ApplicationInfo.FLAG_SYSTEM; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = stock.packageName; applicationInfo = stockApp })
        pm.addOrUpdateActivity(ActivityInfo().apply {
            packageName = stock.packageName; name = stock.className; applicationInfo = stockApp; enabled = true; exported = true
        })
        pm.addIntentFilterForActivity(stock, filter)
    }

    @Test fun replacesLegacyStockPreferenceAndRequestsKioskImmediately() {
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        dpm.addPersistentPreferredActivity(admin, filter, stock)
        val result = applier.applyAll(listOf(KioskRule(listOf(app.packageName, "com.android.settings"))))
        assertEquals(RuleApplyState.APPLIED, result.first { it.rule == "kiosk" }.state)
        val preferred = mutableListOf<ComponentName>()
        pm.getPersistentPreferredActivities(mutableListOf(), preferred, stock.packageName)
        assertTrue(preferred.isEmpty())
        assertEquals(kiosk, shadowOf(app).nextStartedActivity?.component)
        val kioskTargets = mutableListOf<ComponentName>()
        pm.getPersistentPreferredActivities(mutableListOf(), kioskTargets, app.packageName)
        assertEquals(listOf(kiosk), kioskTargets)
    }

    @Test fun doesNotClaimTakeoverIfLockTaskNeverStarts() {
        val result = applier.applyAll(listOf(KioskRule(listOf(app.packageName, "com.android.settings"))))
        assertEquals(RuleApplyState.FAILED, result.first { it.rule == "kiosk" }.state)
    }

    @Test fun rollbackRemovesKioskFromHomeAndClearsLockTaskPackages() {
        dpm.setLockTaskPackages(admin, arrayOf(app.packageName))
        app.packageManager.setComponentEnabledSetting(kiosk, PackageManager.COMPONENT_ENABLED_STATE_ENABLED, PackageManager.DONT_KILL_APP)
        dpm.addPersistentPreferredActivity(admin, filter, kiosk)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val result = applier.applyAll(listOf(KioskRule(emptyList())))
        assertEquals(RuleApplyState.APPLIED, result.first { it.rule == "kiosk" }.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(stock.packageName, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.packageName)
    }

    @Test fun syncDuringAdminExitPauseKeepsKioskReleasedThenReclaimsAfterPause() {
        val rule = KioskRule(listOf(app.packageName, "com.android.settings"))
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000)
        val paused = applier.applyAll(listOf(rule))
        assertEquals(RuleApplyState.APPLIED, paused.first { it.rule == "kiosk" }.state)
        // An allowlisted app opened before the exit must not keep its lock-task task.
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(stock.packageName, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.packageName)
        assertNull(shadowOf(app).nextStartedActivity)

        store.setKioskPausedUntil(0L)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        applier.applyAll(listOf(rule))
        assertTrue(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(kiosk, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.let { ComponentName(it.packageName, it.name) })
    }

    @Test fun webFilterStartsBeforeApplyReturnsButAnUnstartedTunnelIsNotApplied() {
        store.setWebFilterActive(true) // leftover from a previous process, not proof of a live tunnel
        val result = applier.applyAll(listOf(WebFilterRule("blocklist", listOf("blocked.example.com"))))
        assertEquals(RuleApplyState.FAILED, result.first { it.rule == "web_filter" }.state)
        val start = shadowOf(app).nextStartedService
        assertEquals(DnsFilterVpnService.ACTION_START, start?.action)
        assertEquals(DnsFilterVpnService::class.java.name, start?.component?.className)
        assertNull(shadowOf(app).nextStartedService)
    }

    @Test fun manualReturnReentersKioskDuringPauseAndRefusesWhenPolicyOrOwnerGone() {
        store.savePolicy(PublishedAgentPolicy("p-kiosk", 1L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)

        val ok = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.APPLIED, ok.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertTrue(dpm.isLockTaskPermitted("com.android.settings"))

        store.savePolicy(PublishedAgentPolicy("p-cleared", 2L, "", emptyMap()))
        assertNull(applier.activeMultiAppKioskRule())
        assertEquals(RuleApplyState.FAILED, applier.returnToKioskFromStatus().state)
    }
}
