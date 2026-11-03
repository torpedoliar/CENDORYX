package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

/** Doorbell adaptive hold and the outbox queue (agent-v1 §5/§8, ADR 0031/0044). */
class DoorbellTest {

    // ---- adaptive hold ------------------------------------------------------------------

    @Test fun holdGrowsByThirtyPerCompletedHoldUpToTheCap() {
        var now = 1_000_000L
        var hold = Doorbell.START_HOLD_SECONDS
        var lastGood = hold
        repeat(10) {
            hold = Doorbell.nextHold(hold, completedNormally = true, lockedUntilEpochMs = 0, nowEpochMs = now, lastGoodSeconds = lastGood)
            lastGood = hold
        }
        assertEquals(Doorbell.MAX_HOLD_SECONDS, hold)
    }

    @Test fun anEarlyDropRevertsAndLocksForSixHours() {
        val now = 1_000_000L
        val lockUntil = now + Doorbell.LOCK_HOURS * 3_600_000L
        // Inside the lock the hold stays at the last good value, never grows.
        val hold = Doorbell.nextHold(270, completedNormally = false, lockedUntilEpochMs = lockUntil, nowEpochMs = now, lastGoodSeconds = 120)
        assertEquals(120, hold)
        assertTrue(Doorbell.isLocked(lockUntil, now))
        assertTrue(!Doorbell.isLocked(lockUntil, lockUntil + 1))
    }

    @Test fun anEarlyDropWithoutALockFallsBackToTheLastGoodValue() {
        val hold = Doorbell.nextHold(270, completedNormally = false, lockedUntilEpochMs = 0, nowEpochMs = 1_000_000L, lastGoodSeconds = 90)
        assertEquals(90, hold)
    }

    // ---- outbox queue -------------------------------------------------------------------

    @get:Rule val tmp = TemporaryFolder()

    private fun outbox(max: Int = 50_000): EventOutbox = EventOutbox(java.io.File(tmp.root, "outbox.jsonl"), maxEvents = max)

    @Test fun appendsWithMonotonicSequencesAndSurvivesAReopen() {
        val box = outbox()
        val now = System.currentTimeMillis()
        box.append("policy_applied", mapOf("version" to 1L, "state" to "applied"), now)
        box.append("agent_lifecycle", mapOf("event" to "rekeyed"), now + 1)
        val reopened = outbox()
        val all = reopened.snapshot()
        assertEquals(listOf(0L, 1L), all.map { it.sequence })
        assertEquals("policy_applied", all[0].kind)
        assertEquals(mapOf("event" to "rekeyed"), all[1].payload)
    }

    @Test fun removeAckedDropsOnlyTheNamedEvents() {
        val box = outbox()
        val now = System.currentTimeMillis()
        val a = box.append("policy_applied", mapOf("version" to 1L, "state" to "applied"), now)
        val b = box.append("agent_lifecycle", mapOf("event" to "rekeyed"), now + 1)
        box.removeAcked(setOf(a.clientEventId))
        val left = box.snapshot()
        assertEquals(listOf(b.clientEventId), left.map { it.clientEventId })
        // The next append continues the sequence: removal must not reset the counter.
        val c = box.append("agent_lifecycle", mapOf("event" to "started"), 3_000L)
        assertEquals(2L, c.sequence)
    }

    @Test fun aCorruptFileReadsAsEmptyAndTheNextAppendHealsIt() {
        val file = java.io.File(tmp.root, "outbox.jsonl")
        file.writeText("this is not json\n")
        val box = outbox()
        assertEquals(0, box.size())
        box.append("agent_lifecycle", mapOf("event" to "started"), System.currentTimeMillis())
        assertEquals(1, box.size())
    }

    @Test fun eventsPastTheirTtlAreDroppedOnRead() {
        val box = outbox()
        box.append("agent_lifecycle", mapOf("event" to "old"), System.currentTimeMillis() - 31L * 24 * 60 * 60 * 1000)
        box.append("agent_lifecycle", mapOf("event" to "new"), System.currentTimeMillis())
        assertEquals(listOf("new"), box.snapshot().map { (it.payload["event"] as String) })
    }

