package id.cendoryx.agent.core

/** One installed package as the inventory reports it (roadmap Fase 1). */
data class InstalledApp(
    val packageName: String,
    val versionName: String,
    val versionCode: Long,
    val system: Boolean,
)

/**
 * When to send the inventory again. The agent reports a full snapshot on the first sync
 * after enrollment, then only when the list changed or a day has passed — package lists are
 * large and stable, and every report costs a request.
 */
object InventoryReport {
    const val MIN_INTERVAL_MS = 24L * 60 * 60 * 1000

    fun isDue(reportedAtEpochMs: Long?, lastHash: String?, currentHash: String, nowEpochMs: Long): Boolean {
        if (reportedAtEpochMs == null || reportedAtEpochMs <= 0L) return true
        if (lastHash.isNullOrBlank() || lastHash != currentHash) return true
        return nowEpochMs - reportedAtEpochMs >= MIN_INTERVAL_MS
    }

    /** Order-independent fingerprint of a snapshot: package + version, sorted by package. */
    fun hashOf(apps: List<InstalledApp>): String {
        val sb = StringBuilder()
        for (app in apps.sortedBy { it.packageName }) {
            sb.append(app.packageName).append('=').append(app.versionCode)
                .append('@').append(app.versionName).append(';')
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
