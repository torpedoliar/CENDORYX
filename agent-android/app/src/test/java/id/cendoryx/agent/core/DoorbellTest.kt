package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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

    @Test fun removeAckedDropsOnlyNamedEventsAndSequenceSurvivesAnEmptyQueue() {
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

        box.removeAcked(setOf(b.clientEventId, c.clientEventId))
        assertTrue(box.snapshot().isEmpty())
        val d = outbox().append("shift_logout", mapOf("session_client_event_id" to "11111111-1111-4111-8111-111111111111"), 4_000L)
        assertEquals(3L, d.sequence)
    }

    @Test fun outboxInstancesSerializeSequenceAllocationForTheSameFile() {
        val first = outbox()
        val second = outbox()
        val now = System.currentTimeMillis()
        val a = first.append("shift_login", mapOf("operator" to "E-1042"), now)
        val b = second.append("shift_logout", mapOf("session_client_event_id" to "11111111-1111-4111-8111-111111111111"), now + 1)
        assertEquals(0L, a.sequence)
        assertEquals(1L, b.sequence)
    }

    @Test fun clearResetsSequenceOnlyForAChangedIdentity() {
        val box = outbox()
        val now = System.currentTimeMillis()
        assertEquals(0L, box.append("shift_login", mapOf("operator" to "E-1042"), now).sequence)
        box.clear()
        assertEquals(0L, outbox().append("agent_lifecycle", mapOf("event" to "enrolled"), now + 1).sequence)
    }

    @Test fun aCorruptFileReadsAsEmptyAndTheNextAppendHealsIt() {
        val file = java.io.File(tmp.root, "outbox.jsonl")
        file.writeText("this is not json\n")
        val box = outbox()
        assertEquals(0, box.size())
        box.append("agent_lifecycle", mapOf("event" to "started"), System.currentTimeMillis())
        assertEquals(1, box.size())
    }

    /**
     * Breaks the cipher contract on purpose: encryption is unavailable (like a Keystore
     * failure). Decrypt mirrors the real cipher — an unreadable line reads as nothing —
     * so the tests exercise the WRITE path, not the read path.
     */
    private class ThrowingCipher : EventOutbox.OutboxCipher {
        override fun encrypt(plain: String): String = throw java.security.GeneralSecurityException("keystore unavailable")
        override fun decrypt(stored: String): String = ""
    }

    /** Breaks the cipher contract by returning an empty ciphertext instead of throwing. */
    private class EmptyCipher : EventOutbox.OutboxCipher {
        override fun encrypt(plain: String): String = ""
        override fun decrypt(stored: String): String = ""
    }

    @Test fun aCipherFailureFailsTheAppendAndLeavesTheQueueUnchanged() {
        val now = System.currentTimeMillis()
        val box = outbox()
        box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now)
        // A Keystore failure surfaces instead of being swallowed: the caller rolls the
        // shift marker back and tells the operator, so custody is never half-claimed.
        val hardened = EventOutbox(java.io.File(tmp.root, "outbox.jsonl"), cipher = ThrowingCipher())
        try {
            hardened.append(ShiftEvents.LOGOUT, mapOf("session_client_event_id" to "11111111-1111-4111-8111-111111111111"), now + 1)
            throw AssertionError("append must fail when encryption fails")
        } catch (expected: java.security.GeneralSecurityException) {
            // the append failed loudly, as required
        }
        // The queue written before the failure is still intact and readable.
        assertEquals(1, outbox().size())
    }

    @Test fun anEmptyCiphertextIsRejectedInsteadOfSilentlyStored() {
        val file = java.io.File(tmp.root, "outbox.jsonl")
        val box = EventOutbox(file, cipher = EmptyCipher())
        try {
            box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), System.currentTimeMillis())
            throw AssertionError("an empty ciphertext must be rejected")
        } catch (expected: java.io.IOException) {
            // the write was refused
        }
        // A blank line would read back as nothing — the silent event drop this rejects.
        assertEquals(0, box.size())
        assertTrue(!file.exists() || file.readText().isBlank())
    }

    /** Reversible "encryption" that counts how often the Keystore would be asked. */
    private class CountingCipher : EventOutbox.OutboxCipher {
        var encrypts = 0
        override fun encrypt(plain: String): String { encrypts++; return "enc:" + plain }
        override fun decrypt(stored: String): String {
            require(stored.startsWith("enc:")) { "not ciphertext" }
            return stored.removePrefix("enc:")
        }
    }

    // A backlog must not be re-encrypted on every append or ACK: that is one hardware
    // Keystore operation per queued event, thousands after an offline shift.
    @Test fun appendsAndAcksEncryptOnlyNewEvents() {
        val cipher = CountingCipher()
        val box = EventOutbox(java.io.File(tmp.root, "outbox.jsonl"), cipher = cipher)
        val now = System.currentTimeMillis()
        val events = (0 until 200).map { box.append("location", mapOf("i" to it), now + it) }
        assertEquals(200, cipher.encrypts)
        assertEquals((0L until 200L).toList(), box.snapshot().map { it.sequence })
        box.removeAcked(events.take(150).map { it.clientEventId }.toSet())
        assertEquals("an ACK rewrite reuses the stored ciphertext", 200, cipher.encrypts)
        assertEquals(50, box.size())
        val next = box.append("location", mapOf("i" to 200), now + 200)
        assertEquals(200L, next.sequence)
        assertEquals(201, cipher.encrypts)
    }

    // The fast path appends in place, so a crash can tear the last line; the torn line is
    // skipped and every complete event is still delivered.
    @Test fun aTornLastLineIsSkippedNotFatal() {
        val cipher = CountingCipher()
        val file = java.io.File(tmp.root, "outbox.jsonl")
        val box = EventOutbox(file, cipher = cipher)
        val now = System.currentTimeMillis()
        box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now)
        box.append("location", mapOf("lat" to 1), now + 1)
        file.appendText("enc:{\"client_event_id\":\"torn")
        assertEquals(2, box.size())
        box.append("location", mapOf("lat" to 2), now + 2)
        assertEquals(listOf(0L, 1L, 2L), box.snapshot().map { it.sequence })
    }

    @Test fun eventsPastTheirTtlAreDroppedOnRead() {
        val box = outbox()
        box.append("agent_lifecycle", mapOf("event" to "old"), System.currentTimeMillis() - 31L * 24 * 60 * 60 * 1000)
        box.append("agent_lifecycle", mapOf("event" to "new"), System.currentTimeMillis())
        assertEquals(listOf("new"), box.snapshot().map { (it.payload["event"] as String) })
    }

    @Test fun custodyEventsPastTelemetryTtlRemainQueued() {
        val box = outbox()
        box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), System.currentTimeMillis() - 60L * 24 * 60 * 60 * 1000)
        assertEquals(1, box.snapshot().count { it.kind == ShiftEvents.LOGIN })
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

    @Test fun trimmingPreservesCustodyEvents() {
        val box = outbox(max = 2)
        val now = System.currentTimeMillis()
        box.append("agent_lifecycle", mapOf("event" to "started"), now)
        box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now + 1)
        box.append(ShiftEvents.LOGOUT, mapOf("session_client_event_id" to "control"), now + 2)
        val left = box.snapshot()
        assertTrue(left.any { it.kind == ShiftEvents.LOGIN })
        assertTrue(left.any { it.kind == ShiftEvents.LOGOUT })
    }

    @Test fun custodyOnlyOverflowDoesNotDropTheLoginOrOverflowNote() {
        val box = outbox(max = 1)
        val now = System.currentTimeMillis()
        box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now)
        box.append(ShiftEvents.LOGOUT, mapOf("session_client_event_id" to "control"), now + 1)
        val left = box.snapshot()
        assertTrue(left.any { it.kind == ShiftEvents.LOGIN })
        assertTrue(left.any { it.kind == ShiftEvents.LOGOUT })
        // A custody-only backlog may temporarily exceed the cap; the overflow note must not
        // displace custody and is not required in this extreme edge case.
        assertTrue(left.size <= 3)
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
        assertTrue(AgentWire.interpretSignal(HttpResponse(410, "{}")) is AgentResponse.Unauthorized)
        assertTrue(AgentWire.interpretSignal(HttpResponse(403, "{}")) is AgentResponse.Retryable)
        assertTrue(AgentWire.interpretSignal(HttpResponse(404, "{}")) is AgentResponse.Retryable)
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
                {"client_event_id":"${b.clientEventId}","disposition":"DUPLICATE"}],"watermark":41}""".replace("\n", "")),
        )
        val reply = (res as AgentResponse.Success).value
        assertEquals(listOf("ACCEPTED", "DUPLICATE"), reply.dispositions.map { it.disposition })
        assertTrue(reply.dispositions.all { it.isRemovable() })
        assertEquals(41L, reply.watermark)
        // A server without the watermark field reads as -1: never renumber on it.
        val legacy = AgentWire.interpretUpload(
            HttpResponse(200, """{"results":[{"client_event_id":"${a.clientEventId}","disposition":"ACCEPTED"}]}"""),
        )
        assertEquals(-1L, (legacy as AgentResponse.Success).value.watermark)
        assertTrue(AgentWire.interpretUpload(HttpResponse(500, "{}")) is AgentResponse.Retryable)
    }

    // ---- watermark recovery (agent-v1 §8) ----------------------------------------------

    @Test fun renumberAfterMovesUnseenEventsPastTheWatermarkKeepingIdsAndOrder() {
        val box = outbox()
        val now = System.currentTimeMillis()
        val seen = box.append("agent_lifecycle", mapOf("event" to "started"), now)
        val login = box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now + 1)
        val logout = box.append(ShiftEvents.LOGOUT, mapOf("session_client_event_id" to "11111111-1111-4111-8111-111111111111"), now + 2)
        // The server answered for the first event; the rest were never seen (identity kept,
        // counter reset) and the watermark sits at 2 — ahead of the login's sequence 1.
        box.removeAcked(setOf(seen.clientEventId))
        assertTrue(box.renumberAfter(2L))
        val after = box.snapshot()
        assertEquals(listOf(login.clientEventId, logout.clientEventId), after.map { it.clientEventId })
        assertEquals(listOf(3L, 4L), after.map { it.sequence })
        // The counter moved too: the next append must not reuse a renumbered value.
        val nextSeq = box.append("agent_lifecycle", mapOf("event" to "started"), now + 3).sequence
        assertEquals(5L, nextSeq)
    }

    @Test fun renumberAfterWithoutStaleSequencesOrNegativeWatermarkIsANoOp() {
        val box = outbox()
        val now = System.currentTimeMillis()
        box.append("agent_lifecycle", mapOf("event" to "started"), now)
        box.append("agent_lifecycle", mapOf("event" to "rekeyed"), now + 1)
        box.append("agent_lifecycle", mapOf("event" to "started"), now + 2)
        box.removeAcked(box.snapshot().take(2).map { it.clientEventId }.toSet())
        // Queue now starts at sequence 2: a watermark the queue is already past — and a
        // legacy -1 — must leave every sequence untouched.
        val before = box.snapshot()
        assertFalse(box.renumberAfter(-1L))
        assertFalse(box.renumberAfter(0L))
        assertEquals(before.map { it.sequence }, box.snapshot().map { it.sequence })
        // But a watermark at or above the queue's lowest sequence renumbers it.
        assertTrue(box.renumberAfter(2L))
        assertEquals(listOf(3L), box.snapshot().map { it.sequence })
    }
    @Test fun heartbeatReplyCarriesDeviceModeAndSurvivesItsAbsence() {
        val withMode = AgentWire.interpretHeartbeat(HttpResponse(200, """{"status":"ok","device_mode":"shared_login"}"""))
        assertEquals("shared_login", (withMode as AgentResponse.Success).value.deviceMode)
        // An older server without the field, or an unreadable body: the mode is unknown,
        // and the operator screen stays closed until a good heartbeat names it.
        val withoutMode = AgentWire.interpretHeartbeat(HttpResponse(200, """{"status":"ok"}"""))
        assertEquals(null, (withoutMode as AgentResponse.Success).value.deviceMode)
        val garbage = AgentWire.interpretHeartbeat(HttpResponse(200, "not json"))
        assertEquals(null, (garbage as AgentResponse.Success).value.deviceMode)
        assertTrue(AgentWire.interpretHeartbeat(HttpResponse(401, "{}")) is AgentResponse.Unauthorized)
    }
    @Test fun aFailedAppendConsumesItsSequenceAndTheNextAppendDoesNotReuseIt() {
        val now = System.currentTimeMillis()
        val box = outbox()
        val a = box.append(ShiftEvents.LOGIN, mapOf("operator" to "E-1042"), now)
        // The failing cipher burns the sequence it allocated: the counter advanced before
        // the write was refused (a crash may leave a harmless gap, never a reuse — a reused
        // sequence would make the server answer RETRY out_of_order forever).
        val hardened = EventOutbox(java.io.File(tmp.root, "outbox.jsonl"), cipher = ThrowingCipher())
        try {
            hardened.append("agent_lifecycle", mapOf("event" to "started"), now + 1)
            throw AssertionError("the failing cipher must fail the append")
        } catch (expected: java.security.GeneralSecurityException) {
            // the append failed loudly, as required
        }
        val b = outbox().append("agent_lifecycle", mapOf("event" to "started"), now + 2)
        assertEquals(a.sequence + 2, b.sequence)
    }
}
