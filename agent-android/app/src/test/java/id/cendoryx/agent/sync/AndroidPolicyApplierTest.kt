package id.cendoryx.agent.sync

import android.app.ActivityManager
import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ActivityNotFoundException
import android.content.ComponentName
import android.content.ContextWrapper
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.provider.MediaStore
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.KioskItem
import id.cendoryx.agent.core.KioskLayout
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.WebFilterRule
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.ui.KioskLauncherActivity
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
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

    @Test fun manualReturnRefusesWhenDeviceOwnerLost() {
        store.savePolicy(PublishedAgentPolicy("p-kiosk", 1L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        val pausedUntil = System.currentTimeMillis() + 60_000L
        store.setKioskPausedUntil(pausedUntil)
        shadowOf(dpm).setDeviceOwner(null)

        assertNull(applier.activeMultiAppKioskRule())
        val outcome = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, outcome.state)
        assertEquals(AndroidPolicyApplier.REASON_DEVICE_OWNER_REQUIRED, outcome.reason)
        assertEquals(pausedUntil, store.kioskPausedUntil())
    }

    @Test fun manualReturnCleansUpPartialKioskStateWhenPauseAlreadyExpired() {
        store.savePolicy(PublishedAgentPolicy("p-kiosk", 1L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        store.setKioskPausedUntil(0L)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val outcome = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, outcome.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(stock.packageName, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.packageName)
    }

    @Test fun manualReturnCatchesRuntimeExceptionRestoresPauseAndCleansUp() {
        store.savePolicy(PublishedAgentPolicy("p-kiosk", 1L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        val pausedUntil = System.currentTimeMillis() + 60_000L
        store.setKioskPausedUntil(pausedUntil)
        val throwingContext = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent?) {
                throw ActivityNotFoundException("sensitive internal detail")
            }
        }
        val throwingApplier = AndroidPolicyApplier(throwingContext, admin, store)

        val outcome = throwingApplier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, outcome.state)
        assertEquals("rejected: ActivityNotFoundException", outcome.reason)
        assertEquals(pausedUntil, store.kioskPausedUntil())
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(stock.packageName, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.packageName)
    }

    @Test fun manualReturnSerializesWithPolicyLockAndRespectsConcurrentRevocation() {
        store.savePolicy(PublishedAgentPolicy("p-kiosk", 1L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)

        val lockHeld = CountDownLatch(1)
        val returnFinished = AtomicBoolean(false)
        val outcomeRef = AtomicReference<id.cendoryx.agent.core.RuleOutcome?>()
        val syncThread = Thread {
            synchronized(AndroidPolicyApplier.policyLock) {
                lockHeld.countDown()
                Thread.sleep(50L)
                assertFalse(returnFinished.get())
                store.savePolicy(PublishedAgentPolicy("p-revoked", 2L, "", emptyMap()))
                applier.applyAll(emptyList())
            }
        }
        val returnThread = Thread {
            assertTrue(lockHeld.await(5, TimeUnit.SECONDS))
            outcomeRef.set(applier.returnToKioskFromStatus())
            returnFinished.set(true)
        }
        syncThread.start()
        returnThread.start()
        syncThread.join(5_000L)
        returnThread.join(5_000L)

        val outcome = outcomeRef.get()
        assertEquals(RuleApplyState.FAILED, outcome?.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_NOT_ACTIVE, outcome?.reason)
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))
    }

    @Test fun manualReturnSupportsCategoryKioskAndPreservesLastSafeCleanupOnPauseFailure() {
        val camInfo = ApplicationInfo().apply { packageName = "com.vendor.cam"; flags = ApplicationInfo.FLAG_SYSTEM; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = "com.vendor.cam"; applicationInfo = camInfo })
        val camMain = ComponentName("com.vendor.cam", "com.vendor.cam.Main")
        pm.addOrUpdateActivity(ActivityInfo().apply { packageName = "com.vendor.cam"; name = camMain.className; applicationInfo = camInfo; enabled = true; exported = true })
        pm.addIntentFilterForActivity(camMain, IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_LAUNCHER) })
        val camCapture = ComponentName("com.vendor.cam", "com.vendor.cam.Capture")
        pm.addOrUpdateActivity(ActivityInfo().apply { packageName = "com.vendor.cam"; name = camCapture.className; applicationInfo = camInfo; enabled = true; exported = true })
        pm.addIntentFilterForActivity(camCapture, IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE).apply { addCategory(Intent.CATEGORY_DEFAULT) })
        val permInfo = ApplicationInfo().apply { packageName = "com.google.android.permissioncontroller"; flags = ApplicationInfo.FLAG_SYSTEM; enabled = true }
        pm.installPackage(PackageInfo().apply { packageName = "com.google.android.permissioncontroller"; applicationInfo = permInfo })

        store.savePolicy(PublishedAgentPolicy("p-cat", 1L, "", mapOf(
            "kiosk" to mapOf(
                "items" to listOf(mapOf("type" to "category", "category" to "camera")),
                "layout" to mapOf("mode" to "multi"),
            ),
        )))
        val pausedUntil = System.currentTimeMillis() + 60_000L
        store.setKioskPausedUntil(pausedUntil)
        applier.applyAll(listOf(KioskRule(emptyList(), layout = KioskLayout(mode = "multi"), items = listOf(KioskItem.Category("camera")), hasItems = true)))
        val safe = store.lastSafeKiosk()
        assertEquals(KioskMode.LAUNCHER, safe?.mode)
        assertTrue(applier.hasActiveMultiAppKiosk())

        // Failed return during pause must restore pause and clean up DPM state even when lastSafeKiosk exists.
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val failed = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, failed.state)
        assertEquals(pausedUntil, store.kioskPausedUntil())
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(safe, store.lastSafeKiosk())

        // Successful return re-enters category kiosk with resolved tile and companion packages.
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val ok = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.APPLIED, ok.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))

        // If a newer kiosk rule fails resolution while paused, lastSafeKiosk fallback remains re-enterable.
        store.setKioskPausedUntil(pausedUntil)
        applier.releaseKioskForPause()
        store.savePolicy(PublishedAgentPolicy("p-bad-cat", 2L, "", mapOf(
            "kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "notes"))),
        )))
        assertTrue(applier.hasActiveMultiAppKiosk())
        val fallbackOk = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.APPLIED, fallbackOk.state)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
    }

    @Test fun manualReturnFailureWithoutPausePreservesLastSafeLauncherPackagesAndHome() {
        val am = shadowOf(app.getSystemService(ActivityManager::class.java))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val safeRule = KioskRule(listOf(app.packageName, "com.android.settings"))
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(safeRule)).first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.LAUNCHER, store.lastSafeKiosk()?.mode)

        // Newer multi-app rule fails because lock task drops (no active pause).
        // PR #8 rollback must stay intact: lockTaskPackages reverts to lastSafeKiosk and HOME stays kiosk.
        store.setKioskPausedUntil(0L)
        store.savePolicy(PublishedAgentPolicy("p-new", 2L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.example.other")),
        )))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val failed = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, failed.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.android.settings"))
        assertFalse(dpm.isLockTaskPermitted("com.example.other"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_ENABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(kiosk, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.let { ComponentName(it.packageName, it.name) })

        // Uncaught RuntimeException from startActivity without pause also preserves lastSafeKiosk packages and HOME.
        val throwingContext = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent?) {
                throw ActivityNotFoundException("launch blocked")
            }
        }
        val throwingApplier = AndroidPolicyApplier(throwingContext, admin, store)
        val thrown = throwingApplier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, thrown.state)
        assertEquals("rejected: ActivityNotFoundException", thrown.reason)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.android.settings"))
        assertFalse(dpm.isLockTaskPermitted("com.example.other"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_ENABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(kiosk, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.let { ComponentName(it.packageName, it.name) })
    }

    @Test fun manualReturnFailureWithoutPausePreservesLastSafeSelfPinPackagesAndKeepsLauncherDisabled() {
        val selfPinRule = KioskRule(listOf(app.packageName))
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(selfPinRule)).first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.SELF_PIN, store.lastSafeKiosk()?.mode)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))

        // Transition SELF_PIN -> LAUNCHER without pause fails when lock task cannot engage.
        store.setKioskPausedUntil(0L)
        store.savePolicy(PublishedAgentPolicy("p-launcher", 2L, "", mapOf(
            "kiosk" to mapOf("allowlist" to listOf(app.packageName, "com.android.settings")),
        )))
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)

        val failed = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, failed.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_NOT_LOCKED, failed.reason)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.android.settings"))
        assertEquals(PackageManager.COMPONENT_ENABLED_STATE_DISABLED, app.packageManager.getComponentEnabledSetting(kiosk))
        assertEquals(stock.packageName, app.packageManager.resolveActivity(home, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.packageName)
    }

    @Test fun passwordRuleWaitsUntilSufficientPromptsOutsideKioskAndClearsOnCompliance() {
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = app.getSystemService(android.os.PowerManager::class.java)
        shadowOf(pm).setIsInteractive(true)
        shadowOf(dpm).setActivePasswordSufficient(false)
        val am = shadowOf(app.getSystemService(ActivityManager::class.java))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val rule = id.cendoryx.agent.core.PasswordRule("numeric", 6)

        // 1. Without PIN -> WAITING password_not_set + prompt launched + ongoing notification posted.
        val waiting = applier.applyAll(listOf(rule)).first { it.rule == "password" }
        assertEquals(RuleApplyState.WAITING, waiting.state)
        assertEquals(AndroidPolicyApplier.REASON_PASSWORD_NOT_SET, waiting.reason)
        assertEquals(DevicePolicyManager.ACTION_SET_NEW_PASSWORD, shadowOf(app).nextStartedActivity?.action)
        val nm = app.getSystemService(android.app.NotificationManager::class.java)
        assertTrue(shadowOf(nm).allNotifications.isNotEmpty())

        // 2. Within 15-min cooldown -> still WAITING, does NOT re-open Settings.
        val waitingAgain = applier.applyAll(listOf(rule)).first { it.rule == "password" }
        assertEquals(RuleApplyState.WAITING, waitingAgain.state)
        assertNull(shadowOf(app).nextStartedActivity)

        // 3. After PIN set -> APPLIED in one sync, notification cancelled.
        shadowOf(dpm).setActivePasswordSufficient(true)
        val applied = applier.applyAll(listOf(rule)).first { it.rule == "password" }
        assertEquals(RuleApplyState.APPLIED, applied.state)
        assertTrue(shadowOf(nm).allNotifications.isEmpty())

        // 4. Requirement raised -> WAITING again; inside kiosk -> does NOT open Settings.
        shadowOf(dpm).setActivePasswordSufficient(false)
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val kioskWaiting = applier.applyAll(listOf(id.cendoryx.agent.core.PasswordRule("alphanumeric", 8))).first { it.rule == "password" }
        assertEquals(RuleApplyState.WAITING, kioskWaiting.state)
        assertEquals(AndroidPolicyApplier.REASON_PASSWORD_NOT_SET, kioskWaiting.reason)
        assertNull(shadowOf(app).nextStartedActivity)
    }

    @Test fun passwordRuleWithoutMinLengthStillWaitsUntilPinSufficientAndDoesNotRepostSameNotification() {
        shadowOf(dpm).setDeviceOwner(admin)
        val pm = app.getSystemService(android.os.PowerManager::class.java)
        shadowOf(pm).setIsInteractive(true)
        shadowOf(dpm).setActivePasswordSufficient(false)
        shadowOf(app.getSystemService(ActivityManager::class.java)).setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val nm = app.getSystemService(android.app.NotificationManager::class.java)
        val rule = id.cendoryx.agent.core.PasswordRule("numeric", null)

        val first = applier.applyAll(listOf(rule)).first { it.rule == "password" }
        assertEquals(RuleApplyState.WAITING, first.state)
        assertEquals(AndroidPolicyApplier.REASON_PASSWORD_NOT_SET, first.reason)
        val firstNotif = nm.activeNotifications.first { it.id == 4 }.notification
        assertTrue(firstNotif.flags and android.app.Notification.FLAG_ONLY_ALERT_ONCE != 0)

        // Second sync with identical requirement & still insufficient: must NOT call notify() again.
        val second = applier.applyAll(listOf(rule)).first { it.rule == "password" }
        assertEquals(RuleApplyState.WAITING, second.state)
        val secondNotif = nm.activeNotifications.first { it.id == 4 }.notification
        org.junit.Assert.assertSame(firstNotif, secondNotif)

        // Quality "none" still exits early and clears notification.
        val cleared = applier.applyAll(listOf(id.cendoryx.agent.core.PasswordRule("none", null))).first { it.rule == "password" }
        assertEquals(RuleApplyState.APPLIED, cleared.state)
        assertTrue(nm.activeNotifications.isEmpty())
    }
}
