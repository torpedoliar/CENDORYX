package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OemCompatibilityTest {
    @Test fun classifiesManufacturersAcrossVendors() {
        assertEquals(OemProfile.ZEBRA, OemCompatibility.profileOf("Zebra Technologies"))
        assertEquals(OemProfile.SAMSUNG, OemCompatibility.profileOf("samsung"))
        assertEquals(OemProfile.XIAOMI, OemCompatibility.profileOf("Xiaomi"))
        assertEquals(OemProfile.XIAOMI, OemCompatibility.profileOf("Redmi"))
        assertEquals(OemProfile.XIAOMI, OemCompatibility.profileOf("POCO"))
        assertEquals(OemProfile.HONEYWELL, OemCompatibility.profileOf("Honeywell"))
        assertEquals(OemProfile.GENERIC, OemCompatibility.profileOf("Google"))
        assertEquals(OemProfile.GENERIC, OemCompatibility.profileOf(null))
    }

    @Test fun showsBatteryOnboardingWhenOptimizedOrOnXiaomi() {
        assertTrue(OemCompatibility.shouldShowBatteryOnboarding("samsung", ignoringBatteryOptimizations = false))
        assertFalse(OemCompatibility.shouldShowBatteryOnboarding("samsung", ignoringBatteryOptimizations = true))
        assertTrue(OemCompatibility.shouldShowBatteryOnboarding("Xiaomi", ignoringBatteryOptimizations = true))
        assertFalse(OemCompatibility.shouldRunZebraScannerExtras("samsung"))
        assertTrue(OemCompatibility.shouldRunZebraScannerExtras("Zebra Technologies"))
    }
}
