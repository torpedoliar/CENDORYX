package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class KioskResolverTest {
    private val agent = "id.cendoryx.agent"
    private val baseInstalled = setOf(
        agent,
        "com.google.android.permissioncontroller",
        "com.google.android.providers.media.module",
        "com.android.settings",
    )

    private fun app(
        pkg: String,
        system: Boolean = false,
        launchable: Boolean = true,
        cats: List<String> = emptyList(),
        defCats: List<String> = emptyList(),
    ) = InstalledApp(
        packageName = pkg,
        versionName = "1.0",
        versionCode = 1L,
        system = system,
        label = pkg,
        launchable = launchable,
        categories = cats,
        defaultCategories = defCats,
    )

    @Test fun emptyItemsIsExplicitRevocationNone() {
        val plan = KioskResolver.resolve(
            rule = KioskRule(allowlist = emptyList(), items = emptyList(), hasItems = true),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC52",
            installedApps = emptyList(),
            agentPackage = agent,
            installedPackages = baseInstalled,
        )
        assertEquals(KioskMode.NONE, plan.decision.mode)
        assertTrue(plan.tilePackages.isEmpty())
        assertTrue(plan.lockTaskPackages.isEmpty())
    }

    @Test fun modelOverrideIsStrictWithNoSilentFallback() {
        val apps = listOf(
            app("com.other.cam", system = true, launchable = true, cats = listOf(KioskCategory.CAMERA), defCats = listOf(KioskCategory.CAMERA)),
        )
        val rule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category(KioskCategory.CAMERA)),
            modelOverrides = listOf(KioskModelOverride("Zebra Technologies", "TC52", KioskCategory.CAMERA, "com.zebra.cam")),
            hasItems = true,
        )
        val failed = KioskResolver.resolve(
            rule = rule,
            blockedPackages = emptySet(),
            manufacturer = "  zebra technologies ",
            model = " tc52 ",
            installedApps = apps,
            agentPackage = agent,
            installedPackages = baseInstalled + "com.other.cam",
        )
        assertEquals(KioskMode.FAILED, failed.decision.mode)
        assertTrue(failed.decision.reason!!.contains("com.zebra.cam"))

        val withOverrideInstalled = apps + app("com.zebra.cam", launchable = true)
        val ok = KioskResolver.resolve(
            rule = rule,
            blockedPackages = emptySet(),
            manufacturer = "Zebra Technologies",
            model = "TC52",
            installedApps = withOverrideInstalled,
            agentPackage = agent,
            installedPackages = baseInstalled + "com.other.cam" + "com.zebra.cam",
        )
        assertEquals(KioskMode.LAUNCHER, ok.decision.mode)
        assertEquals(listOf("com.zebra.cam"), ok.tilePackages)
    }

    @Test fun deterministicTieBreakMatchesServerPreflight() {
        // 1. default_categories takes precedence over categories, tie-broken by packageName ASC.
        val defApps = listOf(
            app("com.z.def", system = true, cats = listOf(KioskCategory.NOTES), defCats = listOf(KioskCategory.NOTES)),
            app("com.a.def", system = false, cats = listOf(KioskCategory.NOTES), defCats = listOf(KioskCategory.NOTES)),
        )
        val defPlan = KioskResolver.resolve(
            rule = KioskRule(emptyList(), items = listOf(KioskItem.Category(KioskCategory.NOTES)), hasItems = true),
            blockedPackages = emptySet(),
            manufacturer = "Samsung",
            model = "SM-A52",
            installedApps = defApps,
            agentPackage = agent,
            installedPackages = baseInstalled + defApps.map { it.packageName },
        )
        assertEquals(listOf("com.a.def"), defPlan.tilePackages)

        // 2. Without default_categories, categories tie-breaks by isSystem DESC then packageName ASC.
        val catApps = listOf(
            app("com.a.user", system = false, cats = listOf(KioskCategory.NOTES)),
            app("com.z.sys", system = true, cats = listOf(KioskCategory.NOTES)),
            app("com.b.sys", system = true, cats = listOf(KioskCategory.NOTES)),
        )
        val catPlan = KioskResolver.resolve(
            rule = KioskRule(emptyList(), items = listOf(KioskItem.Category(KioskCategory.NOTES)), hasItems = true),
            blockedPackages = emptySet(),
            manufacturer = "Samsung",
            model = "SM-A52",
            installedApps = catApps,
            agentPackage = agent,
            installedPackages = baseInstalled + catApps.map { it.packageName },
        )
        assertEquals(listOf("com.b.sys"), catPlan.tilePackages)
    }

    @Test fun filtersBlockedPackagesAndIgnoresNonLaunchableAndPlatformPackages() {
        val apps = listOf(
            app("android", system = true, launchable = true, cats = listOf(KioskCategory.CAMERA), defCats = listOf(KioskCategory.CAMERA)),
            app(agent, system = false, launchable = true, cats = listOf(KioskCategory.CAMERA), defCats = listOf(KioskCategory.CAMERA)),
            app("com.hidden.cam", system = true, launchable = false, cats = listOf(KioskCategory.CAMERA)),
            app("com.blocked.cam", system = true, launchable = true, cats = listOf(KioskCategory.CAMERA)),
            app("com.good.cam", system = false, launchable = true, cats = listOf(KioskCategory.CAMERA)),
        )
        val plan = KioskResolver.resolve(
            rule = KioskRule(emptyList(), items = listOf(KioskItem.Category(KioskCategory.CAMERA)), hasItems = true),
            blockedPackages = setOf("com.blocked.cam"),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = apps,
            agentPackage = agent,
            installedPackages = baseInstalled + apps.map { it.packageName },
        )
        assertEquals(KioskMode.LAUNCHER, plan.decision.mode)
        assertEquals(listOf("com.good.cam"), plan.tilePackages)
        assertTrue("com.google.android.providers.media.module" in plan.companionPackages)
        assertTrue("com.google.android.permissioncontroller" in plan.companionPackages)
        // Companions NEVER enter tilePackages; hard-denylist NEVER enters lockTaskPackages.
        assertTrue(plan.tilePackages.none { it in plan.companionPackages })
        assertFalse("com.android.settings" in plan.lockTaskPackages)
        assertEquals(listOf(agent) + plan.tilePackages + plan.companionPackages, plan.lockTaskPackages)

        // When only candidate is blocked -> FAILED with clear reason.
        val blockedOnly = KioskResolver.resolve(
            rule = KioskRule(emptyList(), items = listOf(KioskItem.Category(KioskCategory.CAMERA)), hasItems = true),
            blockedPackages = setOf("com.blocked.cam", "com.good.cam"),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = apps,
            agentPackage = agent,
            installedPackages = baseInstalled + apps.map { it.packageName },
        )
        assertEquals(KioskMode.FAILED, blockedOnly.decision.mode)
        assertTrue(blockedOnly.decision.reason!!.contains("blocked"))
    }

    @Test fun singleModeUsesLauncherHolderWithAgentAndCompanions() {
        val apps = listOf(
            app("com.vendor.camera", system = true, launchable = true, cats = listOf(KioskCategory.CAMERA)),
        )
        val plan = KioskResolver.resolve(
            rule = KioskRule(
                allowlist = emptyList(),
                layout = KioskLayout(mode = "single"),
                items = listOf(KioskItem.Category(KioskCategory.CAMERA)),
                hasItems = true,
            ),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = apps,
            agentPackage = agent,
            installedPackages = baseInstalled + "com.vendor.camera",
        )
        assertEquals(KioskMode.LAUNCHER, plan.decision.mode)
        assertFalse(plan.isAgentSelfPin)
        assertEquals(listOf("com.vendor.camera"), plan.tilePackages)
        assertEquals("com.vendor.camera", plan.autoLaunchPackage)
        assertTrue(plan.companionPackages.size >= 2)
        assertEquals(listOf(agent) + plan.tilePackages + plan.companionPackages, plan.lockTaskPackages)

        val safeJson = LastSafeKioskPlan.from(plan, KioskRule(emptyList(), layout = KioskLayout(mode = "single"), items = listOf(KioskItem.Category(KioskCategory.CAMERA)), hasItems = true)).toJson()
        assertEquals("com.vendor.camera", LastSafeKioskPlan.fromJson(safeJson)?.autoLaunchPackage)
    }

    @Test fun legacySingleForeignAllowlistUsesLauncherWithAutoLaunchAndMultiStaysNull() {
        val single = KioskResolver.resolve(
            rule = KioskRule(listOf("com.vendor.camera")),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = listOf(app("com.vendor.camera")),
            agentPackage = agent,
            installedPackages = baseInstalled + "com.vendor.camera",
        )
        assertEquals(KioskMode.LAUNCHER, single.decision.mode)
        assertEquals("com.vendor.camera", single.autoLaunchPackage)
        assertTrue(agent in single.lockTaskPackages)

        val multi = KioskResolver.resolve(
            rule = KioskRule(listOf(agent, "com.vendor.camera")),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = listOf(app("com.vendor.camera")),
            agentPackage = agent,
            installedPackages = baseInstalled + "com.vendor.camera",
        )
        assertEquals(KioskMode.LAUNCHER, multi.decision.mode)
        assertEquals(null, multi.autoLaunchPackage)
    }

    @Test fun singleSelfPinAgentPackageWorksWithItemsOrLegacyAllowlist() {
        val itemsPlan = KioskResolver.resolve(
            rule = KioskRule(emptyList(), items = listOf(KioskItem.Package(agent)), hasItems = true),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = emptyList(),
            agentPackage = agent,
            installedPackages = baseInstalled,
        )
        assertEquals(KioskMode.SELF_PIN, itemsPlan.decision.mode)
        assertTrue(itemsPlan.isAgentSelfPin)
        assertTrue(itemsPlan.tilePackages.isEmpty())
        assertTrue(agent in itemsPlan.lockTaskPackages)

        val legacyPlan = KioskResolver.resolve(
            rule = KioskRule(listOf(agent), hasItems = false),
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC22",
            installedApps = emptyList(),
            agentPackage = agent,
            installedPackages = baseInstalled,
        )
        assertEquals(KioskMode.SELF_PIN, legacyPlan.decision.mode)
        assertTrue(legacyPlan.isAgentSelfPin)
    }
}
