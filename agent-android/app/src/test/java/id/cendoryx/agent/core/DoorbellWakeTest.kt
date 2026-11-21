package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.Closeable

/** A local wake must cut a running hold once, and a pending wake must skip the next hold. */
class DoorbellWakeTest {
    @Before fun clean() {
        DoorbellWake.detach()
        DoorbellWake.consume()
    }

    @Test fun wakeClosesTheInFlightHoldAndIsConsumedOnce() {
        var closed = 0
        assertTrue(DoorbellWake.attach(Closeable { closed++ }))
        DoorbellWake.wake()
        assertEquals(1, closed)
        assertTrue(DoorbellWake.consume())
        assertFalse("a wake is consumed exactly once", DoorbellWake.consume())
    }

    @Test fun aPendingWakeRefusesTheNextHold() {
        DoorbellWake.wake()
        var closed = 0
        assertFalse(DoorbellWake.attach(Closeable { closed++ }))
        assertEquals(0, closed)
        assertTrue(DoorbellWake.consume())
        assertTrue("after consuming, holds are allowed again", DoorbellWake.attach(Closeable { closed++ }))
    }

    @Test fun aDetachedHoldIsNotClosedByALaterWake() {
        var closed = 0
        assertTrue(DoorbellWake.attach(Closeable { closed++ }))
        DoorbellWake.detach()
        DoorbellWake.wake()
        assertEquals(0, closed)
    }
}
