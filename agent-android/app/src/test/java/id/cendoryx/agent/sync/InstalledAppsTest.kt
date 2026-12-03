package id.cendoryx.agent.sync

import android.app.Application
import android.content.ComponentName
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ActivityInfo
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.provider.AlarmClock
import android.provider.MediaStore
import id.cendoryx.agent.core.KioskCategory
import id.cendoryx.agent.core.KioskItem
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskResolver
import id.cendoryx.agent.core.KioskRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class InstalledAppsTest {
    private val app = RuntimeEnvironment.getApplication()
    private val pm = shadowOf(app.packageManager)

    private fun installApp(
        pkg: String,
        label: String,
        launchable: Boolean,
        extraFilters: List<IntentFilter> = emptyList(),
    ) {
        val appInfo = ApplicationInfo().apply {
            packageName = pkg
            nonLocalizedLabel = label
            enabled = true
        }
        pm.installPackage(PackageInfo().apply {
            packageName = pkg
            versionName = "1.0"
            @Suppress("DEPRECATION")
            versionCode = 1
            applicationInfo = appInfo
        })
        if (launchable) {
            val launcherComp = ComponentName(pkg, "$pkg.MainActivity")
            pm.addOrUpdateActivity(ActivityInfo().apply {
                packageName = pkg
                name = launcherComp.className
                applicationInfo = appInfo
                enabled = true
                exported = true
            })
            pm.addIntentFilterForActivity(
                launcherComp,
                IntentFilter(Intent.ACTION_MAIN).apply {
                    addCategory(Intent.CATEGORY_LAUNCHER)
                },
            )
        }
        for ((idx, filter) in extraFilters.withIndex()) {
            val comp = ComponentName(pkg, "$pkg.Handler$idx")
            pm.addOrUpdateActivity(ActivityInfo().apply {
                packageName = pkg
                name = comp.className
                applicationInfo = appInfo
                enabled = true
                exported = true
            })
            filter.addCategory(Intent.CATEGORY_DEFAULT)
            pm.addIntentFilterForActivity(comp, filter)
        }
    }

    @Test fun collectsLabelsLaunchabilitySevenCategoriesAndIgnoresResolverActivity() {
        installApp(
            "com.vendor.camera",
            "Vendor Camera",
            launchable = true,
            extraFilters = listOf(IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE)),
        )
        installApp(
            "com.vendor.gallery",
            "Gallery",
            launchable = true,
            extraFilters = listOf(
                IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_APP_GALLERY) },
            ),
        )
        installApp(
            "com.vendor.notes",
            "Notes",
            launchable = true,
            extraFilters = listOf(IntentFilter("android.intent.action.CREATE_NOTE")),
        )
        installApp(
            "com.vendor.calc",
            "Calculator",
            launchable = true,
            extraFilters = listOf(
                IntentFilter(Intent.ACTION_MAIN).apply { addCategory(Intent.CATEGORY_APP_CALCULATOR) },
            ),
        )
        installApp(
            "com.vendor.clock",
            "Clock",
            launchable = true,
            extraFilters = listOf(IntentFilter(AlarmClock.ACTION_SHOW_ALARMS)),
        )
        installApp(
            "com.vendor.browser",
            "Browser",
            launchable = true,
            extraFilters = listOf(
                IntentFilter(Intent.ACTION_VIEW).apply {
                    addCategory(Intent.CATEGORY_BROWSABLE)
                    addDataScheme("https")
                },
            ),
        )
        installApp(
            "com.vendor.files",
            "Files",
            launchable = true,
            extraFilters = listOf(IntentFilter("android.intent.action.VIEW_DOWNLOADS")),
        )
        // Non-launchable service that declares image capture must not become a kiosk camera candidate.
        installApp(
            "com.vendor.service.cam",
            "Hidden Camera Service",
            launchable = false,
            extraFilters = listOf(IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE)),
        )
        // Platform ResolverActivity ("android") handling notes must never be reported in default_categories.
        installApp(
            "android",
            "Android System",
            launchable = false,
            extraFilters = listOf(IntentFilter("android.intent.action.CREATE_NOTE")),
        )

        val collected = InstalledApps.collect(app).associateBy { it.packageName }
        assertEquals(InstalledApps.collect(app), KioskCategoryMatcher.collect(app))

        val cam = collected["com.vendor.camera"]!!
        assertEquals("Vendor Camera", cam.label)
        assertTrue(cam.launchable)
        assertTrue(KioskCategory.CAMERA in cam.categories)
        assertTrue(KioskCategory.CAMERA in cam.defaultCategories)

        assertTrue(KioskCategory.GALLERY in collected["com.vendor.gallery"]!!.categories)
        assertTrue(KioskCategory.NOTES in collected["com.vendor.notes"]!!.categories)
        assertTrue(KioskCategory.CALCULATOR in collected["com.vendor.calc"]!!.categories)
        assertTrue(KioskCategory.CLOCK in collected["com.vendor.clock"]!!.categories)
        assertTrue(KioskCategory.BROWSER in collected["com.vendor.browser"]!!.categories)
        assertTrue(KioskCategory.FILES in collected["com.vendor.files"]!!.categories)

        // Default subsets categories.
        for (item in collected.values) {
            assertTrue(item.categories.containsAll(item.defaultCategories))
        }

        val hidden = collected["com.vendor.service.cam"]!!
        assertFalse(hidden.launchable)
        assertTrue(hidden.categories.isEmpty())
        assertTrue(hidden.defaultCategories.isEmpty())

        val androidPkg = collected["android"]!!
        assertTrue(androidPkg.defaultCategories.isEmpty())
    }

    @Test fun enforcesMax500AppLimit() {
        for (i in 1..505) {
            installApp("com.bulk.app$i", "Bulk $i", launchable = false)
        }
        val collected = InstalledApps.collect(app)
        assertEquals(500, collected.size)
    }

    @Test fun inventoryAndMatcherAgreeDeterministicallyBeyond500Packages() {
        // Install >500 non-launchable packages first (in insertion order AND alphabetically before zzz.*).
        for (i in 1..510) {
            installApp("com.aaa.bulk%03d".format(i), "Bulk $i", launchable = false)
        }
        // Install launchable category candidates AFTER index 500 in PackageManager order:
        // one early alphabetically (com.a.cam) and one late alphabetically (zzz.vendor.cam).
        installApp(
            "zzz.vendor.cam",
            "Zzz Camera",
            launchable = true,
            extraFilters = listOf(IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE)),
        )
        installApp(
            "com.a.cam",
            "Aaa Camera",
            launchable = true,
            extraFilters = listOf(IntentFilter(MediaStore.ACTION_IMAGE_CAPTURE)),
        )

        val inventory = InstalledApps.collect(app)
        val matcher = KioskCategoryMatcher.collect(app)
        assertEquals(500, inventory.size)
        assertEquals(inventory, matcher)
        assertTrue(inventory.any { it.packageName == "com.a.cam" && KioskCategory.CAMERA in it.categories })
        assertTrue(inventory.any { it.packageName == "zzz.vendor.cam" && KioskCategory.CAMERA in it.categories })

        val rule = KioskRule(
            allowlist = emptyList(),
            items = listOf(KioskItem.Category(KioskCategory.CAMERA)),
            hasItems = true,
        )
        val planFromInventory = KioskResolver.resolve(
            rule = rule,
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC52",
            installedApps = inventory,
            agentPackage = app.packageName,
        )
        val planFromMatcher = KioskResolver.resolve(
            rule = rule,
            blockedPackages = emptySet(),
            manufacturer = "Zebra",
            model = "TC52",
            installedApps = matcher,
            agentPackage = app.packageName,
        )
        assertEquals(KioskMode.LAUNCHER, planFromMatcher.decision.mode)
        assertEquals(planFromInventory, planFromMatcher)
        assertEquals(listOf("com.a.cam"), planFromMatcher.tilePackages)
    }
}
