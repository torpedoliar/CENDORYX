package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The kiosk hold decision (ADR 0049): what an allowlist means for the launcher UX. */
class KioskPlanTest {
    private val agent = "id.cendoryx.agent"
    private val installed = setOf("com.a.b", "com.c.d", agent)

    private fun plan(allowlist: List<String>) =
        KioskPlan.forAllowlist(allowlist, agent) { it in installed }

    @Test fun anEmptyAllowlistIsNoKiosk() {
        val p = plan(emptyList())
        assertEquals(KioskMode.NONE, p.mode)
        assertFalse(p.holds)
    }

    @Test fun aSingleAgentPackagePinsItself() {
        val p = plan(listOf(agent))
        assertEquals(KioskMode.SELF_PIN, p.mode)
        assertTrue(p.holds)
    }

    @Test fun aSingleInstalledForeignPackageUsesLauncherHolder() {
        val p = plan(listOf("com.a.b"))
        assertEquals(KioskMode.LAUNCHER, p.mode)
        assertTrue(p.holds)
    }

    @Test fun aSingleMissingTargetIsFailedNotHalfApplied() {
        val p = plan(listOf("com.missing.app"))
        assertEquals(KioskMode.FAILED, p.mode)
        assertTrue(p.reason!!.contains("com.missing.app"))
        assertFalse(p.holds)
    }

    @Test fun multiAppWithTheLauncherInTheAllowlistIsTheLauncherPlan() {
        val p = plan(listOf("com.a.b", agent, "com.c.d"))
        assertEquals(KioskMode.LAUNCHER, p.mode)
        assertTrue(p.holds)
    }

    @Test fun multiAppWithoutTheLauncherIsFailedWithAReason() {
        val p = plan(listOf("com.a.b", "com.c.d"))
        assertEquals(KioskMode.FAILED, p.mode)
        assertTrue(p.reason!!.contains("launcher"))
        assertFalse(p.holds)
    }

    @Test fun duplicatesDoNotChangeThePlan() {
        assertEquals(plan(listOf(agent)), plan(listOf(agent, agent)))
        assertEquals(KioskMode.LAUNCHER, plan(listOf("com.a.b", "com.a.b", agent)).mode)
    }

    @Test fun failedPlansCarryAReasonAndNoneCarryNone() {
        assertNull(plan(emptyList()).reason)
        assertTrue(plan(listOf("com.missing.app")).reason != null)
    }

    @Test fun resolvesColumnsTileWidthAndHeightFromLayoutWithSafeMinimums() {
        assertEquals(2, KioskPlan.resolvedColumns(null, 400))
        assertEquals(3, KioskPlan.resolvedColumns(null, 620))
        assertEquals(4, KioskPlan.resolvedColumns(null, 900))
        val custom = KioskLayout(columns = 4, tile = "l", wallpaper = "graphite")
        assertEquals(4, KioskPlan.resolvedColumns(custom, 400))
        assertEquals(148, KioskPlan.tileHeightDp(custom))
        assertEquals(120, KioskPlan.tileHeightDp(null))
        // Minimum tile width floor (e.g. 96px/dp minimum respected).
        assertEquals(96, KioskPlan.tileWidthPx(screenWidthPx = 280, outerPx = 16, gapPx = 12, columns = 4, minTilePx = 96))
        assertEquals(178, KioskPlan.tileWidthPx(screenWidthPx = 400, outerPx = 16, gapPx = 12, columns = 2, minTilePx = 96))
    }
}
