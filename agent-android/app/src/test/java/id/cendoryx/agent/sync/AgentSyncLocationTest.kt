package id.cendoryx.agent.sync

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

class AgentSyncLocationTest {
    @Test fun shouldStartRespectsPolicyInFlightAndCooldown() {
        assertFalse(AgentSync.shouldStartLocationCollection(policyOn = false, inFlight = false, lastAttemptElapsedMs = 0L, nowElapsedMs = 10_000L))
        assertFalse(AgentSync.shouldStartLocationCollection(policyOn = true, inFlight = true, lastAttemptElapsedMs = 0L, nowElapsedMs = 10_000L))
        assertTrue(AgentSync.shouldStartLocationCollection(policyOn = true, inFlight = false, lastAttemptElapsedMs = 0L, nowElapsedMs = 10_000L))
        assertFalse(AgentSync.shouldStartLocationCollection(policyOn = true, inFlight = false, lastAttemptElapsedMs = 10_000L, nowElapsedMs = 10_000L + 59_999L))
        assertTrue(AgentSync.shouldStartLocationCollection(policyOn = true, inFlight = false, lastAttemptElapsedMs = 10_000L, nowElapsedMs = 10_000L + 60_000L))
        // Clock reset/rewind (now < lastAttempt) allows collection instead of locking out forever.
        assertTrue(AgentSync.shouldStartLocationCollection(policyOn = true, inFlight = false, lastAttemptElapsedMs = 50_000L, nowElapsedMs = 1_000L))
    }

    @Test fun scheduleLocationCollectionReturnsImmediatelyWithoutBlockingCaller() {
        val executor = Executors.newSingleThreadExecutor()
        val inFlight = AtomicBoolean(false)
        val lastAttempt = AtomicLong(0L)
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val runs = AtomicInteger(0)

        try {
            val t0 = System.nanoTime()
            val first = AgentSync.scheduleLocationCollection(
                policyOn = true,
                nowElapsedMs = 100_000L,
                executor = executor,
                inFlight = inFlight,
                lastAttemptElapsedMs = lastAttempt,
            ) {
                runs.incrementAndGet()
                started.countDown()
                release.await(5, TimeUnit.SECONDS)
            }
            val elapsedMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0)

            assertTrue(first)
            assertTrue("caller must not block waiting for location fix (took ${elapsedMs}ms)", elapsedMs < 500L)
            assertTrue(started.await(2, TimeUnit.SECONDS))

            // Second call while first is still waiting for GPS must not enqueue another wait.
            val second = AgentSync.scheduleLocationCollection(
                policyOn = true,
                nowElapsedMs = 200_000L,
                executor = executor,
                inFlight = inFlight,
                lastAttemptElapsedMs = lastAttempt,
            ) { runs.incrementAndGet() }
            assertFalse(second)

            release.countDown()
            // Wait for finally block to clear inFlight.
            val deadline = System.currentTimeMillis() + 2_000L
            while (inFlight.get() && System.currentTimeMillis() < deadline) Thread.sleep(10)
            assertFalse(inFlight.get())
            assertEquals(1, runs.get())
        } finally {
            release.countDown()
            executor.shutdownNow()
        }
    }
}
