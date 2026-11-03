package id.cendoryx.agent.sync

import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.os.UserManager
import id.cendoryx.agent.core.CameraRule
import id.cendoryx.agent.core.InstallRule
import id.cendoryx.agent.core.KioskRule
import id.cendoryx.agent.core.PasswordRule
import id.cendoryx.agent.core.PolicyRule
import id.cendoryx.agent.core.PolicyApplier
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.RuleOutcome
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
) : PolicyApplier {

    override fun applyAll(rules: List<PolicyRule>): List<RuleOutcome> {
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
            ?: return rules.map { it.outcome(RuleApplyState.FAILED, "device policy service unavailable") }
        if (!dpm.isDeviceOwnerApp(context.packageName)) {
            return rules.map { it.outcome(RuleApplyState.FAILED, "device owner required") }
        }
        val outcomes = ArrayList<RuleOutcome>(rules.size)
        var cameraSeen = false
        var installSeen = false
        var kioskSeen = false
        var passwordSeen = false
        for (rule in rules) {
            when (rule) {
                is CameraRule -> { cameraSeen = true; outcomes.add(applyCamera(dpm, rule)) }
                is InstallRule -> { installSeen = true; outcomes.add(applyInstall(dpm, rule)) }
                is KioskRule -> { kioskSeen = true; outcomes.add(applyKiosk(dpm, rule)) }
                is PasswordRule -> { passwordSeen = true; outcomes.add(applyPassword(dpm, rule)) }
            }
        }
        // Categories the new policy dropped go back to the platform default.
        if (!cameraSeen) outcomes.add(clearCamera(dpm))
        if (!installSeen) outcomes.add(clearInstall(dpm))
        if (!kioskSeen) outcomes.add(clearKiosk(dpm))
        if (!passwordSeen) outcomes.add(clearPassword(dpm))
        return outcomes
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

    private fun applyKiosk(dpm: DevicePolicyManager, rule: KioskRule): RuleOutcome = guard(rule.name) {
        dpm.setLockTaskPackages(admin, rule.allowlist.toTypedArray())
        // Hold UX (agent-v1 kiosk single-app, workplan Fase 1): with exactly one allowlisted
        // package the device owner LAUNCHES it with the lock-task activity option, which
        // pins the user into it (API 28+). An empty or multi-app allowlist leaves starting
        // lock task to the operator; clearing the allowlist makes the system exit lock task
        // by itself. A target that is not installed makes the rule FAILED — the platform
        // state did not change as reported.
        val single = rule.allowlist.singleOrNull()
        if (single != null && android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.P) {
            val launch = context.packageManager.getLaunchIntentForPackage(single)
                ?: throw IllegalStateException("kiosk target not installed")
            // A background context must start activities with NEW_TASK; the lock-task option
            // only pins the activity when its package is allowlisted (done just above).
            launch.addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK)
            val options = android.app.ActivityOptions.makeBasic()
            options.setLockTaskEnabled(true)
            context.startActivity(launch, options.toBundle())
        }
    }

    private fun clearKiosk(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyKiosk) {
        // An emptied allowlist also releases an active single-app hold: the system exits
        // lock task mode once the pinned package is no longer allowlisted.
        dpm.setLockTaskPackages(admin, arrayOf())
    }

    private fun applyPassword(dpm: DevicePolicyManager, rule: PasswordRule): RuleOutcome = guard(rule.name) {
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
            // lowering the quality first would make a later non-zero length illegal.
            dpm.setPasswordMinimumLength(admin, 0)
            dpm.setPasswordQuality(admin, quality)
        } else {
            // Raising: the quality must be in force before a non-zero length is legal.
            dpm.setPasswordQuality(admin, quality)
            dpm.setPasswordMinimumLength(admin, rule.minLength)
        }
    }

    private fun clearPassword(dpm: DevicePolicyManager): RuleOutcome = guard(PolicyPassword) {
        dpm.setPasswordMinimumLength(admin, 0)
        dpm.setPasswordQuality(admin, DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED)
    }

    /** A platform refusal is FAILED with the exception class, never its message. */
    private inline fun guard(rule: String, body: () -> Unit): RuleOutcome = try {
        body()
        RuleOutcome(rule, RuleApplyState.APPLIED, null)
    } catch (e: SecurityException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalStateException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    } catch (e: IllegalArgumentException) {
        RuleOutcome(rule, RuleApplyState.FAILED, "rejected: " + e.javaClass.simpleName)
    }

    // Reset outcome labels: the reset rules are not part of the published policy, but
    // reporting them keeps the outcome list complete for the dashboard.
    private companion object {
        const val PolicyCamera = "camera"
        const val PolicyInstall = "install"
        const val PolicyKiosk = "kiosk"
        const val PolicyPassword = "password"
    }
}