    @Test fun trimmingPrefersDroppingTheOldestLifecycleTelemetry() {
        val box = outbox(max = 2)
        val now = System.currentTimeMillis()
        box.append("policy_applied", mapOf("version" to 1L, "state" to "applied"), now)
        box.append("agent_lifecycle", mapOf("event" to "started"), now + 1)
        box.append("policy_applied", mapOf("version" to 2L, "state" to "applied"), now + 2)
        val left = box.snapshot()
        assertTrue(left.size <= 2)
        assertTrue(left.any { it.kind == "policy_applied" })
        // A forced drop is recorded as one lifecycle event with the count (agent-v1 §8).
        val overflow = left.filter { it.payload["event"] == "outbox_overflow" }
        assertEquals(1, overflow.size)
        assertEquals(1L, overflow[0].payload["count"])
    }

    @Test fun theOverflowNoteDoesNotRecurseOrEvictItself() {
        val box = outbox(max = 1)
        val now = System.currentTimeMillis()
        box.append("policy_applied", mapOf("version" to 1L, "state" to "applied"), now)
        box.append("policy_applied", mapOf("version" to 2L, "state" to "applied"), now + 1)
        val left = box.snapshot()
        assertEquals(1, left.size)
        assertEquals("outbox_overflow", left[0].payload["event"])
    }

    // ---- wire ---------------------------------------------------------------------------

    @Test fun signalRequestCarriesCursorHoldAndItsOwnTimeout() {
        val req = AgentWire.signal("https://mdm.example", "tok", "cur-1", 270, "ua/1")
        assertEquals("https://mdm.example" + AgentWire.SIGNAL_PATH, req.url)
        assertEquals("Bearer tok", req.headers["Authorization"])
        assertTrue(req.body.contains("\"cursor\""))
        assertTrue(req.body.contains("\"hold_seconds\":270"))
        assertEquals((270 + 30) * 1000, req.readTimeoutOverrideMs)
    }

    @Test fun interpretSignalReadsReasonsAndCursor() {
        val res = AgentWire.interpretSignal(HttpResponse(200, """{"reasons":["new_commands"],"cursor":"c2"}"""))
        assertTrue(res is AgentResponse.Success)
        val reply = (res as AgentResponse.Success).value
        assertEquals(listOf("new_commands"), reply.reasons)
        assertEquals("c2", reply.cursor)
        assertTrue(AgentWire.interpretSignal(HttpResponse(401, "{}")) is AgentResponse.Unauthorized)
        assertTrue(AgentWire.interpretSignal(HttpResponse(503, "{}")) is AgentResponse.Retryable)
    }

    @Test fun uploadBatchIsOrderedAndTheInterpreterMapsDispositions() {
        val box = outbox()
        val now = System.currentTimeMillis()
        val a = box.append("policy_applied", mapOf("version" to 1L, "state" to "applied"), now)
        val b = box.append("agent_lifecycle", mapOf("event" to "rekeyed"), now + 1)
        val req = AgentWire.uploadEvents("https://mdm.example", "tok", listOf(a, b), "ua/1")
        assertTrue(req.body.contains("\"sequence\":0"))
        assertTrue(req.body.contains("\"occurred_at\""))
        val res = AgentWire.interpretUpload(
            HttpResponse(200, """{"results":[{"client_event_id":"${a.clientEventId}","disposition":"ACCEPTED"},
                {"client_event_id":"${b.clientEventId}","disposition":"DUPLICATE"}]}""".replace("\n", "")),
        )
        val list = (res as AgentResponse.Success).value
        assertEquals(listOf("ACCEPTED", "DUPLICATE"), list.map { it.disposition })
        assertTrue(list.all { it.isRemovable() })
        assertTrue(AgentWire.interpretUpload(HttpResponse(500, "{}")) is AgentResponse.Retryable)
    }
}
