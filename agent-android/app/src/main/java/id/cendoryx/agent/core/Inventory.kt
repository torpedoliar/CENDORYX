package id.cendoryx.agent.core

/** Universal kiosk application categories supported by PR 1. */
object KioskCategory {
    const val CAMERA = "camera"
    const val GALLERY = "gallery"
    const val NOTES = "notes"
    const val CALCULATOR = "calculator"
    const val CLOCK = "clock"
    const val BROWSER = "browser"
    const val FILES = "files"

    val ALL = listOf(CAMERA, GALLERY, NOTES, CALCULATOR, CLOCK, BROWSER, FILES)
}

/** One installed package as the inventory reports it (roadmap Fase 1). */
data class InstalledApp(
    val packageName: String,
    val versionName: String,
    val versionCode: Long,
    val system: Boolean,
    val label: String = "",
    val launchable: Boolean = false,
    val categories: List<String> = emptyList(),
    val defaultCategories: List<String> = emptyList(),
)

/**
 * When to send the inventory again. The agent reports a full snapshot on the first sync
 * after enrollment, when the list or category metadata changes, or periodically before the
 * server's 24-hour freshness window expires (18 hours gives a 6-hour safety buffer against
 * WorkManager/Doze jitter and clock drift).
 */
object InventoryReport {
    const val REFRESH_INTERVAL_MS = 18L * 60 * 60 * 1000
    const val MIN_INTERVAL_MS = REFRESH_INTERVAL_MS

    fun isDue(
        reportedAtEpochMs: Long?,
        lastHash: String?,
        currentHash: String,
        nowEpochMs: Long,
        refreshIntervalMs: Long = REFRESH_INTERVAL_MS,
    ): Boolean {
        if (reportedAtEpochMs == null || reportedAtEpochMs <= 0L) return true
        if (lastHash.isNullOrBlank() || lastHash != currentHash) return true
        return nowEpochMs - reportedAtEpochMs >= refreshIntervalMs
    }

    /** Order-independent fingerprint of a snapshot including category & launchability metadata. */
    fun hashOf(apps: List<InstalledApp>): String {
        val sb = StringBuilder("v2|")
        for (app in apps.sortedBy { it.packageName }) {
            sb.append(app.packageName).append('=').append(app.versionCode)
                .append('@').append(app.versionName)
                .append('|').append(app.label)
                .append('|').append(app.launchable)
                .append('|').append(app.categories.sorted().joinToString(","))
                .append('|').append(app.defaultCategories.sorted().joinToString(","))
                .append(';')
        }
        return sha256(sb.toString())
    }

    private fun sha256(text: String): String {
        val digest = java.security.MessageDigest.getInstance("SHA-256")
        return digest.digest(text.toByteArray(Charsets.UTF_8)).joinToString("") { b ->
            val v = b.toInt() and 0xFF
            "0123456789abcdef"[v ushr 4].toString() + "0123456789abcdef"[v and 0xF]
        }
    }
}
