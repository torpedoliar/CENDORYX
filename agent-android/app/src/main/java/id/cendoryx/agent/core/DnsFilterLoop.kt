package id.cendoryx.agent.core

/**
 * Pure-JVM tunnel read loop for [id.cendoryx.agent.sync.DnsFilterVpnService].
 * Waiting happens in [poll] (backed by Os.poll with a wake pipe on Android), so an idle
 * tunnel uses no CPU, shutdown wakes immediately without relying on fd close interrupting
 * a blocking read, and persistent errors back off and exit instead of spinning.
 */
object DnsFilterLoop {
    const val MAX_CONSECUTIVE_ERRORS = 5
    const val MAX_CONSECUTIVE_EMPTY_READS = 5
    const val ERROR_BACKOFF_BASE_MS = 50L
    const val ERROR_BACKOFF_MAX_MS = 1_000L

    enum class PollOutcome {
        IDLE,
        READABLE,
        STOP,
        ERROR,
    }

    enum class ExitReason {
        STOPPED,
        EOF,
        TOO_MANY_ERRORS,
    }

    fun backoffDelayMs(attempt: Int): Long {
        val shift = (attempt - 1).coerceIn(0, 10)
        return minOf(ERROR_BACKOFF_MAX_MS, ERROR_BACKOFF_BASE_MS shl shift)
    }

    fun run(
        isRunning: () -> Boolean,
        poll: () -> PollOutcome,
        read: () -> Int,
        onPacket: (Int) -> Unit,
        sleep: (Long) -> Unit = { Thread.sleep(it) },
    ): ExitReason {
        var consecutiveErrors = 0
        var consecutiveEmptyReads = 0
        while (isRunning()) {
            when (poll()) {
                PollOutcome.STOP -> return ExitReason.STOPPED
                PollOutcome.IDLE -> continue
                PollOutcome.ERROR -> {
                    if (!isRunning()) return ExitReason.STOPPED
                    consecutiveErrors++
                    if (consecutiveErrors >= MAX_CONSECUTIVE_ERRORS) return ExitReason.TOO_MANY_ERRORS
                    if (!sleepQuietly(sleep, backoffDelayMs(consecutiveErrors))) return ExitReason.STOPPED
                    continue
                }
                PollOutcome.READABLE -> {}
            }
            if (!isRunning()) return ExitReason.STOPPED
            val n = try {
                read()
            } catch (e: Exception) {
                if (!isRunning()) return ExitReason.STOPPED
                consecutiveErrors++
                if (consecutiveErrors >= MAX_CONSECUTIVE_ERRORS) return ExitReason.TOO_MANY_ERRORS
                if (!sleepQuietly(sleep, backoffDelayMs(consecutiveErrors))) return ExitReason.STOPPED
                continue
            }
            if (n < 0) return ExitReason.EOF
            if (n == 0) {
                consecutiveEmptyReads++
                if (consecutiveEmptyReads >= MAX_CONSECUTIVE_EMPTY_READS) return ExitReason.TOO_MANY_ERRORS
                if (!sleepQuietly(sleep, backoffDelayMs(consecutiveEmptyReads))) return ExitReason.STOPPED
                continue
            }
            consecutiveErrors = 0
            consecutiveEmptyReads = 0
            onPacket(n)
        }
        return ExitReason.STOPPED
    }

    private fun sleepQuietly(sleep: (Long) -> Unit, delayMs: Long): Boolean = try {
        sleep(delayMs)
        true
    } catch (_: InterruptedException) {
        Thread.currentThread().interrupt()
        false
    }
}
