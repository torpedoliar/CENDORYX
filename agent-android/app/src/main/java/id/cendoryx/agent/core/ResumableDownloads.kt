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
    const val DOWNLOAD_RETRY_BASE_MS = 2_000L
    const val DOWNLOAD_RETRY_MAX_MS = 20_000L
    const val DOWNLOAD_MAX_STALL_RETRIES = 10
    const val DOWNLOAD_MAX_TOTAL_ATTEMPTS = 40
    const val DOWNLOAD_MAX_TOTAL_WAIT_MS = 150_000L
    // Measured since the first failure: ride out ~2 min outages (e.g. brief Wi-Fi drops)
    // before failing and leaving the partial on disk. Urgent commands run off this lane.
    const val DOWNLOAD_RETRY_DEADLINE_MS = 120_000L

    private val SHA256_HEX = Regex("^[0-9a-f]{64}$")
    private val CONTENT_RANGE = Regex("^bytes (\\d+)-(\\d+)/(\\d+|\\*)$")
    private val PERMANENT_HTTP_ERROR = Regex("\\bHTTP\\s+(400|401|403|404|405|410|414|415|422)\\b")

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

    /** Only transient network/server drops retry inside a command; auth, 404, hash, and size fail fast. */
    fun isRetryableDownload(response: AgentResponse<Unit>): Boolean {
        if (response !is AgentResponse.Retryable) return false
        val reason = response.reason
        if (reason.contains("exceeds the size bound", ignoreCase = true)) return false
        if (reason.contains("hash mismatch", ignoreCase = true)) return false
        if (PERMANENT_HTTP_ERROR.containsMatchIn(reason)) return false
        return true
    }

    /**
     * Retries interrupted downloads within one command while bounding total wait so other
     * commands behind it in SyncEngine's sequential loop are not starved.
     */
    fun downloadWithRetry(
        progressBytes: () -> Long,
        sleep: (Long) -> Unit = Thread::sleep,
        nowMs: () -> Long = { System.nanoTime() / 1_000_000L },
        baseDelayMs: Long = DOWNLOAD_RETRY_BASE_MS,
        maxDelayMs: Long = DOWNLOAD_RETRY_MAX_MS,
        maxStallRetries: Int = DOWNLOAD_MAX_STALL_RETRIES,
        maxTotalAttempts: Int = DOWNLOAD_MAX_TOTAL_ATTEMPTS,
        maxTotalWaitMs: Long = DOWNLOAD_MAX_TOTAL_WAIT_MS,
        maxRetryElapsedMs: Long = DOWNLOAD_RETRY_DEADLINE_MS,
        attempt: () -> AgentResponse<Unit>,
    ): AgentResponse<Unit> {
        var attempts = 0
        var consecutiveStalls = 0
        var waitedMs = 0L
        var firstFailureAtMs: Long? = null
        while (true) {
            val before = progressBytes()
            val result = attempt()
            attempts++
            if (!isRetryableDownload(result)) return result
            val failure = result as AgentResponse.Retryable
            val failedAt = nowMs()
            val firstFailure = firstFailureAtMs ?: failedAt.also { firstFailureAtMs = it }
            val elapsedSinceFirstFailure = (failedAt - firstFailure).coerceAtLeast(0L)
            val after = progressBytes()
            val delayMs = if (after > before) {
                consecutiveStalls = 0
                baseDelayMs
            } else {
                consecutiveStalls++
                if (consecutiveStalls > maxStallRetries) {
                    return AgentResponse.Retryable(failure.status, "${failure.reason} (no progress after $attempts attempts)")
                }
                minOf(maxDelayMs, baseDelayMs shl (consecutiveStalls - 1))
            }
            if (attempts >= maxTotalAttempts) {
                return AgentResponse.Retryable(failure.status, "${failure.reason} (stopped after $attempts attempts)")
            }
            if (elapsedSinceFirstFailure + delayMs >= maxRetryElapsedMs) {
                return AgentResponse.Retryable(failure.status, "${failure.reason} (retry deadline reached after $attempts attempts)")
            }
            if (waitedMs + delayMs > maxTotalWaitMs) {
                return AgentResponse.Retryable(failure.status, "${failure.reason} (wait budget reached after $attempts attempts)")
            }
            try {
                sleep(delayMs)
            } catch (_: InterruptedException) {
                Thread.currentThread().interrupt()
                return failure
            }
            waitedMs += delayMs
            if ((nowMs() - firstFailure).coerceAtLeast(0L) >= maxRetryElapsedMs) {
                return AgentResponse.Retryable(failure.status, "${failure.reason} (retry deadline reached after $attempts attempts)")
            }
        }
    }
}
