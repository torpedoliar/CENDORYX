package id.cendoryx.agent.sync

import android.app.Application
import android.os.PowerManager
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowPowerManager
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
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

    @Test fun runWithLocationWakeLockHoldsPartialWakeLockAndReleasesAfterWork() {
        val app = RuntimeEnvironment.getApplication()
        var heldDuringFetch = false
        var heldDuringStore = false
        var heldDuringSend = false

        val result = AgentSync.runWithLocationWakeLock(app) {
            val wl = ShadowPowerManager.getLatestWakeLock()
            heldDuringFetch = wl != null && wl.isHeld
            heldDuringStore = wl != null && wl.isHeld
            heldDuringSend = wl != null && wl.isHeld
            "sent"
        }

        val wl = ShadowPowerManager.getLatestWakeLock()
        assertNotNull("location collection must acquire a wake lock", wl)
        assertEquals("sent", result)
        assertTrue(heldDuringFetch)
        assertTrue(heldDuringStore)
        assertTrue(heldDuringSend)
        assertFalse("wake lock must be released after location send finishes", wl.isHeld)
        val shadow = shadowOf(wl)
        assertFalse(shadow.isReferenceCounted)
        assertEquals(AgentSync.LOCATION_WAKELOCK_TAG, shadow.tag)
        assertEquals(1, shadow.timesHeld)
        assertTrue(AgentSync.LOCATION_WAKELOCK_TIMEOUT_MS > 0L)
    }

    @Test fun runWithLocationWakeLockReleasesEvenWhenBlockThrows() {
        val app = RuntimeEnvironment.getApplication()
        var caught = false
        try {
            AgentSync.runWithLocationWakeLock(app) {
                val wl = ShadowPowerManager.getLatestWakeLock()
                assertNotNull(wl)
                assertTrue(wl.isHeld)
                throw IllegalStateException("gps boom")
            }
        } catch (_: IllegalStateException) {
            caught = true
        }

        assertTrue(caught)
        val wl = ShadowPowerManager.getLatestWakeLock()
        assertNotNull(wl)
        assertFalse("wake lock must always be released on failure", wl.isHeld)
    }

    @Test fun locationEventCarriesTheTimeOfTheFixNotOfTheSend() {
        val now = 1_800_000_000_000L
        val elapsed = 10_000_000_000_000L
        // A last-known point taken 50 minutes ago is stamped 50 minutes ago.
        assertEquals(now - 50 * 60_000L, AgentSync.fixTimeMillis(now, elapsed, elapsed - 50 * 60_000_000_000L))
        assertEquals(now, AgentSync.fixTimeMillis(now, elapsed, elapsed))
        // A provider that gives no monotonic stamp, or one from the future, falls back to now.
        assertEquals(now, AgentSync.fixTimeMillis(now, elapsed, 0L))
        assertEquals(now, AgentSync.fixTimeMillis(now, elapsed, elapsed + 5_000_000_000L))
    }
}
