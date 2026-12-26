package id.cendoryx.agent.core

/**
 * Pure state machine for single-app kiosk auto-launch and crash-loop protection (ADR 0049):
 *  - Auto-launches the target app after [AUTO_LAUNCH_DELAY_MS] (giving a technician 5s to tap
 *    the header 5x for the exit PIN after Back or restart).
 *  - Retries every [UPDATE_RETRY_MS] while the package is temporarily unavailable (updating).
 *  - If the app returns to the launcher [CRASH_THRESHOLD] times in a row within
 *    [CRASH_WINDOW_MS] of launch, enters a [CRASH_BACKOFF_MS] pause and reports
 *    `kiosk_app_crashing` instead of spinning forever.
 */
object KioskSingleAppGuard {
    const val AUTO_LAUNCH_DELAY_MS = 5_000L
    const val UPDATE_RETRY_MS = 2_000L
    const val CRASH_WINDOW_MS = 10_000L
    const val CRASH_THRESHOLD = 3
    const val CRASH_BACKOFF_MS = 60_000L

    data class State(
        val packageName: String? = null,
        val lastLaunchAtMs: Long = 0L,
        val rapidReturnCount: Int = 0,
        val crashBackoffUntilMs: Long = 0L,
    ) {
        fun toJson(): String = Json.encode(
            linkedMapOf<String, Any?>(
                "package_name" to packageName,
                "last_launch_at_ms" to lastLaunchAtMs,
                "rapid_return_count" to rapidReturnCount,
                "crash_backoff_until_ms" to crashBackoffUntilMs,
            ),
        )

        companion object {
            fun fromJson(raw: String?): State {
                if (raw.isNullOrBlank()) return State()
                return try {
                    val obj = Json.parseObject(raw)
                    State(
                        packageName = obj["package_name"] as? String,
                        lastLaunchAtMs = (obj["last_launch_at_ms"] as? Long) ?: (obj["last_launch_at_ms"] as? Int)?.toLong() ?: 0L,
                        rapidReturnCount = (obj["rapid_return_count"] as? Long)?.toInt() ?: (obj["rapid_return_count"] as? Int) ?: 0,
                        crashBackoffUntilMs = (obj["crash_backoff_until_ms"] as? Long) ?: (obj["crash_backoff_until_ms"] as? Int)?.toLong() ?: 0L,
                    )
                } catch (_: Exception) {
                    State()
                }
            }
        }
    }

    data class ResumeResult(
        val state: State,
        val remainingBackoffMs: Long,
        val enteredBackoff: Boolean,
    )

    fun remainingBackoffMs(state: State, packageName: String, nowMs: Long): Long =
        if (state.packageName == packageName && state.crashBackoffUntilMs > nowMs) {
            state.crashBackoffUntilMs - nowMs
        } else 0L

    fun isInBackoff(state: State, packageName: String, nowMs: Long): Boolean =
        remainingBackoffMs(state, packageName, nowMs) > 0L

    fun onResume(current: State, packageName: String, nowMs: Long): ResumeResult {
        if (current.packageName != packageName) {
            return ResumeResult(State(packageName = packageName), remainingBackoffMs = 0L, enteredBackoff = false)
        }
        if (current.crashBackoffUntilMs > nowMs) {
            return ResumeResult(current, remainingBackoffMs = current.crashBackoffUntilMs - nowMs, enteredBackoff = false)
        }
        if (current.crashBackoffUntilMs > 0L) {
            // Backoff window elapsed; start fresh.
            return ResumeResult(State(packageName = packageName), remainingBackoffMs = 0L, enteredBackoff = false)
        }
        if (current.lastLaunchAtMs <= 0L) {
            return ResumeResult(current, remainingBackoffMs = 0L, enteredBackoff = false)
        }
        val elapsed = nowMs - current.lastLaunchAtMs
        return if (elapsed in 0L..CRASH_WINDOW_MS) {
            val nextCount = current.rapidReturnCount + 1
            if (nextCount >= CRASH_THRESHOLD) {
                val next = State(
                    packageName = packageName,
                    lastLaunchAtMs = 0L,
                    rapidReturnCount = 0,
                    crashBackoffUntilMs = nowMs + CRASH_BACKOFF_MS,
                )
                ResumeResult(next, remainingBackoffMs = CRASH_BACKOFF_MS, enteredBackoff = true)
            } else {
                val next = current.copy(lastLaunchAtMs = 0L, rapidReturnCount = nextCount)
                ResumeResult(next, remainingBackoffMs = 0L, enteredBackoff = false)
            }
        } else {
            ResumeResult(State(packageName = packageName), remainingBackoffMs = 0L, enteredBackoff = false)
        }
    }

    fun onLaunch(current: State, packageName: String, nowMs: Long): State {
        val base = if (current.packageName == packageName) current else State(packageName = packageName)
        return base.copy(packageName = packageName, lastLaunchAtMs = nowMs, crashBackoffUntilMs = 0L)
    }

    fun onLaunchFailed(current: State, packageName: String, nowMs: Long): ResumeResult =
        onResume(onLaunch(current, packageName, nowMs), packageName, nowMs)
}
