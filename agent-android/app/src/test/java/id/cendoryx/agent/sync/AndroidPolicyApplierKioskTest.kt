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
import id.cendoryx.agent.core.AckLedger
import id.cendoryx.agent.core.AckOutcome
import id.cendoryx.agent.core.AckReceipt
import id.cendoryx.agent.core.AgentApi
import id.cendoryx.agent.core.AgentCommand
import id.cendoryx.agent.core.AgentCredential
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.AgentSession
import id.cendoryx.agent.core.AgentState
import id.cendoryx.agent.core.AgentWire
import id.cendoryx.agent.core.AppsRule
import id.cendoryx.agent.core.BackoffPolicy
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.CommandExecutor
import id.cendoryx.agent.core.DeviceFacts
import id.cendoryx.agent.core.EnrollmentGrant
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.HeartbeatFacts
import id.cendoryx.agent.core.KioskItem
import id.cendoryx.agent.core.KioskLayout
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskPrerequisiteRelease
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.Retrier
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.SyncEngine
import id.cendoryx.agent.core.SyncOutcome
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

        // SINGLE mode with 1 foreign app uses LAUNCHER holder with agent in lockTaskPackages.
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
        assertEquals(KioskMode.LAUNCHER, store.lastSafeKiosk()?.mode)
        assertEquals("com.vendor.cam", store.lastSafeKiosk()?.autoLaunchPackage)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))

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

    @Test fun parseFailureOnKioskPreservesLastSafeKioskAndEmitsSingleUnsupportedStatus() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        installLaunchableApp("com.google.android.providers.media.module", "Media", system = true)

        var lastHeartbeat: HeartbeatFacts? = null
        val policyQueue = ArrayDeque<PublishedAgentPolicy>()
        val fakeApi = object : AgentApi {
            override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> =
                AgentResponse.Rejected(500, "unused")

            override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
                lastHeartbeat = facts
                return AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
            }

            override fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?> =
                AgentResponse.Success(policyQueue.removeFirstOrNull())

            override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
                AgentResponse.Success(emptyList())

            override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> =
                AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
        }
        val executor = object : CommandExecutor {
            override fun execute(action: CommandAction): ExecutionResult = ExecutionResult.Succeeded
            override fun wipeBlockedReason(): String? = null
        }
        val engine = SyncEngine(
            api = fakeApi,
            executor = executor,
            ledger = AckLedger(),
            session = AgentSession(AgentState(AgentPhase.ENROLLED, AgentCredential("dev-1", "t-1", "g-1", "sec", null))),
            retrier = Retrier(BackoffPolicy(baseMs = 1, maxMs = 1, maxAttempts = 1)),
            retainPolicy = { true },
            policyApplier = applier,
            persistApplyState = { true },
        )
        val baseFacts = HeartbeatFacts(batteryPercent = 90, storageFreeBytes = 10_000L, agentVersion = "0.3.0")

        // 1. Apply valid Stage 2 kiosk policy -> lastSafeKiosk saved and lockTask active.
        policyQueue.addLast(
            PublishedAgentPolicy(
                "p-1", 1, "2026-12-03T00:00:00Z",
                mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "camera")))),
            ),
        )
        assertEquals(SyncOutcome.SYNCED, engine.sync(baseFacts).outcome)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertNotNull(store.lastSafeKiosk())

        // 2. Push policy with malformed "kiosk" key -> parse fails -> MUST keep lockTask & lastSafeKiosk,
        //    and policy_rule_status MUST contain exactly ONE "kiosk" entry ("unsupported").
        policyQueue.addLast(
            PublishedAgentPolicy(
                "p-1", 2, "2026-12-03T00:01:00Z",
                mapOf("kiosk" to mapOf("items" to "not-an-array")),
            ),
        )
        assertEquals(SyncOutcome.SYNCED, engine.sync(baseFacts).outcome)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertNotNull(store.lastSafeKiosk())
        val kioskStatuses = (lastHeartbeat?.policyRuleStatus ?: emptyList()).filter { it["rule"] == "kiosk" }
        assertEquals(1, kioskStatuses.size)
        assertEquals("unsupported", kioskStatuses.single()["state"])

        // 3. Push policy with NO "kiosk" key at all -> MUST call clearKiosk and clearLastSafeKiosk.
        policyQueue.addLast(
            PublishedAgentPolicy(
                "p-1", 3, "2026-12-03T00:02:00Z",
                mapOf("camera" to mapOf("disabled" to false)),
            ),
        )
        assertEquals(SyncOutcome.SYNCED, engine.sync(baseFacts).outcome)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertNull(store.lastSafeKiosk())
        val clearedStatuses = (lastHeartbeat?.policyRuleStatus ?: emptyList()).filter { it["rule"] == "kiosk" }
        assertEquals(1, clearedStatuses.size)
        assertEquals("applied", clearedStatuses.single()["state"])
    }

    @Test fun resolutionFailureAfterExitPinPauseReappliesLastSafeLauncherAndReportsFailed() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        installLaunchableApp("com.google.android.providers.media.module", "Media", system = true)

        val safeRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("camera")),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(safeRule)).first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.LAUNCHER, store.lastSafeKiosk()?.mode)

        // Simulate exit PIN pause releasing lock task & HOME temporarily.
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        applier.releaseKioskForPause()
        shadowOf(app).clearNextStartedActivities()
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(stockComp, resolvedHome())

        val failingRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("notes")),
            hasItems = true,
        )

        // While pause is still active, pause is respected (stays unlocked) and outcome is FAILED.
        val duringPause = applier.applyAll(listOf(failingRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, duringPause.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(stockComp, resolvedHome())
        assertNull(shadowOf(app).nextStartedActivity)

        // Once exit-PIN pause expires, resolution failure MUST re-apply lastSafeKiosk while reporting FAILED.
        store.setKioskPausedUntil(System.currentTimeMillis() - 1_000L)
        val afterPause = applier.applyAll(listOf(failingRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, afterPause.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))
        assertEquals(kioskComp, resolvedHome())
        assertEquals(kioskComp, shadowOf(app).nextStartedActivity?.component)
    }

    @Test fun singleAppForeignKioskReportsNotLockedAndAppCrashingAndSupportsPauseResume() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        val rule = KioskRule(
            allowlist = emptyList(),
            layout = KioskLayout(mode = "single"),
            items = listOf(KioskItem.Package("com.vendor.cam")),
            hasItems = true,
        )

        // When lock task does not engage -> FAILED with exact reason "kiosk_not_locked" and rolled back.
        val am = shadowOf(app.getSystemService(ActivityManager::class.java))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val notLocked = applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, notLocked.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_NOT_LOCKED, notLocked.reason)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertNull(store.lastSafeKiosk())

        // When lock task engages but app is in crash-loop backoff -> keeps device locked, reports "kiosk_app_crashing".
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        store.saveSingleAppGuardState(
            id.cendoryx.agent.core.KioskSingleAppGuard.State(
                packageName = "com.vendor.cam",
                crashBackoffUntilMs = System.currentTimeMillis() + 30_000L,
            ),
        )
        val crashing = applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, crashing.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_APP_CRASHING, crashing.reason)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))

        // After backoff expires while crashing flag is still set -> stays FAILED (no oscillation).
        store.saveSingleAppGuardState(
            id.cendoryx.agent.core.KioskSingleAppGuard.State.fromJson(
                """{"package_name":"com.vendor.cam","last_launch_at_ms":0,"rapid_return_count":0,"crash_backoff_until_ms":0,"crashing":true}""",
            ),
        )
        val stillCrashing = applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, stillCrashing.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_APP_CRASHING, stillCrashing.reason)

        // After backoff clears -> APPLIED, pause releases, returnToKioskFromStatus re-locks.
        store.clearSingleAppGuardState()
        store.savePolicy(
            PublishedAgentPolicy(
                "p-single",
                1L,
                "",
                mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "package", "package" to "com.vendor.cam")), "layout" to mapOf("mode" to "single"))),
            ),
        )
        val applied = applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.APPLIED, applied.state)
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        applier.releaseKioskForPause()
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        val resumed = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.APPLIED, resumed.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
    }

    @Test fun resolutionFailureAfterExitPinPauseReappliesLastSafeSelfPinAndReportsFailed() {
        val selfPinRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Package(app.packageName)),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(selfPinRule)).first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.SELF_PIN, store.lastSafeKiosk()?.mode)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))

        // Simulate exit PIN pause releasing lock task packages.
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        applier.releaseKioskForPause()
        assertFalse(dpm.isLockTaskPermitted(app.packageName))

        val failingRule = KioskRule(
            allowlist = emptyList(),
            layout = KioskLayout(mode = "single"),
            items = listOf(KioskItem.Category("notes")),
            hasItems = true,
        )

        // While pause is active, stay unlocked and report FAILED.
        assertEquals(RuleApplyState.FAILED, applier.applyAll(listOf(failingRule)).first { it.rule == "kiosk" }.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))

        // After pause ends, re-apply SELF_PIN lockTaskPackages (without setting kiosk HOME) and report FAILED.
        store.setKioskPausedUntil(System.currentTimeMillis() - 1_000L)
        val afterPause = applier.applyAll(listOf(failingRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, afterPause.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(stockComp, resolvedHome())
    }

    @Test fun launcherHomeFailureRollsBackLockTaskPackagesAndPreservesLastSafeKiosk() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.sli.qc", "QC Inspect")
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)

        // Fresh device with no lastSafeKiosk: if setLauncherHome fails, lockTaskPackages must roll back to empty.
        val am = shadowOf(app.getSystemService(ActivityManager::class.java))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val freshRule = KioskRule(
            allowlist = listOf(app.packageName, "com.sli.qc"),
            items = listOf(KioskItem.Package("com.sli.qc")),
            hasItems = true,
        )
        val freshFailed = applier.applyAll(listOf(freshRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, freshFailed.state)
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.sli.qc"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertEquals(stockComp, resolvedHome())
        assertNull(store.lastSafeKiosk())

        // Establish a valid lastSafeKiosk while lock task succeeds.
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_LOCKED)
        val safeRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("camera")),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(safeRule)).first { it.rule == "kiosk" }.state)
        assertEquals(listOf("com.vendor.cam"), store.lastSafeKiosk()?.tilePackages)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))

        // Now push a newer LAUNCHER rule while setLauncherHome fails (lock task does not engage).
        // lockTaskPackages MUST roll back to lastSafeKiosk (not keep com.sli.qc), and lastSafeKiosk stays unchanged.
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val failedUpgrade = applier.applyAll(listOf(freshRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, failedUpgrade.state)
        assertFalse(dpm.isLockTaskPermitted("com.sli.qc"))
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertTrue(dpm.isLockTaskPermitted("com.google.android.permissioncontroller"))
        assertEquals(listOf("com.vendor.cam"), store.lastSafeKiosk()?.tilePackages)
    }

    @Test fun launcherHomeFailureFromSelfPinRollsBackLockTaskAndDisablesLauncherHome() {
        installLaunchableApp("com.sli.qc", "QC Inspect")

        // Start in agent-only SELF_PIN mode.
        val selfPinRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Package(app.packageName)),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(selfPinRule)).first { it.rule == "kiosk" }.state)
        assertEquals(KioskMode.SELF_PIN, store.lastSafeKiosk()?.mode)
        assertEquals(stockComp, resolvedHome())

        // Transition SELF_PIN -> LAUNCHER where setLauncherHome fails (lock task fails to start).
        val am = shadowOf(app.getSystemService(ActivityManager::class.java))
        am.setLockTaskModeState(ActivityManager.LOCK_TASK_MODE_NONE)
        val launcherRule = KioskRule(
            allowlist = listOf(app.packageName, "com.sli.qc"),
            items = listOf(KioskItem.Package("com.sli.qc")),
            hasItems = true,
        )
        val outcome = applier.applyAll(listOf(launcherRule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, outcome.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_NOT_LOCKED, outcome.reason)

        // lockTaskPackages must roll back to SELF_PIN lastSafeKiosk, launcher must be disabled & NOT HOME.
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.sli.qc"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertEquals(stockComp, resolvedHome())
        assertEquals(KioskMode.SELF_PIN, store.lastSafeKiosk()?.mode)
        assertTrue(store.lastSafeKiosk()?.isAgentSelfPin == true)
    }

    @Test fun firstActivationWithWaitingOrFailedPrerequisitesStaysUnlockedUntilReady() {
        val releaseId = "11111111-1111-4111-8111-111111111111"
        assertNull(store.lastSafeKiosk())

        // 1. Waiting prerequisite on first activation keeps lockTaskPackages empty and HOME disabled.
        val waitingPolicy = PublishedAgentPolicy(
            policyId = "p-1",
            version = 4L,
            publishedAt = "2026-12-03T00:00:00Z",
            rules = mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                    "prerequisites" to listOf(
                        mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to releaseId),
                    ),
                ),
            ),
            kioskPrerequisites = listOf(
                KioskPrerequisiteRelease(
                    releaseId = releaseId,
                    forType = "package",
                    packageName = "com.sli.qc",
                    category = "",
                    versionCode = 10L,
                    sha256 = "a".repeat(64),
                    sizeBytes = 1024L,
                    signingCertSha256 = "b".repeat(64),
                    minSdk = 26,
                    url = "/v1/agent/apps/$releaseId/apk",
                    approved = true,
                ),
            ),
        )
        val waitOutcome = applier.applyAll(waitingPolicy, PolicyRules.parse(waitingPolicy.rules)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.WAITING, waitOutcome.state)
        assertTrue(waitOutcome.reason!!.contains("waiting_prereq"))
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertFalse(dpm.isLockTaskPermitted("com.sli.qc"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertEquals(stockComp, resolvedHome())
        assertNull(store.lastSafeKiosk())

        // 2. Failed (revoked) prerequisite on first activation also keeps kiosk inactive.
        val revokedPolicy = waitingPolicy.copy(
            version = 5L,
            kioskPrerequisites = waitingPolicy.kioskPrerequisites.map { it.copy(approved = false, url = "") },
        )
        val failOutcome = applier.applyAll(revokedPolicy, PolicyRules.parse(revokedPolicy.rules)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, failOutcome.state)
        assertTrue(failOutcome.reason!!.startsWith("prereq_release_revoked"))
        assertFalse(dpm.isLockTaskPermitted(app.packageName))
        assertEquals(stockComp, resolvedHome())
        assertNull(store.lastSafeKiosk())
    }

    @Test fun upgradeWithWaitingOrFailedPrerequisitesPreservesLastSafeKiosk() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)

        // Establish active prior launcher kiosk + lastSafeKiosk.
        val initialRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("camera")),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(initialRule)).first { it.rule == "kiosk" }.state)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(kioskComp, resolvedHome())
        assertNotNull(store.lastSafeKiosk())

        // Simulate prior exit-PIN pause having just expired so applyKiosk must re-assert lock task & HOME.
        applier.releaseKioskForPause()
        assertFalse(dpm.isLockTaskPermitted("com.vendor.cam"))
        store.setKioskPausedUntil(System.currentTimeMillis() - 1_000L)

        // 1. Upgrade policy with WAITING prerequisite preserves & re-applies lastSafeKiosk while reporting WAITING.
        val releaseId = "11111111-1111-4111-8111-111111111111"
        val waitingUpgrade = PublishedAgentPolicy(
            policyId = "p-1",
            version = 6L,
            publishedAt = "2026-12-03T00:00:00Z",
            rules = mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                    "prerequisites" to listOf(
                        mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to releaseId),
                    ),
                ),
            ),
            kioskPrerequisites = listOf(
                KioskPrerequisiteRelease(
                    releaseId = releaseId,
                    forType = "package",
                    packageName = "com.sli.qc",
                    category = "",
                    versionCode = 10L,
                    sha256 = "a".repeat(64),
                    sizeBytes = 1024L,
                    signingCertSha256 = "b".repeat(64),
                    minSdk = 26,
                    url = "/v1/agent/apps/$releaseId/apk",
                    approved = true,
                ),
            ),
        )
        val waitOutcome = applier.applyAll(waitingUpgrade, PolicyRules.parse(waitingUpgrade.rules)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.WAITING, waitOutcome.state)
        assertTrue(waitOutcome.reason!!.contains("waiting_prereq"))
        assertNotNull(store.lastSafeKiosk())
        assertEquals(listOf("com.vendor.cam"), store.lastSafeKiosk()?.tilePackages)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED,
            app.packageManager.getComponentEnabledSetting(kioskComp),
        )
        assertEquals(kioskComp, resolvedHome())

        // 2. Upgrade policy with FAILED (revoked) prerequisite ALSO preserves active lastSafeKiosk while reporting FAILED.
        val failedUpgrade = waitingUpgrade.copy(
            version = 7L,
            kioskPrerequisites = waitingUpgrade.kioskPrerequisites.map { it.copy(approved = false, url = "") },
        )
        val failOutcome = applier.applyAll(failedUpgrade, PolicyRules.parse(failedUpgrade.rules)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.FAILED, failOutcome.state)
        assertTrue(failOutcome.reason!!.startsWith("prereq_release_revoked"))
        assertNotNull(store.lastSafeKiosk())
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(kioskComp, resolvedHome())
    }

    @Test fun manualReturnCoordinatesWithStage3Prerequisites() {
        val releaseId = "11111111-1111-4111-8111-111111111111"
        val prereqPolicy = PublishedAgentPolicy(
            policyId = "p-1",
            version = 8L,
            publishedAt = "2026-12-03T00:00:00Z",
            rules = mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                    "prerequisites" to listOf(
                        mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to releaseId),
                    ),
                ),
            ),
            kioskPrerequisites = listOf(
                KioskPrerequisiteRelease(
                    releaseId = releaseId,
                    forType = "package",
                    packageName = "com.sli.qc",
                    category = "",
                    versionCode = 10L,
                    sha256 = "a".repeat(64),
                    sizeBytes = 1024L,
                    signingCertSha256 = "b".repeat(64),
                    minSdk = 26,
                    url = "/v1/agent/apps/$releaseId/apk",
                    approved = true,
                ),
            ),
        )

        // First activation waiting on prerequisite -> no safe launcher exists, so Return to Kiosk stays hidden/refused.
        store.savePolicy(prereqPolicy)
        assertFalse(applier.hasActiveMultiAppKiosk())
        val refused = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.FAILED, refused.state)
        assertEquals(AndroidPolicyApplier.REASON_KIOSK_NOT_ACTIVE, refused.reason)

        // Upgrade from active LAUNCHER kiosk while paused -> Return to Kiosk restores lastSafeKiosk.
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        val initialRule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category("camera")),
            hasItems = true,
        )
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(initialRule)).first { it.rule == "kiosk" }.state)
        val pausedUntil = System.currentTimeMillis() + 60_000L
        store.setKioskPausedUntil(pausedUntil)
        applier.releaseKioskForPause()
        store.savePolicy(prereqPolicy)
        assertTrue(applier.hasActiveMultiAppKiosk())

        val restored = applier.returnToKioskFromStatus()
        assertEquals(RuleApplyState.APPLIED, restored.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(kioskComp, resolvedHome())
    }

    @Test fun resumeKioskFromCommandHandlesNoPolicyLauncherSelfPinAndThrottle() {
        val throttle = id.cendoryx.agent.core.ExitPinThrottle(failures = 3, lockedUntilMs = System.currentTimeMillis() + 300_000L)
        store.setExitPinThrottle(throttle)
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)

        // 1. No kiosk policy -> clears pause and returns FAILED ("kiosk policy is not active"), throttle untouched.
        val noPolicy = applier.resumeKioskFromCommand()
        assertEquals(RuleApplyState.FAILED, noPolicy.state)
        assertEquals("kiosk policy is not active", noPolicy.reason)
        assertEquals(0L, store.kioskPausedUntil())
        assertEquals(3, store.exitPinThrottle().failures)

        // 2. LAUNCHER kiosk paused -> resumes launcher kiosk and preserves exitPinThrottle.
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "p-launcher",
                version = 10L,
                publishedAt = "2026-12-03T00:00:00Z",
                rules = mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "camera")))),
            ),
        )
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        applier.releaseKioskForPause()
        val resumedLauncher = applier.resumeKioskFromCommand()
        assertEquals(RuleApplyState.APPLIED, resumedLauncher.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertEquals(3, store.exitPinThrottle().failures)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(kioskComp, resolvedHome())

        // 3. SELF_PIN (agent self-pin) paused -> resumes lock task packages & launches StatusActivity.
        store.savePolicy(
            PublishedAgentPolicy(
                policyId = "p-selfpin",
                version = 11L,
                publishedAt = "2026-12-03T00:00:00Z",
                rules = mapOf("kiosk" to mapOf("allowlist" to listOf(app.packageName))),
            ),
        )
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        val resumedSelfPin = applier.resumeKioskFromCommand()
        assertEquals(RuleApplyState.APPLIED, resumedSelfPin.state)
        assertEquals(0L, store.kioskPausedUntil())
        assertEquals(3, store.exitPinThrottle().failures)
        assertTrue(dpm.isLockTaskPermitted(app.packageName))
        val launched = shadowOf(app).nextStartedActivity
        assertNotNull(launched)
        assertEquals(id.cendoryx.agent.ui.StatusActivity::class.java.name, launched.component?.className)
        assertTrue((launched.flags and Intent.FLAG_ACTIVITY_NEW_TASK) != 0)
    }

    @Test fun resumeKioskFromCommandRequiresDeviceOwner() {
        shadowOf(dpm).setDeviceOwner(null)
        val outcome = applier.resumeKioskFromCommand()
        assertEquals(RuleApplyState.FAILED, outcome.state)
        assertEquals("device owner required", outcome.reason)
    }

    @Test fun kioskPauseClearsOnNaturalExpiryAndNeverReopensWhenClockMovesBackward() {
        val t0 = 1_765_000_000_000L
        val e0 = 50_000L
        val pauseMs = id.cendoryx.agent.ui.KioskExitGesture.PAUSE_MS
        store.setKioskPausedUntil(t0 + pauseMs, nowMs = t0, elapsedNowMs = e0)

        // Mid-pause reports remaining duration.
        assertEquals(pauseMs - 300_000L, store.kioskPauseRemainingMs(nowMs = t0 + 300_000L, elapsedNowMs = e0 + 300_000L))
        assertTrue(store.isKioskPaused(nowMs = t0 + 300_000L, elapsedNowMs = e0 + 300_000L))

        // Natural expiry zeroes persisted kioskPausedUntil so a subsequent backward clock jump cannot reopen it.
        assertEquals(0L, store.kioskPauseRemainingMs(nowMs = t0 + pauseMs + 1_000L, elapsedNowMs = e0 + pauseMs + 1_000L))
        assertEquals(0L, store.kioskPausedUntil())
        assertFalse(store.isKioskPaused(nowMs = t0 + 60_000L, elapsedNowMs = e0 + pauseMs + 2_000L))

        // Backward clock jump without an intermediate check (elapsed passed) still keeps pause closed and zeroes state.
        store.setKioskPausedUntil(t0 + pauseMs, nowMs = t0, elapsedNowMs = e0)
        assertEquals(0L, store.kioskPauseRemainingMs(nowMs = t0 + 60_000L, elapsedNowMs = e0 + pauseMs + 1_000L))
        assertEquals(0L, store.kioskPausedUntil())

        // Backward clock jump before pausedAt (e.g. NTP correcting a future-skewed clock) zeroes pause and re-locks kiosk.
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        val rule = KioskRule(emptyList(), items = listOf(KioskItem.Category("camera")), hasItems = true)
        val futureClock = System.currentTimeMillis() + 86_400_000L
        store.setKioskPausedUntil(futureClock + pauseMs, nowMs = futureClock, elapsedNowMs = android.os.SystemClock.elapsedRealtime())
        assertFalse(id.cendoryx.agent.ui.KioskExitGesture.paused(store))
        assertEquals(0L, store.kioskPausedUntil())
        val applied = applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }
        assertEquals(RuleApplyState.APPLIED, applied.state)
        assertTrue(dpm.isLockTaskPermitted("com.vendor.cam"))
        assertEquals(kioskComp, resolvedHome())
        assertEquals(0L, AgentSync.heartbeatFacts(app).kioskPauseRemainingMs)

        // Active pause is reflected as positive remaining ms in AgentSync.heartbeatFacts.
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        val remaining = requireNotNull(AgentSync.heartbeatFacts(app).kioskPauseRemainingMs)
        assertTrue("expected positive remaining ms, got $remaining", remaining in 1L..60_000L)
    }

    @Test fun kioskSetsAndClearsDisallowSystemErrorDialogsWithoutClobberingExistingRule() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        val rule = KioskRule(emptyList(), items = listOf(KioskItem.Category("camera")), hasItems = true)
        val key = android.os.UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS
        val um = app.getSystemService(android.os.UserManager::class.java)

        // Case A: kiosk owns the restriction -> added on apply, cleared on pause/revoke/empty policy.
        assertFalse(um.hasUserRestriction(key))
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }.state)
        assertTrue("kiosk must set DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))

        applier.releaseKioskForPause()
        assertFalse("pause must clear kiosk-owned DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))

        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }.state)
        assertTrue(um.hasUserRestriction(key))

        applier.applyAll(listOf(KioskRule(emptyList())))
        assertFalse("revoking kiosk (NONE) must clear kiosk-owned DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))

        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }.state)
        assertTrue(um.hasUserRestriction(key))

        applier.applyAll(emptyList())
        assertFalse("empty policy must clear kiosk-owned DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))

        // Case B: another rule/admin already set the restriction -> kiosk must NOT clear it on pause/revoke/empty.
        dpm.addUserRestriction(admin, key)
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(rule)).first { it.rule == "kiosk" }.state)
        assertTrue(um.hasUserRestriction(key))
        applier.releaseKioskForPause()
        assertTrue("pause must preserve pre-existing DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))
        applier.applyAll(emptyList())
        assertTrue("empty policy must preserve pre-existing DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))
    }

    @Test fun errorDialogOwnershipFlagCommitsBeforeAddAndClearsAfterRemoveIncludingSelfPinPause() {
        installLaunchableApp("com.vendor.cam", "Vendor Camera", IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE), system = true)
        installLaunchableApp("com.google.android.permissioncontroller", "Perm Controller", system = true)
        val um = app.getSystemService(android.os.UserManager::class.java)
        val key = android.os.UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS
        val prefs = app.getSharedPreferences("cendoryx_agent", android.content.Context.MODE_PRIVATE)
        val events = mutableListOf<Pair<Boolean, Boolean>>() // (newFlag, restrictionActiveAtCommitTime)
        val listener = android.content.SharedPreferences.OnSharedPreferenceChangeListener { sp, changed ->
            if (changed == AgentStore.KEY_KIOSK_OWNS_ERROR_DIALOGS) {
                events.add(sp.getBoolean(changed, false) to um.hasUserRestriction(key))
            }
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        try {
            val launcherRule = KioskRule(emptyList(), items = listOf(KioskItem.Category("camera")), hasItems = true)
            assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(launcherRule)).first { it.rule == "kiosk" }.state)
            applier.releaseKioskForPause()

            // Flag=true MUST commit while restriction is still false; flag=false MUST commit after restriction is already false.
            assertEquals(listOf(true to false, false to false), events)
        } finally {
            prefs.unregisterOnSharedPreferenceChangeListener(listener)
        }

        // SELF_PIN must also release DISALLOW_SYSTEM_ERROR_DIALOGS during a PIN pause sync.
        val selfPinRule = KioskRule(listOf(app.packageName))
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(selfPinRule)).first { it.rule == "kiosk" }.state)
        assertTrue(um.hasUserRestriction(key))
        store.setKioskPausedUntil(System.currentTimeMillis() + 60_000L)
        assertEquals(RuleApplyState.APPLIED, applier.applyAll(listOf(selfPinRule)).first { it.rule == "kiosk" }.state)
        assertFalse("SELF_PIN pause must clear DISALLOW_SYSTEM_ERROR_DIALOGS", um.hasUserRestriction(key))
    }

    private fun resolvedHome(): ComponentName? =
        app.packageManager.resolveActivity(
            Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME),
            PackageManager.MATCH_DEFAULT_ONLY,
        )?.activityInfo?.let { ComponentName(it.packageName, it.name) }
}
