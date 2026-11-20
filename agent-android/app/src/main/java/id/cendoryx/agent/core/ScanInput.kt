package id.cendoryx.agent.core

/**
 * Scan-first Shift Login (design-system §8, ADR 0009): turns a barcode delivered by a
 * scanner broadcast into an Employee ID candidate. Vendor-neutral by construction — it only
 * reads well-known extra names, so a Zebra (DataWedge intent output), a Honeywell (intent
 * wedge) or any scanner configured to broadcast [ACTION] works, and a device without a
 * scanner simply never sends one (keyboard-wedge scanners type into the field instead).
 */
object ScanInput {
    /** Broadcast action the scanner profile is configured to send. */
    const val ACTION = "id.cendoryx.agent.SCAN"

    /** Extra names tried in order: Zebra DataWedge, Honeywell, then a generic name. */
    val EXTRA_KEYS = listOf("com.symbol.datawedge.data_string", "data", "barcode")

    /**
     * The first non-blank value among [EXTRA_KEYS], with scanner framing removed (control
     * characters such as CR/LF/GS suffixes) and surrounding whitespace trimmed. Null when
     * nothing usable arrived; validation of the ID itself stays with [ShiftEvents].
     */
    fun employeeIdFrom(extra: (String) -> String?): String? {
        for (key in EXTRA_KEYS) {
            val raw = extra(key) ?: continue
            val cleaned = raw.filterNot { it.isISOControl() }.trim()
            if (cleaned.isNotEmpty()) return cleaned
        }
        return null
    }
}
