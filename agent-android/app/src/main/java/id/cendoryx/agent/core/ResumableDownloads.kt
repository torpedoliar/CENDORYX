package id.cendoryx.agent.core

import java.io.File
import java.io.IOException

/**
 * Shared state for resumable APK and file downloads (server Range + If-Range strong ETag).
 * Partials live under a dedicated directory keyed by lowercase SHA-256 so a changed release
 * never splices bytes from an older build.
 */
object ResumableDownloads {
    const val PARTIAL_MAX_AGE_MS = 24L * 60 * 60 * 1000L
    const val PARTIAL_MAX_TOTAL_BYTES = 200L * 1024 * 1024L

    private val SHA256_HEX = Regex("^[0-9a-f]{64}$")
    private val CONTENT_RANGE = Regex("^bytes (\\d+)-(\\d+)/(\\d+|\\*)$")

    data class ContentRange(
        val start: Long,
        val end: Long,
        val completeLength: Long?,
    )

    fun normalizeSha256(sha256: String?): String? {
        val candidate = sha256?.trim()?.lowercase() ?: return null
        return candidate.takeIf { SHA256_HEX.matches(it) }
    }

    fun partialFile(dir: File, sha256: String): File? {
        val normalized = normalizeSha256(sha256) ?: return null
        return File(dir, "$normalized.part")
    }

    fun parseContentRange(header: String?): ContentRange? {
        val match = CONTENT_RANGE.matchEntire(header?.trim() ?: return null) ?: return null
        val start = match.groupValues[1].toLongOrNull() ?: return null
        val end = match.groupValues[2].toLongOrNull() ?: return null
        if (end < start) return null
        val totalToken = match.groupValues[3]
        val complete = if (totalToken == "*") {
            null
        } else {
            val total = totalToken.toLongOrNull() ?: return null
            if (end >= total) return null
            total
        }
        return ContentRange(start, end, complete)
    }

    /**
     * Validates a 206 Partial Content response before appending to [offset] bytes on disk.
     * Returns null when the range or optional server SHA-256 does not match the partial.
     */
    fun validatePartialResponse(
        offset: Long,
        maxBytes: Long,
        expectedSha: String,
        contentRangeHeader: String?,
        serverShaHeader: String?,
    ): ContentRange? {
        val range = parseContentRange(contentRangeHeader) ?: return null
        if (range.start != offset) return null
        if (range.completeLength != null && range.completeLength > maxBytes) return null
        if (!serverShaHeader.isNullOrBlank() && !serverShaHeader.trim().equals(expectedSha, ignoreCase = true)) {
            return null
        }
        return range
    }

    /** Deletes expired/empty partials and trims oldest others beyond [PARTIAL_MAX_TOTAL_BYTES]. */
    fun prune(dir: File, exclude: File? = null, nowMs: Long = System.currentTimeMillis()) {
        if (!dir.isDirectory) return
        val excludePath = exclude?.absolutePath
        val others = dir.listFiles { f -> f.isFile && f.name.endsWith(".part") && f.absolutePath != excludePath }
            ?: return
        val kept = mutableListOf<File>()
        for (file in others) {
            val age = nowMs - file.lastModified()
            if (file.length() <= 0L || age > PARTIAL_MAX_AGE_MS) {
                file.delete()
            } else {
                kept += file
            }
        }
        var totalBytes = kept.sumOf { it.length() }
        if (totalBytes > PARTIAL_MAX_TOTAL_BYTES) {
            for (file in kept.sortedBy { it.lastModified() }) {
                if (totalBytes <= PARTIAL_MAX_TOTAL_BYTES) break
                val size = file.length()
                if (file.delete()) totalBytes -= size
            }
        }
    }

    /** Moves a verified partial into [dest], falling back to copy+delete across filesystems. */
    @Throws(IOException::class)
    fun moveIntoPlace(source: File, dest: File) {
        dest.parentFile?.let { parent ->
            if (!parent.exists() && !parent.mkdirs()) {
                throw IOException("could not create destination directory")
            }
        }
        if (dest.exists() && !dest.delete()) {
            throw IOException("could not replace destination file")
        }
        if (source.renameTo(dest)) return
        val expectedLength = source.length()
        try {
            source.inputStream().use { input ->
                dest.outputStream().use { output ->
                    input.copyTo(output)
                }
            }
            if (dest.length() != expectedLength) {
                throw IOException("copied file size mismatch")
            }
        } catch (e: IOException) {
            dest.delete()
            throw e
        }
        source.delete()
    }
}
