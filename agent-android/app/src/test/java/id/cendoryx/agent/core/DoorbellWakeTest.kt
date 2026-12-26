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
        val handle = DoorbellWake.attach(Closeable { closed++ })
        assertTrue(handle != null)
        DoorbellWake.wake()
        assertEquals(1, closed)
        DoorbellWake.detach(handle)
        assertTrue(DoorbellWake.consumeLastHoldWoken())
        assertFalse("last-hold wake flag is consumed once", DoorbellWake.consumeLastHoldWoken())
        assertTrue(DoorbellWake.consume())
        assertFalse("a wake is consumed exactly once", DoorbellWake.consume())
    }

    @Test fun aPendingWakeRefusesTheNextHold() {
        DoorbellWake.wake()
        var closed = 0
        assertTrue(DoorbellWake.attach(Closeable { closed++ }) == null)
        assertEquals(0, closed)
        assertTrue(DoorbellWake.consume())
        val next = DoorbellWake.attach(Closeable { closed++ })
        assertTrue("after consuming, holds are allowed again", next != null)
        DoorbellWake.detach(next)
    }

    @Test fun aDetachedHoldIsNotClosedByALaterWakeAndDoesNotStealIt() {
        var closed = 0
        val handle = DoorbellWake.attach(Closeable { closed++ })
        assertTrue(handle != null)
        DoorbellWake.detach(handle)
        DoorbellWake.wake()
        assertEquals(0, closed)
        assertFalse("network drop before a later wake must not look woken", DoorbellWake.consumeLastHoldWoken())
        assertTrue("later wake remains pending", DoorbellWake.consume())
    }

    @Test fun staleDetachDoesNotClearNewerInFlightHold() {
        var oldClosed = 0
        var newClosed = 0
        val oldHandle = DoorbellWake.attach(Closeable { oldClosed++ })
        val newHandle = DoorbellWake.attach(Closeable { newClosed++ })
        DoorbellWake.detach(oldHandle)
        DoorbellWake.wake()
        assertEquals(0, oldClosed)
        assertEquals(1, newClosed)
        DoorbellWake.detach(newHandle)
        assertTrue(DoorbellWake.consumeLastHoldWoken())
    }
}
