package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BackoffTest {
    private val policy = BackoffPolicy(baseMs = 1_000, maxMs = 10_000, maxAttempts = 10)

    @Test fun upperBoundDoublesFromBaseAndCapsAtMax() {
        assertEquals(1_000L, policy.upperBoundMs(0))
        assertEquals(2_000L, policy.upperBoundMs(1))
        assertEquals(4_000L, policy.upperBoundMs(2))
        assertEquals(8_000L, policy.upperBoundMs(3))
        assertEquals(10_000L, policy.upperBoundMs(4))
        assertEquals(10_000L, policy.upperBoundMs(5))
        // A huge attempt must not overflow into a negative delay.
        assertEquals(10_000L, policy.upperBoundMs(200))
    }

    @Test fun delayStaysInsideEqualJitterBounds() {
        for (attempt in 0..6) {
            val upper = policy.upperBoundMs(attempt)
            val lower = upper / 2
            assertEquals(lower, policy.delayMs(attempt) { 0.0 })
            assertEquals(upper, policy.delayMs(attempt) { 1.0 })
            for (r in listOf(0.1, 0.25, 0.5, 0.75, 0.99)) {
                val delay = policy.delayMs(attempt) { r }
                assertTrue("attempt $attempt r=$r delay=$delay < $lower", delay >= lower)
                assertTrue("attempt $attempt r=$r delay=$delay > $upper", delay <= upper)
            }
        }
    }

    @Test fun delayNeverExceedsCapEvenWhenRandomIsOutOfRange() {
        assertEquals(10_000L, policy.delayMs(9) { 1.0 })
        assertEquals(5_000L, policy.delayMs(9) { 0.0 })
        assertEquals(5_000L, policy.delayMs(9) { -5.0 })
        assertEquals(10_000L, policy.delayMs(9) { 5.0 })
    }

    @Test fun shouldRetryAllowsExactlyMaxAttempts() {
        val three = BackoffPolicy(baseMs = 10, maxMs = 10, maxAttempts = 3)
        assertTrue(three.shouldRetry(0))
        assertTrue(three.shouldRetry(1))
        assertFalse(three.shouldRetry(2))
        assertFalse(BackoffPolicy(maxAttempts = 1).shouldRetry(0))
    }

    @Test fun policyRejectsImpossibleBounds() {
        for (build in listOf<() -> BackoffPolicy>(
            { BackoffPolicy(baseMs = 0) },
            { BackoffPolicy(baseMs = 10, maxMs = 5) },
            { BackoffPolicy(maxAttempts = 0) },
        )) {
            var threw = false
            try {
                build()
            } catch (e: IllegalArgumentException) {
                threw = true
            }
            assertTrue("policy must reject invalid bounds", threw)
        }
    }

    @Test fun retrierStopsAtMaxAttemptsAndSleepsBetween() {
        val sleeps = mutableListOf<Long>()
        val retrier = Retrier(
            BackoffPolicy(baseMs = 100, maxMs = 1_000, maxAttempts = 3),
            random = { 1.0 },
            sleep = { sleeps += it },
        )
        var attempts = 0
        val result = retrier.run({ attempts++; "retry" }, { it == "retry" })
        assertEquals("retry", result)
        assertEquals(3, attempts)
        assertEquals(listOf(100L, 200L), sleeps)
    }

    @Test fun retrierReturnsFirstNonRetryableOutcomeWithoutSleeping() {
        val sleeps = mutableListOf<Long>()
        val retrier = Retrier(BackoffPolicy(baseMs = 100, maxMs = 1_000, maxAttempts = 5), random = { 1.0 }, sleep = { sleeps += it })
        var attempts = 0
        val result = retrier.run({ attempts++; "done" }, { it == "retry" })
        assertEquals("done", result)
        assertEquals(1, attempts)
        assertTrue(sleeps.isEmpty())
    }
}
