package id.cendoryx.agent.sync

import android.app.ActivityManager
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.os.Build
import android.os.UserManager
import id.cendoryx.agent.core.AppBlockPlan
import id.cendoryx.agent.core.AppsRule
import id.cendoryx.agent.core.AutoTimeRule
import id.cendoryx.agent.core.BluetoothRule
import id.cendoryx.agent.core.CameraRule
import id.cendoryx.agent.core.DeveloperOptionsRule
import id.cendoryx.agent.core.FactoryResetRule
import id.cendoryx.agent.core.InstallRule
import id.cendoryx.agent.core.KioskDecision
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskPlan
import id.cendoryx.agent.core.KioskPrerequisitePlanner
import id.cendoryx.agent.core.KioskPrerequisiteRelease
import id.cendoryx.agent.core.KioskResolver
import id.cendoryx.agent.core.KioskSingleAppGuard
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.LastSafeKioskPlan
import id.cendoryx.agent.core.LocationRule
import id.cendoryx.agent.core.OemConfigRule
import id.cendoryx.agent.core.ManagedConfig
import id.cendoryx.agent.core.ManagedConfigRule
import id.cendoryx.agent.core.ParsedRules
import id.cendoryx.agent.core.PasswordRule
import id.cendoryx.agent.core.PolicyRule
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.core.PolicyApplier
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.ResolvedKioskPlan
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.RuleOutcome
import id.cendoryx.agent.core.ScreenCaptureRule
import id.cendoryx.agent.core.StatusBarRule
import id.cendoryx.agent.core.UsbRule
import id.cendoryx.agent.core.WebFilterRule
import id.cendoryx.agent.ui.KioskLauncherActivity
import id.cendoryx.agent.core.outcome

/**
 * Enforces one parsed policy as Device Owner (ADR 0041). Every call is idempotent: the
 * same rule applied twice leaves the device in the same state, so a re-applied version is
 * harmless. A rule that a newer policy no longer carries is reset to the platform default
 * here, so a weaker policy can take effect instead of the old restriction sticking.
 *
 * Outcomes are per rule and always terminal: a platform refusal becomes FAILED with the
 * exception class as the reason (never its message — it could carry anything). Rules this
 * agent cannot parse never reach here; they are reported unsupported by the loop.
 */
