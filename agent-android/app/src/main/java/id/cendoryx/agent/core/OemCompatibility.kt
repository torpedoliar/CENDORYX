package id.cendoryx.agent.core

enum class OemProfile { ZEBRA, SAMSUNG, XIAOMI, HONEYWELL, GENERIC }

/**
 * Pure-JVM vendor classification and background-survival heuristics for multi-brand Android 9-14+
 * fleet deployments (Task 25).
 */
object OemCompatibility {
    const val MIUI_AUTOSTART_ACTION = "miui.intent.action.OP_AUTO_START"
    const val MIUI_SECURITY_PKG = "com.miui.securitycenter"
    const val MIUI_AUTOSTART_ACTIVITY = "com.miui.permcenter.autostart.AutoStartManagementActivity"

    fun profileOf(manufacturer: String?): OemProfile {
        val m = manufacturer?.trim()?.lowercase() ?: return OemProfile.GENERIC
        return when {
            "zebra" in m -> OemProfile.ZEBRA
            "samsung" in m -> OemProfile.SAMSUNG
            "xiaomi" in m || "redmi" in m || "poco" in m -> OemProfile.XIAOMI
            "honeywell" in m -> OemProfile.HONEYWELL
            else -> OemProfile.GENERIC
        }
    }

    fun isXiaomi(manufacturer: String?): Boolean = profileOf(manufacturer) == OemProfile.XIAOMI

    fun shouldShowBatteryOnboarding(manufacturer: String?, ignoringBatteryOptimizations: Boolean): Boolean =
        !ignoringBatteryOptimizations || isXiaomi(manufacturer)

    fun shouldRunZebraScannerExtras(manufacturer: String?): Boolean =
        profileOf(manufacturer) == OemProfile.ZEBRA
}
