package id.cendoryx.agent.core

/**
 * Normalises the identity and network facts the platform hands out (Task 19) into the
 * shapes the server accepts. Pure Kotlin so every rule is asserted on the JVM; the Android
 * reads live in AgentSync. null always means "do not report", so the server keeps the
 * last known value instead of storing junk.
 */
object NetworkInventory {
    /** Reported when Wi-Fi is up but Android hides the name (location off or not granted). */
    const val UNKNOWN_SSID = "<unknown ssid>"

    /** What WifiInfo.getMacAddress returns when the caller may not read the real MAC. */
    private const val PLACEHOLDER_MAC = "02:00:00:00:00:00"
    private val macShape = Regex("^([0-9a-f]{2}:){5}[0-9a-f]{2}$")
    private val imeiShape = Regex("^[0-9]{14,16}$")
    private val meidShape = Regex("^[0-9A-F]{14}$")

    fun ssid(raw: String?, locationGranted: Boolean): String? {
        if (raw == null) return null
        if (!locationGranted) return UNKNOWN_SSID
        val name = raw.removeSurrounding("\"")
        if (name.isEmpty() || name == UNKNOWN_SSID) return UNKNOWN_SSID
        return name.takeIf { it.toByteArray(Charsets.UTF_8).size <= 32 }
    }

    fun mac(raw: String?): String? =
        raw?.lowercase()?.takeIf { macShape.matches(it) && it != PLACEHOLDER_MAC }

    fun imei(raw: String?): String? = raw?.trim()?.takeIf { imeiShape.matches(it) }

    fun meid(raw: String?): String? = raw?.trim()?.uppercase()?.takeIf { meidShape.matches(it) }

    fun signalDbm(raw: Int?): Int? = raw?.takeIf { it in -150..0 }

    fun carrier(raw: String?): String? = raw?.trim()?.takeIf { it.isNotEmpty() }?.take(64)
}