class AndroidPolicyApplier(
    private val context: Context,
    private val admin: ComponentName,
    private val store: id.cendoryx.agent.store.AgentStore,
) : PolicyApplier {

    override fun applyAll(rules: List<PolicyRule>): List<RuleOutcome> =
        applyAll(rules, emptySet(), store.policyVersionSeen() ?: 0L, store.policyKioskPrerequisites())

    override fun applyAll(parsed: ParsedRules): List<RuleOutcome> =
        applyAll(
            parsed.rules,
            parsed.unsupported.mapTo(HashSet()) { it.rule },
            store.policyVersionSeen() ?: 0L,
            store.policyKioskPrerequisites(),
        )

    override fun applyAll(policy: PublishedAgentPolicy, parsed: ParsedRules): List<RuleOutcome> =
        applyAll(
            parsed.rules,
            parsed.unsupported.mapTo(HashSet()) { it.rule },
            policy.version,
            policy.kioskPrerequisites,
        )

    private fun applyAll(
        rules: List<PolicyRule>,
        unsupportedRules: Set<String>,
        policyVersion: Long,
        hydratedPrerequisites: List<KioskPrerequisiteRelease>,
    ): List<RuleOutcome> = synchronized(policyLock) {
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
            ?: return@synchronized rules.map { it.outcome(RuleApplyState.FAILED, REASON_DPM_UNAVAILABLE) }
        if (!dpm.isDeviceOwnerApp(context.packageName)) {
            return@synchronized rules.map { it.outcome(RuleApplyState.FAILED, REASON_DEVICE_OWNER_REQUIRED) }
        }
        // Keep Cendoryx accessible even when an OEM or prior configuration restricted services.
        runCatching {
            val permitted = dpm.getPermittedAccessibilityServices(admin)
            if (permitted == null) {
                dpm.setPermittedAccessibilityServices(admin, null)
            } else if (context.packageName !in permitted) {
                dpm.setPermittedAccessibilityServices(admin, permitted + context.packageName)
            }
        }
        // Android 11+ (Task 25): block user/OEM Settings from force-stopping or wiping Cendoryx data.
        if (android.os.Build.VERSION.SDK_INT >= 30) {
            runCatching {
                dpm.setUserControlDisabledPackages(admin, listOf(context.packageName))
            }
        }
        val outcomes = ArrayList<RuleOutcome>(rules.size)
        var appsSeen = false
        var autoTimeSeen = false
        var bluetoothSeen = false
        var cameraSeen = false
        var developerOptionsSeen = false
        var factoryResetSeen = false
        var installSeen = false
        var kioskSeen = false
        var locationSeen = false
        var oemConfigSeen = false
        val managed = rules.filterIsInstance<ManagedConfigRule>().singleOrNull()
        val legacy = rules.filterIsInstance<OemConfigRule>().singleOrNull()
        // Never clear a package that the other rule owns in this revision.
        if (managed == null && store.managedConfigPackage() != null) {
            outcomes.add(guard("managed_config") {
                val previous = store.managedConfigPackage() ?: return@guard
                if (previous != legacy?.packageName) dpm.setApplicationRestrictions(admin, previous, null)
                store.setManagedConfigPackage(null)
            })
        }
        var passwordSeen = false
        var screenCaptureSeen = false
        var statusBarSeen = false
        var usbSeen = false
        var webFilterSeen = false
        val blockedPackages = rules.filterIsInstance<AppsRule>().firstOrNull()?.blocked?.toSet() ?: emptySet()
        for (rule in rules) {
            when (rule) {
                is AppsRule -> { appsSeen = true; outcomes.add(applyApps(dpm, rule.blocked, rule.name)) }
                is AutoTimeRule -> { autoTimeSeen = true; outcomes.add(applyAutoTime(dpm, rule)) }
                is BluetoothRule -> { bluetoothSeen = true; outcomes.add(applyBluetooth(dpm, rule)) }
                is CameraRule -> { cameraSeen = true; outcomes.add(applyCamera(dpm, rule)) }
                is DeveloperOptionsRule -> { developerOptionsSeen = true; outcomes.add(applyDeveloperOptions(dpm, rule)) }
                is FactoryResetRule -> { factoryResetSeen = true; outcomes.add(applyFactoryReset(dpm, rule)) }
                is InstallRule -> { installSeen = true; outcomes.add(applyInstall(dpm, rule)) }
                is KioskRule -> {
                    kioskSeen = true
                    outcomes.add(applyKiosk(dpm, rule, blockedPackages, policyVersion, hydratedPrerequisites))
                }
                is LocationRule -> { locationSeen = true; outcomes.add(applyLocation(dpm, rule)) }
                is OemConfigRule -> { oemConfigSeen = true; outcomes.add(applyOemConfig(dpm, rule)) }
                is ManagedConfigRule -> outcomes.add(guard(rule.name) {
                    require(rule.packageName != legacy?.packageName) { "conflicting configuration rules" }
                    val fields = AndroidManagedConfig.fields(context, rule.packageName) ?: error("manifest schema unavailable")
                    require(ManagedConfig.revision(fields) == rule.revision) { "manifest schema changed" }
                    val desired = AndroidManagedConfig.bundle(fields, rule.restrictions)
                    val previous = store.managedConfigPackage()
                    if (previous != null && previous != rule.packageName && previous != legacy?.packageName) {
                        dpm.setApplicationRestrictions(admin, previous, null)
                    }
                    store.setManagedConfigPackage(rule.packageName)
                    dpm.setApplicationRestrictions(admin, rule.packageName, desired)
                    check(AndroidManagedConfig.same(desired, dpm.getApplicationRestrictions(admin, rule.packageName) ?: android.os.Bundle())) {
                        "Android restrictions readback differs"
                    }
                })
                is PasswordRule -> { passwordSeen = true; outcomes.add(applyPassword(dpm, rule)) }
                is ScreenCaptureRule -> { screenCaptureSeen = true; outcomes.add(applyScreenCapture(dpm, rule)) }
                is StatusBarRule -> { statusBarSeen = true; outcomes.add(applyStatusBar(dpm, rule)) }
                is UsbRule -> { usbSeen = true; outcomes.add(applyUsb(dpm, rule)) }
                is WebFilterRule -> { webFilterSeen = true; outcomes.add(applyWebFilter(dpm, rule)) }
            }
        }
        // Categories the new policy dropped go back to the platform default.
        if (!appsSeen) outcomes.add(applyApps(dpm, emptyList(), PolicyApps))
        if (!autoTimeSeen) outcomes.add(clearAutoTime(dpm))
        if (!bluetoothSeen) outcomes.add(clearBluetooth(dpm))
        if (!cameraSeen) outcomes.add(clearCamera(dpm))
        if (!developerOptionsSeen) outcomes.add(clearDeveloperOptions(dpm))
        if (!factoryResetSeen) outcomes.add(clearFactoryReset(dpm))
        if (!installSeen) outcomes.add(clearInstall(dpm))
        if (!kioskSeen) {
            if (PolicyKiosk in unsupportedRules) {
                // Key "kiosk" was present in the policy but failed to parse: preserve lastSafeKiosk
                // and lock task; SyncEngine emits the single UNSUPPORTED outcome for "kiosk".
                if (!store.isKioskPaused()) {
                    store.lastSafeKiosk()?.let { safe ->
                        runCatching { applyKioskState(dpm, safe.mode, safe.lockTaskPackages) }
                    }
                }
            } else {
                store.clearLastSafeKiosk()
                outcomes.add(clearKiosk(dpm))
            }
        }
        if (!locationSeen) outcomes.add(clearLocation(dpm))
        if (!oemConfigSeen) {
            if (managed != null && store.oemConfigPackage() == managed.packageName) {
                if (outcomes.any { it.rule == managed.name && it.state == RuleApplyState.APPLIED }) store.setOemConfigPackage(null)
            } else outcomes.add(clearOemConfig(dpm))
        }
        if (!passwordSeen) outcomes.add(clearPassword(dpm))
        if (!screenCaptureSeen) outcomes.add(clearScreenCapture(dpm))
        if (!statusBarSeen) outcomes.add(clearStatusBar(dpm))
        if (!usbSeen) outcomes.add(clearUsb(dpm))
        if (!webFilterSeen) {
            val cleared = guard(id.cendoryx.agent.core.PolicyRuleNames.WEB_FILTER) { clearWebFilter(dpm) }
            if (cleared.state == RuleApplyState.FAILED) outcomes.add(cleared)
        }
        outcomes
    }

    /**
     * App blocklist: suspend the listed packages and release the ones a previous apply
     * suspended but the policy no longer lists. Suspension keeps the app installed; its icon
     * greys out and opening it shows the platform's "blocked by your admin" notice, which is
     * the blocked-app screen (design-system §12 #18) without a custom activity. Packages that
     * are not installed yet cannot be suspended now; the periodic re-assert covers them once
     * they are. The agent and the platform itself are never suspended.
     */
    private fun applyApps(dpm: DevicePolicyManager, wanted: List<String>, name: String): RuleOutcome {
        val plan = AppBlockPlan.of(store.suspendedPackages(), wanted, context.packageName)
        return try {
            if (plan.release.isNotEmpty()) {
                dpm.setPackagesSuspended(admin, plan.release.toTypedArray(), false)
            }
            val notSuspended = if (plan.suspend.isEmpty()) emptyList()
            else dpm.setPackagesSuspended(admin, plan.suspend.toTypedArray(), true).toList()
            val installedFailures = notSuspended.filter(::isInstalled)
            store.setSuspendedPackages(plan.suspend.filter { it !in notSuspended }.toSet())
            when {
                plan.refused.isNotEmpty() ->
                    RuleOutcome(name, RuleApplyState.FAILED, "refused to block " + plan.refused.joinToString())
                installedFailures.isNotEmpty() ->
                    RuleOutcome(name, RuleApplyState.FAILED, "platform refused " + installedFailures.joinToString())
                else -> RuleOutcome(name, RuleApplyState.APPLIED, null)
            }
        } catch (e: SecurityException) {
            RuleOutcome(name, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
        } catch (e: RuntimeException) {
            RuleOutcome(name, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
        }
    }

    private fun isInstalled(pkg: String): Boolean = try {
        context.packageManager.getPackageInfo(pkg, 0)
        true
    } catch (_: Exception) {
        false
    }

    private fun applyCamera(dpm: DevicePolicyManager, rule: CameraRule): RuleOutcome = guard(rule.name) {
        dpm.setCameraDisabled(admin, rule.disabled)
    }

    private fun clearCamera(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyCamera) {
        dpm.setCameraDisabled(admin, false)
    }

    private fun applyInstall(dpm: DevicePolicyManager, rule: InstallRule): RuleOutcome = guard(rule.name) {
        if (rule.unknownSourcesBlocked) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES)
        } else {
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES)
        }
    }

    private fun clearInstall(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyInstall) {
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES)
    }

    // ADR 0048: the restriction rules below each own a fixed set of UserManager restrictions
    // or one DPM switch. Adding is idempotent, clearing is idempotent, and a category the
    // policy dropped is cleared wholesale by the matching clear* function.

    private fun applyUsb(dpm: DevicePolicyManager, rule: UsbRule): RuleOutcome = guard(rule.name) {
        if (rule.blocked) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_USB_FILE_TRANSFER)
            dpm.addUserRestriction(admin, UserManager.DISALLOW_MOUNT_PHYSICAL_MEDIA)
        } else {
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_USB_FILE_TRANSFER)
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_MOUNT_PHYSICAL_MEDIA)
        }
    }

    private fun clearUsb(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyUsb) {
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_USB_FILE_TRANSFER)
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_MOUNT_PHYSICAL_MEDIA)
    }

    private fun applyBluetooth(dpm: DevicePolicyManager, rule: BluetoothRule): RuleOutcome = guard(rule.name) {
        if (rule.blocked) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH)
            dpm.addUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH_SHARING)
            dpm.addUserRestriction(admin, UserManager.DISALLOW_CONFIG_BLUETOOTH)
        } else {
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH)
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH_SHARING)
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_CONFIG_BLUETOOTH)
        }
    }

    private fun clearBluetooth(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyBluetooth) {
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH)
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_BLUETOOTH_SHARING)
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_CONFIG_BLUETOOTH)
    }

    private fun applyDeveloperOptions(dpm: DevicePolicyManager, rule: DeveloperOptionsRule): RuleOutcome = guard(rule.name) {
        if (rule.blocked) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_DEBUGGING_FEATURES)
            dpm.addUserRestriction(admin, UserManager.DISALLOW_SAFE_BOOT)
        } else {
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_DEBUGGING_FEATURES)
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_SAFE_BOOT)
        }
    }

    private fun clearDeveloperOptions(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyDeveloperOptions) {
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_DEBUGGING_FEATURES)
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_SAFE_BOOT)
    }

    private fun applyFactoryReset(dpm: DevicePolicyManager, rule: FactoryResetRule): RuleOutcome = guard(rule.name) {
        if (rule.blocked) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_FACTORY_RESET)
        } else {
            dpm.clearUserRestriction(admin, UserManager.DISALLOW_FACTORY_RESET)
        }
    }

    private fun clearFactoryReset(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyFactoryReset) {
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_FACTORY_RESET)
    }

    /**
     * The platform can refuse a status-bar lock (a keyguard password blocks it by design);
     * the boolean return is the only honest signal, so `false` is FAILED, never APPLIED.
     */
    private fun applyStatusBar(dpm: DevicePolicyManager, rule: StatusBarRule): RuleOutcome = try {
        if (dpm.setStatusBarDisabled(admin, rule.disabled)) {
            RuleOutcome(rule.name, RuleApplyState.APPLIED, null)
        } else {
            RuleOutcome(rule.name, RuleApplyState.FAILED, "rejected: platform refused the status bar lock")
        }
    } catch (e: SecurityException) {
        RuleOutcome(rule.name, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalStateException) {
        RuleOutcome(rule.name, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalArgumentException) {
        RuleOutcome(rule.name, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    }

    private fun clearStatusBar(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyStatusBar) {
        dpm.setStatusBarDisabled(admin, false)
    }

    /**
     * `setScreenCaptureDisabled` is a Device Owner API since API 21, so it applies on every
     * supported level (minSdk 26). ADR 0048 originally gated it to API 34 by mistake.
     */
    private fun applyScreenCapture(dpm: DevicePolicyManager, rule: ScreenCaptureRule): RuleOutcome =
        guard(rule.name) { dpm.setScreenCaptureDisabled(admin, rule.blocked) }

    private fun clearScreenCapture(dpm: DevicePolicyManager): RuleOutcome =
        guard(PolicyScreenCapture) { dpm.setScreenCaptureDisabled(admin, false) }

    private fun applyAutoTime(dpm: DevicePolicyManager, rule: AutoTimeRule): RuleOutcome = guard(rule.name) {
        dpm.setAutoTimeRequired(admin, rule.required)
    }

    private fun clearAutoTime(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyAutoTime) {
        dpm.setAutoTimeRequired(admin, false)
    }

    /**
     * Resolves kiosk items (or legacy allowlist) deterministically, injects minimal
     * non-tile companion packages into setLockTaskPackages, and preserves any previously
     * active last-known-safe kiosk state on resolution failure instead of dropping lock task.
     */
    private fun applyKiosk(
        dpm: DevicePolicyManager,
        rule: KioskRule,
        blockedPackages: Set<String>,
        policyVersion: Long = store.policyVersionSeen() ?: 0L,
        hydratedPrerequisites: List<KioskPrerequisiteRelease> = store.policyKioskPrerequisites(),
        forceLauncherLaunch: Boolean = false,
    ): RuleOutcome {
        val installed = KioskCategoryMatcher.collect(context)
        val manufacturer = Build.MANUFACTURER ?: ""
        val model = Build.MODEL ?: ""
        val plan = KioskResolver.resolve(
            rule = rule,
            blockedPackages = blockedPackages,
            manufacturer = manufacturer,
            model = model,
            installedApps = installed,
            agentPackage = context.packageName,
            installedPackages = installed.mapTo(HashSet()) { it.packageName },
        )
        if (plan.decision.mode == KioskMode.FAILED) {
            val existingSafe = store.lastSafeKiosk()
            if (existingSafe != null) {
                // Preserve the last known safe kiosk state on resolution failure or prerequisite
                // wait/failure during upgrade (do NOT call clearLastSafeKiosk). Once an exit-PIN
                // pause has expired, re-apply lastSafeKiosk so the device cannot stay open.
                if (!store.isKioskPaused()) {
                    runCatching { applyKioskState(dpm, existingSafe.mode, existingSafe.lockTaskPackages, forceLauncherLaunch) }
                }
            } else if (rule.prerequisites.isNotEmpty()) {
                // First activation with prerequisites: keep kiosk inactive (empty lockTaskPackages
                // and disabled launcher HOME) until all prerequisites are installed and verified.
                runCatching { clearKioskState(dpm) }
            }
            if (rule.prerequisites.isNotEmpty()) {
                return when (
                    val prereqOutcome = KioskPrerequisitePlanner.plan(
                        rule = rule,
                        blockedPackages = blockedPackages,
                        manufacturer = manufacturer,
                        model = model,
                        installedApps = installed,
                        agentPackage = context.packageName,
                        hydratedPrerequisites = hydratedPrerequisites,
                        attemptState = { releaseId -> store.prereqAttemptState(policyVersion, releaseId) },
                    )
                ) {
                    is KioskPrerequisitePlanner.Outcome.Waiting ->
                        rule.outcome(RuleApplyState.WAITING, prereqOutcome.reason)
                    is KioskPrerequisitePlanner.Outcome.Failed ->
                        rule.outcome(RuleApplyState.FAILED, prereqOutcome.reason)
                    is KioskPrerequisitePlanner.Outcome.Satisfied ->
                        rule.outcome(RuleApplyState.FAILED, plan.decision.reason)
                }
            }
            return rule.outcome(RuleApplyState.FAILED, plan.decision.reason)
        }
        if (plan.decision.mode == KioskMode.NONE) {
            store.clearLastSafeKiosk()
            store.clearSingleAppGuardState()
            return clearKiosk(dpm)
        }
        // Admin PIN exit (ADR 0055): stay released for the whole pause, including the sync the
        // exit event triggers; the first sync after the pause re-claims HOME and lock task.
        if (store.isKioskPaused()) {
            store.saveLastSafeKiosk(LastSafeKioskPlan.from(plan, rule))
            return clearKiosk(dpm)
        }

        val autoPkg = plan.autoLaunchPackage
        if (autoPkg != null) {
            val launch = try { context.packageManager.getLaunchIntentForPackage(autoPkg) } catch (_: Exception) { null }
            if (launch == null) {
                return rule.outcome(RuleApplyState.FAILED, "target $autoPkg is not launchable")
            }
            val guardState = store.singleAppGuardState()
            if (KioskSingleAppGuard.isCrashingOrInBackoff(guardState, autoPkg, System.currentTimeMillis())) {
                val lockOutcome = guard(rule.name) {
                    applyKioskState(dpm, plan.decision.mode, plan.lockTaskPackages, forceLauncherLaunch = false)
                }
                if (lockOutcome.state != RuleApplyState.APPLIED) {
                    return lockOutcome
                }
                store.saveLastSafeKiosk(LastSafeKioskPlan.from(plan, rule))
                return rule.outcome(RuleApplyState.FAILED, REASON_KIOSK_APP_CRASHING)
            }
        }

        val outcome = guard(rule.name) {
            applyKioskState(dpm, plan.decision.mode, plan.lockTaskPackages, forceLauncherLaunch)
        }
        if (outcome.state == RuleApplyState.APPLIED) {
            store.saveLastSafeKiosk(LastSafeKioskPlan.from(plan, rule))
        }
        return outcome
    }

    private fun applyKioskState(
        dpm: DevicePolicyManager,
        mode: KioskMode,
        lockTaskPackages: List<String>,
        forceLauncherLaunch: Boolean = false,
    ) {
        val addedErrorDialogBlock = ensureKioskErrorDialogRestriction(dpm)
        if (mode != KioskMode.LAUNCHER) clearLauncherHome(dpm)
        try {
            dpm.setLockTaskPackages(admin, lockTaskPackages.toTypedArray())
            if (mode == KioskMode.LAUNCHER) {
                setLauncherHome(dpm, forceLauncherLaunch)
            }
        } catch (e: RuntimeException) {
            // Roll back lockTaskPackages, launcher HOME (unless fallback was LAUNCHER), and newly added error-dialog block so DPM never drifts from lastSafeKiosk.
            val fallback = store.lastSafeKiosk()
            if (mode == KioskMode.LAUNCHER) {
                if (fallback == null || fallback.mode != KioskMode.LAUNCHER) {
                    runCatching { clearLauncherHome(dpm) }
                }
                runCatching {
                    dpm.setLockTaskPackages(admin, fallback?.lockTaskPackages?.toTypedArray() ?: emptyArray())
                }
            }
            if (addedErrorDialogBlock && fallback == null) {
                runCatching { clearKioskErrorDialogRestriction(dpm) }
            }
            throw e
        }
    }

    private fun ensureKioskErrorDialogRestriction(dpm: DevicePolicyManager): Boolean {
        // API 28+ only: API 26-27 has no public non-privileged DO API to suppress crash dialogs
        // or detect another app's crash while the dialog sits in front of the launcher.
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return false
        if (store.kioskOwnsErrorDialogRestriction()) {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS)
            return false
        }
        val alreadySet = runCatching {
            dpm.getUserRestrictions(admin).getBoolean(UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS, false)
        }.getOrDefault(false) || runCatching {
            context.getSystemService(UserManager::class.java)
                ?.hasUserRestriction(UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS) == true
        }.getOrDefault(false)
        if (alreadySet) return false
        // Persist ownership to disk (commit) BEFORE adding the restriction so a process death
        // between the two cannot leave an orphaned restriction behind.
        store.setKioskOwnsErrorDialogRestriction(true)
        try {
            dpm.addUserRestriction(admin, UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS)
        } catch (e: RuntimeException) {
            store.setKioskOwnsErrorDialogRestriction(false)
            throw e
        }
        return true
    }

    private fun clearKioskErrorDialogRestriction(dpm: DevicePolicyManager) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return
        if (!store.kioskOwnsErrorDialogRestriction()) return
        dpm.clearUserRestriction(admin, UserManager.DISALLOW_SYSTEM_ERROR_DIALOGS)
        store.setKioskOwnsErrorDialogRestriction(false)
    }

    private fun clearKiosk(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyKiosk) {
        clearKioskState(dpm)
    }

    private sealed class MultiAppKioskTarget {
        data class Resolved(
            val rule: KioskRule,
            val plan: ResolvedKioskPlan,
            val blockedPackages: Set<String>,
        ) : MultiAppKioskTarget()

        data class Fallback(val safePlan: LastSafeKioskPlan) : MultiAppKioskTarget()
    }

    private fun resolveMultiAppKioskTarget(): MultiAppKioskTarget? {
        val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return null
        if (!dpm.isDeviceOwnerApp(context.packageName)) return null
        val rulesMap = id.cendoryx.agent.ui.KioskExitGesture.policyRulesMap(store)
        if (PolicyKiosk !in rulesMap) return null
        val parsed = PolicyRules.parse(rulesMap)
        val rule = parsed.rules.filterIsInstance<KioskRule>().firstOrNull()
        val blocked = parsed.rules.filterIsInstance<AppsRule>().firstOrNull()?.blocked?.toSet() ?: emptySet()
        if (rule == null) {
            val safe = store.lastSafeKiosk()?.takeIf { it.mode == KioskMode.LAUNCHER } ?: return null
            return MultiAppKioskTarget.Fallback(safe)
        }
        val installed = KioskCategoryMatcher.collect(context)
        val plan = KioskResolver.resolve(
            rule = rule,
            blockedPackages = blocked,
            manufacturer = Build.MANUFACTURER ?: "",
            model = Build.MODEL ?: "",
            installedApps = installed,
            agentPackage = context.packageName,
            installedPackages = installed.mapTo(HashSet()) { it.packageName },
        )
        return when (plan.decision.mode) {
            KioskMode.LAUNCHER -> MultiAppKioskTarget.Resolved(rule, plan, blocked)
            KioskMode.FAILED -> store.lastSafeKiosk()?.takeIf { it.mode == KioskMode.LAUNCHER }?.let {
                MultiAppKioskTarget.Fallback(it)
            }
            KioskMode.NONE, KioskMode.SELF_PIN -> null
        }
    }

    /**
     * Returns the active multi-app [KioskRule] only when this agent is Device Owner and the
     * stored policy plans [KioskMode.LAUNCHER] (excluding absent, removed, empty, or
     * single-app policies).
     */
    fun activeMultiAppKioskRule(): KioskRule? =
        (resolveMultiAppKioskTarget() as? MultiAppKioskTarget.Resolved)?.rule

    /**
     * True when this agent is Device Owner and either the stored kiosk policy resolves to
     * [KioskMode.LAUNCHER] or a resolution/parse failure preserves a [KioskMode.LAUNCHER]
     * last-known-safe kiosk plan.
     */
    fun hasActiveMultiAppKiosk(): Boolean = resolveMultiAppKioskTarget() != null

    /**
     * Re-enters multi-app kiosk through [applyKiosk] (or last-known-safe launcher state on
     * resolution/parse failure) after verifying eligibility inside [policyLock]. Clears an
     * active admin pause only on this explicit manual request; on any failure (including
     * uncaught [RuntimeException] from launching HOME), restores an unexpired pause and cleans
     * up partial kiosk state only when an active pause was restored or no safe kiosk
     * fallback exists (preserving PR #8 rollback when unpaused).
     */
    fun returnToKioskFromStatus(): RuleOutcome = synchronized(policyLock) {
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
            ?: return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_DPM_UNAVAILABLE)
        if (!dpm.isDeviceOwnerApp(context.packageName)) {
            return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_DEVICE_OWNER_REQUIRED)
        }
        val target = resolveMultiAppKioskTarget()
            ?: return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_KIOSK_NOT_ACTIVE)
        val am = context.getSystemService(ActivityManager::class.java)
        val wasAlreadyLockedInKiosk =
            resolvedHome() == launcher && am?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        val previousPause = store.kioskPausedUntil()
        store.setKioskPausedUntil(0L)
        val outcome = try {
            when (target) {
                is MultiAppKioskTarget.Resolved ->
                    applyKiosk(dpm, target.rule, target.blockedPackages, forceLauncherLaunch = true)
                is MultiAppKioskTarget.Fallback ->
                    guard(PolicyKiosk) {
                        applyKioskState(dpm, target.safePlan.mode, target.safePlan.lockTaskPackages, forceLauncherLaunch = true)
                    }
            }
        } catch (e: RuntimeException) {
            RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
        }
        if (outcome.state != RuleApplyState.APPLIED) {
            val restoredPause = previousPause > System.currentTimeMillis()
            if (restoredPause) {
                store.setKioskPausedUntil(previousPause)
            }
            val hasSafeKiosk = store.lastSafeKiosk() != null
            val latestRule = id.cendoryx.agent.ui.KioskExitGesture.kioskRule(store)
            val expectedRule = (target as? MultiAppKioskTarget.Resolved)?.rule
            if (!wasAlreadyLockedInKiosk && (restoredPause || !hasSafeKiosk) &&
                (latestRule == null || latestRule == expectedRule || target is MultiAppKioskTarget.Fallback)
            ) {
                runCatching { clearKioskState(dpm) }
            }
        }
        outcome
    }

    /**
     * Re-enters multi-app or single-app kiosk from a remote `resume_kiosk` command.
     * Clears `kioskPausedUntil` (never resetting `exitPinThrottle`), applies the active
     * launcher or self-pin kiosk state, and returns FAILED if no kiosk policy is active.
     */
    fun resumeKioskFromCommand(): RuleOutcome = synchronized(policyLock) {
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
            ?: return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_DPM_UNAVAILABLE)
        if (!dpm.isDeviceOwnerApp(context.packageName)) {
            return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_DEVICE_OWNER_REQUIRED)
        }
        val rulesMap = id.cendoryx.agent.ui.KioskExitGesture.policyRulesMap(store)
        if (PolicyKiosk !in rulesMap) {
            store.setKioskPausedUntil(0L)
            return@synchronized RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_ANY_KIOSK_NOT_ACTIVE)
        }
        val parsed = PolicyRules.parse(rulesMap)
        val rule = parsed.rules.filterIsInstance<KioskRule>().firstOrNull()
        val blocked = parsed.rules.filterIsInstance<AppsRule>().firstOrNull()?.blocked?.toSet() ?: emptySet()

        if (rule == null) {
            val safe = store.lastSafeKiosk()
            return@synchronized when (safe?.mode) {
                KioskMode.LAUNCHER -> returnToKioskFromStatus()
                KioskMode.SELF_PIN -> resumeSelfPin(dpm, safe.lockTaskPackages, safe.isAgentSelfPin, resolvedPlan = null, rule = null)
                else -> {
                    store.setKioskPausedUntil(0L)
                    RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_ANY_KIOSK_NOT_ACTIVE)
                }
            }
        }

        val installed = KioskCategoryMatcher.collect(context)
        val plan = KioskResolver.resolve(
            rule = rule,
            blockedPackages = blocked,
            manufacturer = Build.MANUFACTURER ?: "",
            model = Build.MODEL ?: "",
            installedApps = installed,
            agentPackage = context.packageName,
            installedPackages = installed.mapTo(HashSet()) { it.packageName },
        )
        when (plan.decision.mode) {
            KioskMode.LAUNCHER -> returnToKioskFromStatus()
            KioskMode.SELF_PIN -> resumeSelfPin(dpm, plan.lockTaskPackages, plan.isAgentSelfPin, plan, rule)
            KioskMode.FAILED -> {
                val safe = store.lastSafeKiosk()
                when (safe?.mode) {
                    KioskMode.LAUNCHER -> returnToKioskFromStatus()
                    KioskMode.SELF_PIN -> resumeSelfPin(dpm, safe.lockTaskPackages, safe.isAgentSelfPin, resolvedPlan = null, rule = null)
                    else -> {
                        store.setKioskPausedUntil(0L)
                        RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_ANY_KIOSK_NOT_ACTIVE)
                    }
                }
            }
            KioskMode.NONE -> {
                store.setKioskPausedUntil(0L)
                RuleOutcome(PolicyKiosk, RuleApplyState.FAILED, REASON_ANY_KIOSK_NOT_ACTIVE)
            }
        }
    }

    private fun resumeSelfPin(
        dpm: DevicePolicyManager,
        lockTaskPackages: List<String>,
        isAgentSelfPin: Boolean,
        resolvedPlan: ResolvedKioskPlan?,
        rule: KioskRule?,
    ): RuleOutcome {
        val previousPause = store.kioskPausedUntil()
        store.setKioskPausedUntil(0L)
        val outcome = guard(PolicyKiosk) {
            applyKioskState(dpm, KioskMode.SELF_PIN, lockTaskPackages)
        }
        if (outcome.state == RuleApplyState.APPLIED) {
            if (resolvedPlan != null && rule != null) {
                store.saveLastSafeKiosk(LastSafeKioskPlan.from(resolvedPlan, rule))
            }
            if (isAgentSelfPin) {
                runCatching {
                    context.startActivity(
                        Intent(context, id.cendoryx.agent.ui.StatusActivity::class.java)
                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP),
                    )
                }
            }
        } else if (previousPause > System.currentTimeMillis()) {
            store.setKioskPausedUntil(previousPause)
        }
        return outcome
    }

    /**
     * Admin PIN exit: stopLockTask() only releases the caller's task, while an allowlisted app
     * opened from the kiosk holds its own lock-task task. Emptying the packages releases every
     * task, and HOME goes back to the stock launcher until the pause ends.
     */
    fun releaseKioskForPause() {
        synchronized(policyLock) {
            val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return
            if (dpm.isDeviceOwnerApp(context.packageName)) clearKioskState(dpm)
        }
    }

    /** Emptying the allowlist releases any hold: the system exits lock task by itself. */
    private fun clearKioskState(dpm: DevicePolicyManager) {
        dpm.setLockTaskPackages(admin, arrayOf())
        clearLauncherHome(dpm)
        clearKioskErrorDialogRestriction(dpm)
    }

    private val launcher = ComponentName(context, KioskLauncherActivity::class.java)
    private val homeIntent get() = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME)

    private fun resolvedHome(): ComponentName? = context.packageManager
        .resolveActivity(homeIntent, PackageManager.MATCH_DEFAULT_ONLY)?.activityInfo?.let {
            ComponentName(it.packageName, it.name)
        }

    private fun setLauncherHome(dpm: DevicePolicyManager, forceLaunch: Boolean = false) {
        val alreadyHome = resolvedHome() == launcher
        setLauncherEnabled(true)
        if (!alreadyHome) {
            clearLegacyStockHome(dpm)
            dpm.addPersistentPreferredActivity(admin, homeFilter, launcher)
        }
        check(awaitPolicyState { resolvedHome() == launcher }) { "kiosk HOME did not resolve" }

        val am = context.getSystemService(ActivityManager::class.java)
        fun locked() = am?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        if (forceLaunch || !alreadyHome || !locked()) {
            context.startActivity(homeIntent.setComponent(launcher).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
        check(awaitPolicyState(::locked)) { throw KioskNotLockedException() }
    }

    private fun clearLauncherHome(dpm: DevicePolicyManager) {
        // Disabling the candidate also releases a stale Android HOME role/user default.
        dpm.clearPackagePersistentPreferredActivities(admin, context.packageName)
        setLauncherEnabled(false)
        clearLegacyStockHome(dpm)
    }

    private fun setLauncherEnabled(enabled: Boolean) {
        val pm = context.packageManager
        val state = if (enabled) PackageManager.COMPONENT_ENABLED_STATE_ENABLED else PackageManager.COMPONENT_ENABLED_STATE_DISABLED
        if (pm.getComponentEnabledSetting(launcher) != state) {
            pm.setComponentEnabledSetting(launcher, state, PackageManager.DONT_KILL_APP)
        }
    }

    private fun clearLegacyStockHome(dpm: DevicePolicyManager) {
        // Older agents (restoreSystemHome) pinned stock HOME as a second DO persistent preference
        // on every non-kiosk sync; Android then kept resolving HOME to it over the kiosk. This
        // only clears preferences this admin set, so every HOME candidate is safe to sweep.
        context.packageManager.queryIntentActivities(homeIntent, 0)
            .mapNotNull { it.activityInfo?.packageName }
            .filter { it != context.packageName }
            .distinct()
            .forEach { dpm.clearPackagePersistentPreferredActivities(admin, it) }
    }

    /** Wait only on the sync worker, and only while Android is settling an async apply. */
    private fun awaitPolicyState(ready: () -> Boolean): Boolean {
        val deadline = android.os.SystemClock.elapsedRealtime() + 3_000L
        while (!ready()) {
            if (android.os.Looper.myLooper() == android.os.Looper.getMainLooper() ||
                android.os.SystemClock.elapsedRealtime() >= deadline) return false
            try {
                Thread.sleep(50L)
            } catch (_: InterruptedException) {
                Thread.currentThread().interrupt()
                return false
            }
        }
        return true
    }

    /**
     * Location collection is opt-in per policy (T10): "on" has the Device Owner grant the
     * agent its own fine-location permission; "off"/absent revokes it. A platform that
     * refuses the grant reports FAILED — collection never silently runs ungated.
     */
    private fun applyLocation(dpm: DevicePolicyManager, rule: LocationRule): RuleOutcome = guard(rule.name) {
        val state = if (rule.on) DevicePolicyManager.PERMISSION_GRANT_STATE_GRANTED
        else DevicePolicyManager.PERMISSION_GRANT_STATE_DENIED
        if (!dpm.setPermissionGrantState(admin, context.packageName,
                android.Manifest.permission.ACCESS_FINE_LOCATION, state)) {
            throw IllegalStateException("location grant refused")
        }
        // The heartbeat's fix runs from a background WorkManager pass. Without the
        // background grant Android answers the app op as "foreground" and every provider
        // request is silently denied — the agent saw "no fix" while the permission looked
        // granted. A Device Owner may grant this alongside fine location.
        dpm.setPermissionGrantState(admin, context.packageName,
            android.Manifest.permission.ACCESS_BACKGROUND_LOCATION, state)
    }

    private fun clearLocation(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyLocation) {
        dpm.setPermissionGrantState(admin, context.packageName,
            android.Manifest.permission.ACCESS_FINE_LOCATION, DevicePolicyManager.PERMISSION_GRANT_STATE_DENIED)
        dpm.setPermissionGrantState(admin, context.packageName,
            android.Manifest.permission.ACCESS_BACKGROUND_LOCATION, DevicePolicyManager.PERMISSION_GRANT_STATE_DENIED)
    }

    /**
     * `oem_config` (row 23): managed-config restrictions pushed to an OEMConfig app via
     * [DevicePolicyManager.setApplicationRestrictions]. Values are the primitives the schema
     * allows; the target package is remembered so clearing the rule can restore it.
     */
    private fun applyOemConfig(dpm: DevicePolicyManager, rule: OemConfigRule): RuleOutcome = guard(rule.name) {
        val bundle = android.os.Bundle()
        for ((k, v) in rule.restrictions) {
            when (v) {
                is String -> bundle.putString(k, v)
                is Boolean -> bundle.putBoolean(k, v)
                is Int -> bundle.putInt(k, v)
                is Long -> bundle.putLong(k, v)
                is Double -> bundle.putDouble(k, v)
                is Number -> bundle.putLong(k, v.toLong())
            }
        }
        dpm.setApplicationRestrictions(admin, rule.packageName, bundle)
        store.setOemConfigPackage(rule.packageName)
        // Read it straight back: the spike's whole point (row 23) is that a restriction
        // survives the DPM round-trip, not that we issued the call and hoped.
        val readBack = dpm.getApplicationRestrictions(admin, rule.packageName)
        android.util.Log.i("CendoryxApply", "oem_config set " + rule.restrictions.size + " keys on " +
            rule.packageName + "; read back " + (readBack?.size() ?: 0) + " keys")
    }

    private fun clearOemConfig(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyOemConfig) {
        val pkg = store.oemConfigPackage()
        if (pkg != null) {
            dpm.setApplicationRestrictions(admin, pkg, null)
            val after = dpm.getApplicationRestrictions(admin, pkg)
            android.util.Log.i("CendoryxApply", "oem_config cleared on " + pkg + "; read back " + (after?.size() ?: 0) + " keys")
        }
        store.setOemConfigPackage(null)
    }

    private fun applyWebFilter(dpm: DevicePolicyManager, rule: WebFilterRule): RuleOutcome {
        if (rule.mode == "off") return guard(rule.name) { clearWebFilter(dpm) }
        val configured = guard(rule.name) {
            // Lockdown would cut non-DNS plant traffic whenever the filter restarts.
            if (dpm.getAlwaysOnVpnPackage(admin) != context.packageName) {
                dpm.setAlwaysOnVpnPackage(admin, context.packageName, false)
            }
            if (Build.VERSION.SDK_INT >= 29) {
                check(dpm.setGlobalPrivateDnsModeOpportunistic(admin) == DevicePolicyManager.PRIVATE_DNS_SET_NO_ERROR)
                dpm.addUserRestriction(admin, UserManager.DISALLOW_CONFIG_PRIVATE_DNS)
            }
            if (!DnsFilterVpnService.isFiltering(rule)) DnsFilterVpnService.start(context)
        }
        if (configured.state == RuleApplyState.FAILED) return configured
        return if (awaitPolicyState { DnsFilterVpnService.isFiltering(rule) }) configured
        else rule.outcome(RuleApplyState.FAILED, "web filter VPN service did not activate the rule")
    }

    private fun clearWebFilter(dpm: DevicePolicyManager) {
        if (dpm.getAlwaysOnVpnPackage(admin) == context.packageName) dpm.setAlwaysOnVpnPackage(admin, null, false)
        if (Build.VERSION.SDK_INT >= 29) dpm.clearUserRestriction(admin, UserManager.DISALLOW_CONFIG_PRIVATE_DNS)
        if (DnsFilterVpnService.isFiltering()) {
            DnsFilterVpnService.stop(context)
            check(awaitPolicyState { !DnsFilterVpnService.isFiltering() }) { "web filter VPN service did not stop" }
        }
    }

    private fun applyPassword(dpm: DevicePolicyManager, rule: PasswordRule): RuleOutcome {
        val applied = guard(rule.name) {
            val quality = when (rule.quality) {
                "none" -> DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED
                "something" -> DevicePolicyManager.PASSWORD_QUALITY_SOMETHING
                "numeric" -> DevicePolicyManager.PASSWORD_QUALITY_NUMERIC
                "alphabetic" -> DevicePolicyManager.PASSWORD_QUALITY_ALPHABETIC
                "alphanumeric" -> DevicePolicyManager.PASSWORD_QUALITY_ALPHANUMERIC
                else -> DevicePolicyManager.PASSWORD_QUALITY_COMPLEX
            }
            if (rule.quality == "none" || rule.minLength == null) {
                // Relax the length while the old (possibly higher) quality is still in force:
                // lowering the quality first would make a later non-zero length illegal. Android
                // 12+ refuses any length call while the quality is UNSPECIFIED, so skip it then.
                if (dpm.getPasswordQuality(admin) != DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED) {
                    dpm.setPasswordMinimumLength(admin, 0)
                }
                dpm.setPasswordQuality(admin, quality)
            } else {
                // Raising: the quality must be in force before a non-zero length is legal.
                dpm.setPasswordQuality(admin, quality)
                dpm.setPasswordMinimumLength(admin, rule.minLength)
            }
        }
        if (applied.state != RuleApplyState.APPLIED) return applied
        if (rule.quality == "none") {
            clearPasswordPrompt()
            return applied
        }
        val sufficient = try { dpm.isActivePasswordSufficient } catch (_: SecurityException) { true }
        if (sufficient) {
            clearPasswordPrompt()
            return applied
        }
        postPasswordRequiredNotification()
        val now = System.currentTimeMillis()
        val pm = context.getSystemService(android.os.PowerManager::class.java)
        val interactive = pm?.isInteractive == true
        if (!isKioskLocked() && interactive && now - store.passwordPromptLastAtMs() >= PASSWORD_PROMPT_COOLDOWN_MS) {
            store.savePasswordPromptLastAtMs(now)
            runCatching {
                context.startActivity(
                    Intent(DevicePolicyManager.ACTION_SET_NEW_PASSWORD).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                )
            }
        }
        return RuleOutcome(rule.name, RuleApplyState.WAITING, REASON_PASSWORD_NOT_SET)
    }

    private fun isKioskLocked(): Boolean {
        val am = context.getSystemService(ActivityManager::class.java)
        return am?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED ||
            (store.lastSafeKiosk()?.mode == KioskMode.LAUNCHER && !store.isKioskPaused())
    }

    private fun postPasswordRequiredNotification() {
        runCatching {
            val nm = context.getSystemService(android.app.NotificationManager::class.java) ?: return
            val title = context.getString(id.cendoryx.agent.R.string.password_notif_title)
            val text = context.getString(id.cendoryx.agent.R.string.password_notif_text)
            val existing = nm.activeNotifications.firstOrNull { it.id == PASSWORD_NOTIFICATION_ID }?.notification
            if (existing != null &&
                existing.extras?.getCharSequence(android.app.Notification.EXTRA_TITLE)?.toString() == title &&
                existing.extras?.getCharSequence(android.app.Notification.EXTRA_TEXT)?.toString() == text
            ) {
                return
            }
            if (Build.VERSION.SDK_INT >= 26 && nm.getNotificationChannel(PASSWORD_CHANNEL_ID) == null) {
                nm.createNotificationChannel(
                    android.app.NotificationChannel(
                        PASSWORD_CHANNEL_ID,
                        title,
                        android.app.NotificationManager.IMPORTANCE_HIGH,
                    ),
                )
            }
            val pending = android.app.PendingIntent.getActivity(
                context,
                PASSWORD_NOTIFICATION_ID,
                Intent(DevicePolicyManager.ACTION_SET_NEW_PASSWORD).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                android.app.PendingIntent.FLAG_UPDATE_CURRENT or android.app.PendingIntent.FLAG_IMMUTABLE,
            )
            val notif = android.app.Notification.Builder(context, PASSWORD_CHANNEL_ID)
                .setContentTitle(title)
                .setContentText(text)
                .setSmallIcon(android.R.drawable.ic_lock_lock)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setContentIntent(pending)
                .build()
            nm.notify(PASSWORD_NOTIFICATION_ID, notif)
        }
    }

    private fun clearPasswordPrompt() {
        store.clearPasswordPromptLastAtMs()
        runCatching {
            context.getSystemService(android.app.NotificationManager::class.java)?.cancel(PASSWORD_NOTIFICATION_ID)
        }
    }

    private fun clearPassword(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyPassword) {
        // Android 12+ refuses setPasswordMinimumLength while the quality is UNSPECIFIED
        // (IllegalStateException, seen on the TC22): the length only means something under a
        // real quality, so reset it only then, before dropping the quality itself.
        if (dpm.getPasswordQuality(admin) != DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED) {
            dpm.setPasswordMinimumLength(admin, 0)
        }
        dpm.setPasswordQuality(admin, DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED)
        clearPasswordPrompt()
    }

    private class KioskNotLockedException : IllegalStateException(REASON_KIOSK_NOT_LOCKED)

    /** A platform refusal is FAILED with the exception class, never its message. */
    private inline fun guard(rule: String, body: () -> Unit): RuleOutcome = try {
        body()
        RuleOutcome(rule, RuleApplyState.APPLIED, null)
    } catch (_: KioskNotLockedException) {
        RuleOutcome(rule, RuleApplyState.FAILED, REASON_KIOSK_NOT_LOCKED)
    } catch (e: SecurityException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalStateException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalArgumentException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    }

    private val homeFilter: IntentFilter = IntentFilter().apply {
        addAction(Intent.ACTION_MAIN)
        addCategory(Intent.CATEGORY_HOME)
        addCategory(Intent.CATEGORY_DEFAULT)
    }

    // Reset outcome labels: the reset rules are not part of the published policy, but
    // reporting them keeps the outcome list complete for the dashboard.
    companion object {
        internal val policyLock = Any()
        internal const val REASON_DPM_UNAVAILABLE = "device policy service unavailable"
        internal const val REASON_DEVICE_OWNER_REQUIRED = "device owner required"
        internal const val REASON_KIOSK_NOT_ACTIVE = "multi-app kiosk policy is not active"
        internal const val REASON_ANY_KIOSK_NOT_ACTIVE = "kiosk policy is not active"
        internal const val REASON_KIOSK_NOT_LOCKED = "kiosk_not_locked"
        internal const val REASON_KIOSK_APP_CRASHING = "kiosk_app_crashing"
        internal const val REASON_PASSWORD_NOT_SET = "password_not_set"
        private const val PASSWORD_PROMPT_COOLDOWN_MS = 15 * 60_000L
        private const val PASSWORD_NOTIFICATION_ID = 4
        private const val PASSWORD_CHANNEL_ID = "password_required"

        private const val PolicyAutoTime = "auto_time"
        private const val PolicyBluetooth = "bluetooth"
        private const val PolicyCamera = "camera"
        private const val PolicyDeveloperOptions = "developer_options"
        private const val PolicyFactoryReset = "factory_reset"
        private const val PolicyInstall = "install"
        private const val PolicyKiosk = "kiosk"
        private const val PolicyLocation = "location"
        private const val PolicyOemConfig = "oem_config"
        private const val PolicyPassword = "password"
        private const val PolicyScreenCapture = "screen_capture"
        private const val PolicyApps = "apps"
        private const val PolicyStatusBar = "status_bar"
        private const val PolicyUsb = "usb"
    }
}
