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

    /**
     * Only the wake pipe asks for a stop. A dead tun (POLLERR/HUP/NVAL) is an error: it backs
     * off, ends as a failed run and is restarted.
     */
    fun pollOutcome(wakeRevents: Int, tunRevents: Int, fatalMask: Int, readMask: Int): PollOutcome = when {
        wakeRevents != 0 -> PollOutcome.STOP
        tunRevents and fatalMask != 0 -> PollOutcome.ERROR
        tunRevents and readMask != 0 -> PollOutcome.READABLE
        else -> PollOutcome.IDLE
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

/**
 * Pure-JVM lifecycle and restart guard for [id.cendoryx.agent.sync.DnsFilterVpnService].
 * Callers hold their own lock around state transitions so start, teardown, late establish(),
 * and delayed error-retry attempts are serialized by generation number.
 */
class DnsFilterSupervisor {
    sealed class FinishAction {
        object Ignored : FinishAction()
        object Stopped : FinishAction()
        data class Retry(val retryGen: Int, val delayMs: Long) : FinishAction()
    }

    private var running = false
    private var generation = 0
    private var scheduledRetryGen: Int? = null
    private var restartAttempts = 0

    fun isRunning(): Boolean = running

    fun currentGeneration(): Int = generation

    fun beginStart(): Int? {
        if (running) return null
        scheduledRetryGen = null
        running = true
        generation++
        return generation
    }

    fun beginRetry(expectedRetryGen: Int): Int? {
        if (running || generation != expectedRetryGen || scheduledRetryGen != expectedRetryGen) {
            return null
        }
        scheduledRetryGen = null
        running = true
        return generation
    }

    fun canAttach(gen: Int): Boolean = running && generation == gen

    fun finish(gen: Int, failed: Boolean, ruleActive: Boolean, elapsedMs: Long): FinishAction {
        if (generation != gen) return FinishAction.Ignored
        running = false
        scheduledRetryGen = null
        if (!failed || !ruleActive) {
            restartAttempts = 0
            return FinishAction.Stopped
        }
        if (elapsedMs >= STABLE_RUN_MS) {
            restartAttempts = 0
        }
        restartAttempts++
        val delayMs = restartDelayMs(restartAttempts)
        generation++
        scheduledRetryGen = generation
        return FinishAction.Retry(retryGen = generation, delayMs = delayMs)
    }

    fun cancel(): Boolean {
        val hadWork = running || scheduledRetryGen != null
        generation++
        running = false
        scheduledRetryGen = null
        restartAttempts = 0
        return hadWork
    }

    companion object {
        const val STABLE_RUN_MS = 60_000L
        val RESTART_DELAYS_MS = longArrayOf(5_000L, 30_000L, 300_000L)

        fun restartDelayMs(attempt: Int): Long {
            val idx = (attempt - 1).coerceIn(0, RESTART_DELAYS_MS.lastIndex)
            return RESTART_DELAYS_MS[idx]
        }
    }
}
