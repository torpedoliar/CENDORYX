package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AckLedgerTest {
    @Test fun remembersRecordedIds() {
        val ledger = AckLedger()
        assertFalse(ledger.contains("c-1"))
        ledger.record("c-1")
        assertTrue(ledger.contains("c-1"))
        assertEquals(1, ledger.size)
    }

    @Test fun recordingTheSameIdTwiceDoesNotGrowTheLedger() {
        val ledger = AckLedger()
        ledger.record("c-1")
        ledger.record("c-1")
        assertEquals(1, ledger.size)
        assertEquals(listOf("c-1"), ledger.snapshot())
    }

    @Test fun evictsOldestIdOnceCapacityIsReached() {
        val ledger = AckLedger(capacity = 2)
        ledger.record("a")
        ledger.record("b")
        ledger.record("c")
        assertFalse("a must be evicted first", ledger.contains("a"))
        assertTrue(ledger.contains("b"))
        assertTrue(ledger.contains("c"))
        assertEquals(2, ledger.size)
        assertEquals(listOf("b", "c"), ledger.snapshot())
    }

    @Test fun restoresFromSnapshotOldestFirst() {
        val first = AckLedger(capacity = 3)
        first.record("a")
        first.record("b")
        val restored = AckLedger(capacity = 3, initial = first.snapshot())
        assertTrue(restored.contains("a"))
        assertTrue(restored.contains("b"))
        restored.record("c")
        restored.record("d")
        assertFalse("restored order decides eviction", restored.contains("a"))
        assertTrue(restored.contains("d"))
    }

    @Test fun ignoresBlankIds() {
        val ledger = AckLedger()
        ledger.record("")
        assertEquals(0, ledger.size)
        assertFalse(ledger.contains(""))
    }

    @Test fun rejectsNonPositiveCapacity() {
        var threw = false
        try {
            AckLedger(capacity = 0)
        } catch (e: IllegalArgumentException) {
            threw = true
        }
        assertTrue(threw)
    }
}
