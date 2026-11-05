package id.cendoryx.agent.core

/**
 * What a kiosk allowlist means for the hold UX (ADR 0049). Pure decision logic so the JVM
 * asserts every shape; [id.cendoryx.agent.sync.AndroidPolicyApplier] only executes the plan.
 *
 *  - empty allowlist: no kiosk — the applier clears lock task packages and any home override.
 *  - one package that is THIS agent: the status screen pins itself (existing ADR 0045 UX).
 *  - one package that is another app: the allowlist is enforced, but the hold depends on
 *    that app calling startLockTask itself (background launches are dropped by BAL).
 *  - several packages: multi-app kiosk. The Cendoryx launcher activity becomes the home
 *    target and pins itself, so the user can move between allowlisted apps but never leave.
 *    Without the launcher in the allowlist nothing could hold the user in, which the rule
 *    reports honestly as failed instead of silently leaving the device unheld.
 */
enum class KioskMode { NONE, SELF_PIN, LAUNCHER, FAILED }

data class KioskDecision(val mode: KioskMode, val reason: String? = null) {
    val holds: Boolean get() = mode == KioskMode.LAUNCHER || mode == KioskMode.SELF_PIN
}

object KioskPlan {
    fun forAllowlist(allowlist: List<String>, agentPackage: String, isInstalled: (String) -> Boolean): KioskDecision {
        val distinct = allowlist.distinct()
        return when {
            distinct.isEmpty() -> KioskDecision(KioskMode.NONE)
            distinct.size == 1 -> {
                val target = distinct[0]
                when {
                    target == agentPackage -> KioskDecision(KioskMode.SELF_PIN)
                    !isInstalled(target) -> KioskDecision(KioskMode.FAILED, "target $target is not installed")
                    else -> KioskDecision(KioskMode.SELF_PIN) // the target pins itself when in front
                }
            }
            agentPackage !in distinct -> KioskDecision(
                KioskMode.FAILED,
                "multi-app kiosk needs the Cendoryx launcher in the allowlist",
            )
            else -> KioskDecision(KioskMode.LAUNCHER)
        }
    }
}
