package id.cendoryx.agent.core

/**
 * What a kiosk allowlist means for the hold UX (ADR 0049). Pure decision logic so the JVM
 * asserts every shape; [id.cendoryx.agent.sync.AndroidPolicyApplier] only executes the plan.
 *
 *  - empty allowlist: no kiosk — the applier clears lock task packages and any home override.
 *  - one package that is THIS agent: the status screen pins itself (existing ADR 0045 UX).
 *  - one package that is another app: the Cendoryx launcher activity becomes the home target,
 *    locks itself, and auto-launches the target app after a short exit-PIN grace window.
 *    This holds the device from minSdk 26 even when the app never calls startLockTask itself.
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
    fun resolvedColumns(layout: KioskLayout?, widthDp: Int): Int {
        val explicit = layout?.columns
        if (explicit != null && explicit in 2..4) return explicit
        return when {
            widthDp >= 840 -> 4
            widthDp >= 600 -> 3
            else -> 2
        }
    }

    fun tileHeightDp(layout: KioskLayout?): Int = if (layout?.tile == "l") 148 else 120

    fun iconSizeDp(layout: KioskLayout?): Int = if (layout?.tile == "l") 72 else 64

    fun tileWidthPx(screenWidthPx: Int, outerPx: Int, gapPx: Int, columns: Int, minTilePx: Int): Int =
        maxOf(minTilePx, (screenWidthPx - 2 * outerPx - (columns - 1) * gapPx) / columns)

    fun forAllowlist(allowlist: List<String>, agentPackage: String, isInstalled: (String) -> Boolean): KioskDecision {
        val distinct = allowlist.distinct()
        return when {
            distinct.isEmpty() -> KioskDecision(KioskMode.NONE)
            distinct.size == 1 -> {
                val target = distinct[0]
                when {
                    target == agentPackage -> KioskDecision(KioskMode.SELF_PIN)
                    !isInstalled(target) -> KioskDecision(KioskMode.FAILED, "target $target is not installed")
                    else -> KioskDecision(KioskMode.LAUNCHER) // Cendoryx launcher holds lock task and auto-launches target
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
