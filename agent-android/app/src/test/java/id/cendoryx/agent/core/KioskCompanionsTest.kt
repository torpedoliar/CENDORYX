package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class KioskCompanionsTest {
    private val allKnown = setOf(
        "com.google.android.permissioncontroller",
        "com.android.permissioncontroller",
        "com.google.android.providers.media.module",
        "com.android.providers.media.module",
        "com.google.android.documentsui",
        "com.android.documentsui",
        "com.android.providers.downloads.ui",
        "com.android.settings",
        "com.android.vending",
        "com.android.gms",
        "com.android.systemui",
    )

    @Test fun notesCalculatorClockOnlyIncludeInstalledBaseCompanions() {
        val result = KioskCompanions.forCategories(
            activeCategories = setOf(KioskCategory.NOTES, KioskCategory.CALCULATOR, KioskCategory.CLOCK),
            installedPackages = allKnown,
            blockedPackages = emptySet(),
        )
        assertEquals(
            listOf("com.google.android.permissioncontroller", "com.android.permissioncontroller"),
            result,
        )
    }

    @Test fun cameraGalleryBrowserFilesAddOnlyCuratedCompanionsWithinMaxCap() {
        val result = KioskCompanions.forCategories(
            activeCategories = setOf(KioskCategory.CAMERA, KioskCategory.GALLERY, KioskCategory.BROWSER, KioskCategory.FILES),
            installedPackages = allKnown,
            blockedPackages = emptySet(),
        )
        assertTrue(result.size <= KioskCompanions.MAX_COMPANIONS)
        assertTrue("com.google.android.permissioncontroller" in result)
        assertTrue("com.google.android.providers.media.module" in result)
        assertTrue("com.google.android.documentsui" in result)
        assertTrue("com.android.providers.downloads.ui" in result)
        for (denied in KioskCompanions.HARD_DENYLIST) {
            assertFalse("$denied must never be a companion", denied in result)
        }
    }

    @Test fun respectsBlockedPackagesNotInstalledAndExcludes() {
        val result = KioskCompanions.forCategories(
            activeCategories = setOf(KioskCategory.CAMERA, KioskCategory.FILES),
            installedPackages = setOf("com.google.android.permissioncontroller", "com.google.android.documentsui"),
            blockedPackages = setOf("com.google.android.documentsui"),
            excludePackages = setOf("com.google.android.permissioncontroller"),
        )
        assertTrue(result.isEmpty())
    }
}
