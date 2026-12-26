package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DoorbellLoopTest {
    private val now = 1_000_000L

    @Test fun reasonsTriggerSyncNowWithoutGrowingHoldOnEarlyWake() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.SUCCESS,
                reasons = listOf("command"),
                cursor = "c-2",
                elapsedSeconds = 3,
                holdSeconds = 90,
                lastGoodSeconds = 60,
                lockedUntilEpochMs = 0L,
                failureStreak = 3,
                nowEpochMs = now,
            ),
        )
        assertTrue(action is DoorbellLoop.NextAction.SyncNow)
        val sync = action as DoorbellLoop.NextAction.SyncNow
        assertEquals("c-2", sync.cursorToSave)
        assertEquals(90, sync.nextHoldSeconds)
        assertEquals(60, sync.lastGoodSeconds)
        assertEquals(0L, sync.lockedUntilEpochMs)
    }

    @Test fun emptyCompletedHoldGrowsAndReholdsWithoutSync() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.SUCCESS,
                reasons = emptyList(),
                cursor = "c-1",
                elapsedSeconds = 88,
                holdSeconds = 90,
                lastGoodSeconds = 60,
                lockedUntilEpochMs = now + 5000L,
                failureStreak = 2,
                nowEpochMs = now,
            ),
        )
        assertTrue(action is DoorbellLoop.NextAction.HoldAgain)
        val hold = action as DoorbellLoop.NextAction.HoldAgain
        assertEquals("c-1", hold.cursorToSave)
        assertEquals(120, hold.nextHoldSeconds)
        assertEquals(120, hold.lastGoodSeconds)
        assertEquals(0L, hold.lockedUntilEpochMs)
    }

    @Test fun emptyEarlySuccessRevertsLocksAndBacksOffInsteadOfBusyLoop() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.SUCCESS,
                reasons = emptyList(),
                cursor = "c-bad",
                elapsedSeconds = 1,
                holdSeconds = 180,
                lastGoodSeconds = 90,
                lockedUntilEpochMs = 0L,
                failureStreak = 0,
                nowEpochMs = now,
            ),
            random = { 1.0 },
        )
        assertTrue(action is DoorbellLoop.NextAction.Backoff)
        val backoff = action as DoorbellLoop.NextAction.Backoff
        assertEquals(2_000L, backoff.delayMs)
        assertEquals(1, backoff.nextFailureStreak)
        assertEquals(90, backoff.nextHoldSeconds)
        assertEquals(now + Doorbell.LOCK_HOURS * 3_600_000L, backoff.lockedUntilEpochMs)
    }

    @Test fun unauthorizedVerifiesViaLockedRunOnceThenBackoffInsteadOfStoppingDirectly() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.UNAUTHORIZED,
                failureStreak = 1,
                nowEpochMs = now,
            ),
            random = { 1.0 },
        )
        assertTrue(action is DoorbellLoop.NextAction.VerifyAuthThenBackoff)
        val verify = action as DoorbellLoop.NextAction.VerifyAuthThenBackoff
        assertEquals(4_000L, verify.delayMs)
        assertEquals(2, verify.nextFailureStreak)
    }

    @Test fun backoffUsesEqualJitterFromBackoffPolicy() {
        assertEquals(1_000L, DoorbellLoop.backoffDelayMs(0, random = { 0.0 }))
        assertEquals(2_000L, DoorbellLoop.backoffDelayMs(0, random = { 1.0 }))
        assertEquals(2_000L, DoorbellLoop.backoffDelayMs(1, random = { 0.0 }))
        assertEquals(4_000L, DoorbellLoop.backoffDelayMs(1, random = { 1.0 }))
        assertEquals(150_000L, DoorbellLoop.backoffDelayMs(8, random = { 0.0 }))
        assertEquals(300_000L, DoorbellLoop.backoffDelayMs(8, random = { 1.0 }))
        assertEquals(300_000L, DoorbellLoop.backoffDelayMs(20, random = { 1.0 }))
    }

    @Test fun networkLostWaitsForCallbackWithoutLockingHoldForSixHours() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.NETWORK_LOST,
                holdSeconds = 270,
                lastGoodSeconds = 270,
                lockedUntilEpochMs = 0L,
                nowEpochMs = now,
            ),
        )
        assertEquals(DoorbellLoop.NextAction.WaitForNetwork, action)
    }

    @Test fun errorWithNetworkAvailableRevertsLocksAndExponentiallyBacksOffTo300() {
        val e0 = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.ERROR,
                elapsedSeconds = 4,
                holdSeconds = 270,
                lastGoodSeconds = 120,
                lockedUntilEpochMs = 0L,
                failureStreak = 0,
                nowEpochMs = now,
            ),
            random = { 1.0 },
        ) as DoorbellLoop.NextAction.Backoff
        assertEquals(2_000L, e0.delayMs)
        assertEquals(120, e0.nextHoldSeconds)
        assertEquals(now + Doorbell.LOCK_HOURS * 3_600_000L, e0.lockedUntilEpochMs)

        assertEquals(4_000L, DoorbellLoop.backoffDelayMs(1, random = { 1.0 }))
        assertEquals(300_000L, DoorbellLoop.backoffDelayMs(8, random = { 1.0 }))
        assertEquals(300_000L, DoorbellLoop.backoffDelayMs(20, random = { 1.0 }))
    }

    @Test fun wokenUsesJitteredBackoffWithoutLockingHold() {
        val action = DoorbellLoop.decide(
            DoorbellLoop.SignalStep(
                outcome = DoorbellLoop.SignalOutcome.WOKEN,
                holdSeconds = 270,
                lastGoodSeconds = 270,
                lockedUntilEpochMs = 0L,
                failureStreak = 4,
                nowEpochMs = now,
            ),
            random = { 0.0 },
        )
        assertTrue(action is DoorbellLoop.NextAction.Backoff)
        val wait = action as DoorbellLoop.NextAction.Backoff
        assertEquals(1_000L, wait.delayMs)
        assertEquals(270, wait.nextHoldSeconds)
        assertEquals(270, wait.lastGoodSeconds)
        assertEquals(0L, wait.lockedUntilEpochMs)
    }

    @Test fun drainSyncLoopsForSevenCommandsInBatchesOfFiveThenStops() {
        val batches = ArrayDeque(listOf(true to 5, true to 2))
        val res = DoorbellLoop.drainSync(runSyncOnce = { batches.removeFirst() })
        assertTrue(res.ok)
        assertFalse(res.stopService)
        assertEquals(2, res.passes)
        assertTrue(batches.isEmpty())
    }

    @Test fun drainSyncStopsWithoutSavingCursorOnFailure() {
        val res = DoorbellLoop.drainSync(runSyncOnce = { false to 5 })
        assertFalse(res.ok)
        assertFalse(res.stopService)
        assertEquals(1, res.passes)
    }
}
