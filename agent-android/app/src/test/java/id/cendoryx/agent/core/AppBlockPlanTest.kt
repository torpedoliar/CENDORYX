package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Test

/** The app blocklist plan: suspend what is listed, release what was dropped, never self. */
class AppBlockPlanTest {
    private val agent = "id.cendoryx.agent"

    @Test fun suspendsListedPackages() {
        val p = AppBlockPlan.of(emptySet(), listOf("com.game", "com.video"), agent)
        assertEquals(listOf("com.game", "com.video"), p.suspend)
        assertEquals(emptyList<String>(), p.release)
    }

    @Test fun releasesPackagesDroppedFromTheList() {
        val p = AppBlockPlan.of(setOf("com.game", "com.video"), listOf("com.video"), agent)
        assertEquals(listOf("com.video"), p.suspend)
        assertEquals(listOf("com.game"), p.release)
    }

    @Test fun emptyListReleasesEverything() {
        val p = AppBlockPlan.of(setOf("com.b", "com.a"), emptyList(), agent)
        assertEquals(emptyList<String>(), p.suspend)
        assertEquals(listOf("com.a", "com.b"), p.release)
    }

    @Test fun neverSuspendsTheAgentOrThePlatform() {
        val p = AppBlockPlan.of(emptySet(), listOf(agent, "android", "com.android.systemui", "com.game"), agent)
        assertEquals(listOf("com.game"), p.suspend)
        assertEquals(listOf(agent, "android", "com.android.systemui"), p.refused)
    }

    @Test fun duplicatesCollapse() {
        assertEquals(listOf("com.game"), AppBlockPlan.of(emptySet(), listOf("com.game", "com.game"), agent).suspend)
    }
}
