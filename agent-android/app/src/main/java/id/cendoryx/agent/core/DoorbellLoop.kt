package id.cendoryx.agent.core

/**
 * Pure JVM decision logic and drain runner for the HeartbeatService doorbell loop (A2, ADR 0035 §3).
 */
object DoorbellLoop {
    const val CLAIM_BATCH_LIMIT = 5
    const val MAX_DRAIN_PASSES = 20
    const val BACKOFF_MIN_SECONDS = 2
    const val BACKOFF_MAX_SECONDS = 300
    const val WAKE_RETRY_SECONDS = 2

    enum class SignalOutcome { SUCCESS, UNAUTHORIZED, WOKEN, NETWORK_LOST, ERROR }

    data class SignalStep(
        val outcome: SignalOutcome,
        val reasons: List<String> = emptyList(),
        val cursor: String? = null,
        val elapsedSeconds: Long = 0,
        val holdSeconds: Int = Doorbell.START_HOLD_SECONDS,
        val lastGoodSeconds: Int = Doorbell.START_HOLD_SECONDS,
        val lockedUntilEpochMs: Long = 0L,
        val failureStreak: Int = 0,
        val nowEpochMs: Long = 0L,
    )

    sealed class NextAction {
        data class HoldAgain(
            val cursorToSave: String?,
            val nextHoldSeconds: Int,
            val lastGoodSeconds: Int,
            val lockedUntilEpochMs: Long,
        ) : NextAction()

        data class SyncNow(
            val cursorToSave: String?,
            val nextHoldSeconds: Int,
            val lastGoodSeconds: Int,
            val lockedUntilEpochMs: Long,
        ) : NextAction()

        object WaitForNetwork : NextAction()

        data class Backoff(
            val delaySeconds: Int,
            val nextFailureStreak: Int,
            val nextHoldSeconds: Int,
            val lastGoodSeconds: Int,
            val lockedUntilEpochMs: Long,
        ) : NextAction()

        object StopService : NextAction()
    }

    data class SyncDrainResult(val ok: Boolean, val stopService: Boolean, val passes: Int)

    fun backoffSeconds(failureStreak: Int): Int =
        minOf(BACKOFF_MIN_SECONDS shl failureStreak.coerceIn(0, 8), BACKOFF_MAX_SECONDS)

    fun decide(step: SignalStep): NextAction = when (step.outcome) {
        SignalOutcome.UNAUTHORIZED -> NextAction.StopService
        SignalOutcome.NETWORK_LOST -> NextAction.WaitForNetwork
        SignalOutcome.WOKEN -> NextAction.Backoff(
            delaySeconds = WAKE_RETRY_SECONDS,
            nextFailureStreak = step.failureStreak,
            nextHoldSeconds = step.holdSeconds,
            lastGoodSeconds = step.lastGoodSeconds,
            lockedUntilEpochMs = step.lockedUntilEpochMs,
        )
        SignalOutcome.ERROR -> {
            val nextHold = Doorbell.nextHold(
                currentSeconds = step.holdSeconds,
                completedNormally = false,
                lockedUntilEpochMs = step.lockedUntilEpochMs,
                nowEpochMs = step.nowEpochMs,
                lastGoodSeconds = step.lastGoodSeconds,
            )
            val lockUntil = step.nowEpochMs + Doorbell.LOCK_HOURS * 3_600_000L
            NextAction.Backoff(
                delaySeconds = backoffSeconds(step.failureStreak),
                nextFailureStreak = step.failureStreak + 1,
                nextHoldSeconds = nextHold,
                lastGoodSeconds = step.lastGoodSeconds,
                lockedUntilEpochMs = lockUntil,
            )
        }
        SignalOutcome.SUCCESS -> {
            val completed = step.elapsedSeconds >= step.holdSeconds - 5
            if (step.reasons.isNotEmpty()) {
                val nextHold = if (completed) {
                    Doorbell.nextHold(step.holdSeconds, true, step.lockedUntilEpochMs, step.nowEpochMs, step.lastGoodSeconds)
                } else step.holdSeconds
                val nextLastGood = if (completed) nextHold else step.lastGoodSeconds
                val nextLock = if (completed) 0L else step.lockedUntilEpochMs
                NextAction.SyncNow(
                    cursorToSave = step.cursor,
                    nextHoldSeconds = nextHold,
                    lastGoodSeconds = nextLastGood,
                    lockedUntilEpochMs = nextLock,
                )
            } else if (completed) {
                val nextHold = Doorbell.nextHold(step.holdSeconds, true, step.lockedUntilEpochMs, step.nowEpochMs, step.lastGoodSeconds)
                NextAction.HoldAgain(
                    cursorToSave = step.cursor,
                    nextHoldSeconds = nextHold,
                    lastGoodSeconds = nextHold,
                    lockedUntilEpochMs = 0L,
                )
            } else {
                // Early empty 200 (proxy/server cut the hold without reasons): revert, lock, and back off
                // so a misbehaving proxy can never turn the doorbell loop into a busy spin.
                val nextHold = Doorbell.nextHold(step.holdSeconds, false, step.lockedUntilEpochMs, step.nowEpochMs, step.lastGoodSeconds)
                val lockUntil = step.nowEpochMs + Doorbell.LOCK_HOURS * 3_600_000L
                NextAction.Backoff(
                    delaySeconds = backoffSeconds(step.failureStreak),
                    nextFailureStreak = step.failureStreak + 1,
                    nextHoldSeconds = nextHold,
                    lastGoodSeconds = step.lastGoodSeconds,
                    lockedUntilEpochMs = lockUntil,
                )
            }
        }
    }

    fun drainSync(
        runSyncOnce: () -> Pair<Boolean, Int>,
        isUnauthorized: () -> Boolean = { false },
        maxPasses: Int = MAX_DRAIN_PASSES,
    ): SyncDrainResult {
        var passes = 0
        while (passes < maxPasses) {
            passes++
            val (ok, claimed) = runSyncOnce()
            if (isUnauthorized()) {
                return SyncDrainResult(ok = false, stopService = true, passes = passes)
            }
            if (!ok) {
                return SyncDrainResult(ok = false, stopService = false, passes = passes)
            }
            if (claimed < CLAIM_BATCH_LIMIT) {
                return SyncDrainResult(ok = true, stopService = false, passes = passes)
            }
        }
        return SyncDrainResult(ok = true, stopService = false, passes = passes)
    }
}
