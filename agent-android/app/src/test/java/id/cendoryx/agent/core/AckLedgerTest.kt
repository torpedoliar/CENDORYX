package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AckLedgerTest {
    @Test fun remembersRecordedIdsWithTheirOutcome() {
        val ledger = AckLedger()
        assertFalse(ledger.contains("c-1"))
        ledger.record("c-1", "succeeded")
        assertTrue(ledger.contains("c-1"))
        assertEquals("succeeded", ledger.outcomeOf("c-1"))
        assertEquals(1, ledger.size)
    }

    @Test fun recordingTheSameIdTwiceKeepsTheNewestOutcome() {
        val ledger = AckLedger()
        ledger.record("c-1", "succeeded")
        ledger.record("c-1", "failed")
        assertEquals(1, ledger.size)
        assertEquals("failed", ledger.outcomeOf("c-1"))
        assertEquals(mapOf("c-1" to AckOutcome(AckOutcome.FAILED, null)), ledger.snapshot())
    }

    @Test fun evictsOldestIdOnceCapacityIsReached() {
        val ledger = AckLedger(capacity = 2)
        ledger.record("a", "succeeded")
        ledger.record("b", "failed")
        ledger.record("c", "succeeded")
        assertFalse("a must be evicted first", ledger.contains("a"))
        assertTrue(ledger.contains("b"))
        assertTrue(ledger.contains("c"))
        assertEquals(2, ledger.size)
    }

    @Test fun restoresFromSnapshotOldestFirst() {
        val first = AckLedger(capacity = 3)
        first.record("a", "succeeded")
        first.record("b", "failed")
        val restored = AckLedger(capacity = 3, initial = first.snapshot())
        assertTrue(restored.contains("a"))
        assertEquals("failed", restored.outcomeOf("b"))
        restored.record("c", "succeeded")
        restored.record("d", "succeeded")
        assertFalse("restored order decides eviction", restored.contains("a"))
        assertTrue(restored.contains("d"))
    }

    @Test fun ignoresBlankIds() {
        val ledger = AckLedger()
        ledger.record("", "succeeded")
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
