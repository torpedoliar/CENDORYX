package id.cendoryx.agent.core

/**
 * Exponential backoff with **equal jitter**.
 *
 * Attempt 0 is the first retry. The upper bound doubles from [baseMs] and stops at
 * [maxMs]; the delay is drawn uniformly from [upper/2, upper], so a retry never fires
 * immediately (no thundering herd after an outage) and never exceeds the cap. The cap is
 * what keeps a device with no coverage from waking the radio more often than the policy
 * allows (ADR 0035, ADR 0031).
 */
class BackoffPolicy(
    val baseMs: Long = 1_000,
    val maxMs: Long = 5 * 60_000,
    val maxAttempts: Int = 5,
) {
    init {
        require(baseMs > 0) { "baseMs must be positive" }
        require(maxMs >= baseMs) { "maxMs must not be below baseMs" }
        require(maxAttempts >= 1) { "maxAttempts must be at least 1" }
    }

    /** Upper bound of the delay for a 0-based [attempt], capped at [maxMs]. */
    fun upperBoundMs(attempt: Int): Long {
        require(attempt >= 0) { "attempt must not be negative" }
        var bound = baseMs
        var i = 0
        while (i < attempt) {
            if (bound >= maxMs) return maxMs
            // Compare before multiplying so a large attempt cannot overflow.
            bound = if (bound > maxMs / 2) maxMs else bound * 2
            i++
        }
        return minOf(bound, maxMs)
    }

    /** Delay for a 0-based [attempt]; [random] must return [0.0, 1.0]. */
    fun delayMs(attempt: Int, random: () -> Double): Long {
        val upper = upperBoundMs(attempt)
        val lower = upper / 2
        val span = upper - lower
        val jitter = (span * random().coerceIn(0.0, 1.0)).toLong().coerceIn(0L, span)
        return lower + jitter
    }

    /** True when another attempt is allowed after 0-based [attempt] failed. */
    fun shouldRetry(attempt: Int): Boolean {
        require(attempt >= 0) { "attempt must not be negative" }
        return attempt + 1 < maxAttempts
    }
}

/**
 * Bounded retry loop around a single blocking operation. The operation returns an outcome;
 * [isRetryable] decides whether another attempt is worth the backoff. The final attempt's
 * outcome is always returned (the caller inspects it, the loop never throws on exhaustion).
 */
class Retrier(
    private val policy: BackoffPolicy = BackoffPolicy(),
    private val random: () -> Double = { Math.random() },
    private val sleep: (Long) -> Unit = { ms -> Thread.sleep(ms) },
) {
    fun <T : Any> run(operation: (attempt: Int) -> T, isRetryable: (T) -> Boolean): T {
        var attempt = 0
        while (true) {
            val result = operation(attempt)
            if (!isRetryable(result) || !policy.shouldRetry(attempt)) return result
            sleep(policy.delayMs(attempt, random))
            attempt++
        }
    }
}
