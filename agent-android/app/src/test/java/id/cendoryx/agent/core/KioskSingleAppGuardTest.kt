package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class KioskSingleAppGuardTest {
    private val pkg = "com.example.pos"

    @Test fun threeRapidReturnsWithinWindowEnterSixtySecondBackoff() {
        var state = KioskSingleAppGuard.State()

        // Launch 1 + return 0.5s later -> count 1
        state = KioskSingleAppGuard.onLaunch(state, pkg, nowMs = 5_000L)
        val r1 = KioskSingleAppGuard.onResume(state, pkg, nowMs = 5_500L)
        assertFalse(r1.enteredBackoff)
        assertEquals(0L, r1.remainingBackoffMs)
        assertEquals(1, r1.state.rapidReturnCount)

        // Launch 2 + return 0.5s later -> count 2
        state = KioskSingleAppGuard.onLaunch(r1.state, pkg, nowMs = 10_500L)
        val r2 = KioskSingleAppGuard.onResume(state, pkg, nowMs = 11_000L)
        assertFalse(r2.enteredBackoff)
        assertEquals(0L, r2.remainingBackoffMs)
        assertEquals(2, r2.state.rapidReturnCount)

        // Launch 3 + return 0.5s later -> enters 60s backoff
        state = KioskSingleAppGuard.onLaunch(r2.state, pkg, nowMs = 16_000L)
        val r3 = KioskSingleAppGuard.onResume(state, pkg, nowMs = 16_500L)
        assertTrue(r3.enteredBackoff)
        assertEquals(KioskSingleAppGuard.CRASH_BACKOFF_MS, r3.remainingBackoffMs)
        assertTrue(KioskSingleAppGuard.isInBackoff(r3.state, pkg, nowMs = 20_000L))
        assertEquals(56_500L, KioskSingleAppGuard.remainingBackoffMs(r3.state, pkg, nowMs = 20_000L))

        // After 60s backoff expires -> resumes cleanly
        val after = KioskSingleAppGuard.onResume(r3.state, pkg, nowMs = 16_500L + KioskSingleAppGuard.CRASH_BACKOFF_MS)
        assertFalse(after.enteredBackoff)
        assertEquals(0L, after.remainingBackoffMs)
        assertEquals(0, after.state.rapidReturnCount)
        assertFalse(KioskSingleAppGuard.isInBackoff(after.state, pkg, nowMs = 16_500L + KioskSingleAppGuard.CRASH_BACKOFF_MS))
    }

    @Test fun crashingFlagStaysSetAcrossBackoffExpiryUntilAppSurvivesTenSeconds() {
        var state = KioskSingleAppGuard.State()
        // 3 rapid crashes -> backoff + crashing
        for (i in 0..2) {
            state = KioskSingleAppGuard.onLaunch(state, pkg, nowMs = 1_000L + i * 5_000L)
            state = KioskSingleAppGuard.onResume(state, pkg, nowMs = 1_500L + i * 5_000L).state
        }
        assertTrue(KioskSingleAppGuard.isInBackoff(state, pkg, nowMs = 12_000L))
        // Backoff expired at 71_500, retry runs, but crashes again at 72_000 -> must stay crashing.
        val afterExpiry = KioskSingleAppGuard.onResume(state, pkg, nowMs = 71_500L)
        assertEquals(0L, afterExpiry.remainingBackoffMs)
        val retryLaunch = KioskSingleAppGuard.onLaunch(afterExpiry.state, pkg, nowMs = 76_500L)
        val json = retryLaunch.toJson()
        assertTrue(json.contains("\"crashing\":true"))
        val retryCrash = KioskSingleAppGuard.onResume(retryLaunch, pkg, nowMs = 77_000L)
        assertTrue(retryCrash.state.toJson().contains("\"crashing\":true"))
        // Clock jumped backwards 10 hours -> remaining backoff clamped to <= 60s.
        assertEquals(
            KioskSingleAppGuard.CRASH_BACKOFF_MS,
            KioskSingleAppGuard.remainingBackoffMs(state, pkg, nowMs = 0L),
        )
        // onLaunch while in backoff must NOT clear backoff.
        val blockedLaunch = KioskSingleAppGuard.onLaunch(state, pkg, nowMs = 20_000L)
        assertTrue(KioskSingleAppGuard.isInBackoff(blockedLaunch, pkg, nowMs = 20_000L))
        // Once app survives >10s -> crashing clears.
        val healthy = KioskSingleAppGuard.onResume(retryLaunch, pkg, nowMs = 87_000L)
        assertFalse(healthy.state.toJson().contains("\"crashing\":true"))
    }

    @Test fun normalRunLongerThanWindowResetsCrashStreak() {
        var state = KioskSingleAppGuard.onLaunch(KioskSingleAppGuard.State(), pkg, nowMs = 1_000L)
        state = KioskSingleAppGuard.onResume(state, pkg, nowMs = 1_500L).state
        state = KioskSingleAppGuard.onLaunch(state, pkg, nowMs = 6_500L)
        state = KioskSingleAppGuard.onResume(state, pkg, nowMs = 7_000L).state
        assertEquals(2, state.rapidReturnCount)

        // User worked in the app for 30s and pressed Back -> resets count.
        state = KioskSingleAppGuard.onLaunch(state, pkg, nowMs = 12_000L)
        val r = KioskSingleAppGuard.onResume(state, pkg, nowMs = 42_000L)
        assertFalse(r.enteredBackoff)
        assertEquals(0, r.state.rapidReturnCount)
    }

    @Test fun packageChangeAndLaunchFailureAndJsonRoundTrip() {
        var state = KioskSingleAppGuard.State()
        repeat(2) { i ->
            val f = KioskSingleAppGuard.onLaunchFailed(state, pkg, nowMs = 1_000L + i * 1_000L)
            assertFalse(f.enteredBackoff)
            state = f.state
        }
        val f3 = KioskSingleAppGuard.onLaunchFailed(state, pkg, nowMs = 3_000L)
        assertTrue(f3.enteredBackoff)

        val roundTripped = KioskSingleAppGuard.State.fromJson(f3.state.toJson())
        assertEquals(f3.state, roundTripped)

        // Different package resets cleanly.
        val other = KioskSingleAppGuard.onResume(roundTripped, "com.other.app", nowMs = 4_000L)
        assertFalse(other.enteredBackoff)
        assertEquals(0L, other.remainingBackoffMs)
        assertEquals("com.other.app", other.state.packageName)

        // Corrupt JSON never crashes.
        assertEquals(KioskSingleAppGuard.State(), KioskSingleAppGuard.State.fromJson("{not-json"))
    }
}
