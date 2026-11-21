package id.cendoryx.agent.core

import java.io.File
import java.io.IOException

/**
 * Doorbell long-poll (ADR 0031, agent-v1 §5) and the outbox event queue (agent-v1 §8,
 * ADR 0044). The hold is adaptive: start at 60 s, +30 s per completed hold up to 270 s,
 * and a connection that drops before the hold finishes reverts to the last successful
 * value and locks there for six hours — the server answers real waits, so a hold that
 * ends early is a proxy killing the connection, and hammering it would only make that
 * permanent.
 */
object Doorbell {
    const val START_HOLD_SECONDS = 60
    const val MAX_HOLD_SECONDS = 270
    const val STEP_SECONDS = 30
    const val LOCK_HOURS = 6

    /**
     * The next hold after one attempt. A completed hold (the server answered after roughly
     * the requested time) grows; an early end shrinks to the last success and locks.
     *
     * @param nowEpochMs injected for tests.
     */
    fun nextHold(
        currentSeconds: Int,
        completedNormally: Boolean,
        lockedUntilEpochMs: Long,
        nowEpochMs: Long,
        lastGoodSeconds: Int,
    ): Int {
        if (!completedNormally && lockedUntilEpochMs > nowEpochMs) return lastGoodSeconds
        if (completedNormally) {
            val grown = currentSeconds + STEP_SECONDS
            return minOf(grown, MAX_HOLD_SECONDS)
        }
        // Early end outside a lock: fall back to the last known-good hold (at least the
        // start value) — the lock itself is tracked by the caller's persisted timestamp.
        return lastGoodSeconds.coerceIn(START_HOLD_SECONDS, MAX_HOLD_SECONDS)
    }

    /** True when an early disconnect happened while the revert lock is still running. */
    fun isLocked(lockedUntilEpochMs: Long, nowEpochMs: Long): Boolean =
        lockedUntilEpochMs > nowEpochMs
}

/** The server's answer to one long-poll. Reasons are advisory; the cursor is the new state. */
data class SignalReply(val reasons: List<String>, val cursor: String) {
    override fun toString(): String = "SignalReply(reasons=" + reasons.size + ", cursor=<opaque>)"
}

/** Per-event disposition from the upload (agent-v1 §8). */
data class EventDisposition(val clientEventId: String, val disposition: String, val reason: String? = null) {
    fun isRemovable(): Boolean = disposition == "ACCEPTED" || disposition == "DUPLICATE" || disposition == "REJECTED"
}

/**
 * The upload answer: per-event dispositions plus the server's event-sequence watermark
 * (the highest sequence it has accepted for this device, agent-v1 §8). A watermark of -1
 * means the server did not say (older server) and the agent must not renumber.
 */
data class UploadReply(val dispositions: List<EventDisposition>, val watermark: Long)

/** One queued event; [sequence] is a per-device persistent monotonic counter. */
data class OutboxEvent(
    val clientEventId: String,
    val kind: String,
    val sequence: Long,
    val payload: Map<String, Any?>,
    val occurredAtEpochMs: Long,
)

/**
 * Append-only outbox storage as one JSONL file rewritten atomically on removal — a crash
 * mid-write loses at most the append that was in flight, never an acked event. Events
 * never leave the app-private directory, and the file passes through [cipher] when the
 * platform provides one (AndroidKeyStore AES on the device; none in JVM tests).
 */
class EventOutbox(
    private val file: File,
    private val cipher: OutboxCipher = OutboxCipher.NONE,
    private val maxEvents: Int = 50_000,
    private val maxAgeDays: Int = 30,
) {
    interface OutboxCipher {
        /**
         * Must throw on failure and never return an empty string: an empty stored line
         * would read back as nothing, silently dropping the event (agent-v1 §8 — a custody
         * event that vanishes is worse than a sync that fails loudly).
         */
        fun encrypt(plain: String): String
        fun decrypt(stored: String): String

        companion object {
            val NONE: OutboxCipher = object : OutboxCipher {
                override fun encrypt(plain: String): String = plain
                override fun decrypt(stored: String): String = stored
            }
        }
    }

    // WorkManager and debug receivers can construct separate EventOutbox instances for the
    // same file. A process-wide lock keeps their read/modify/write operations serialized.
    private val lock: Any = PROCESS_LOCK
    private val sequenceFile: File get() = File(file.parentFile, file.name + ".sequence")

    private fun isCustodyEvent(e: OutboxEvent): Boolean =
        e.kind == ShiftEvents.LOGIN || e.kind == ShiftEvents.LOGOUT

    /** Loads everything queued, oldest sequence first, dropping non-custody events past their TTL. */
    fun snapshot(): List<OutboxEvent> {
        synchronized(lock) {
            return readAll().asSequence()
                .filter { isCustodyEvent(it) || ageMs(it.occurredAtEpochMs) <= maxAgeDays.toLong() * 24 * 60 * 60 * 1000 }
                .sortedBy { it.sequence }
                .toList()
        }
    }

    fun size(): Int = synchronized(lock) { readAll().size }

    /**
     * Appends one event with the next sequence number, derived from the file so a crash
     * between the append and any counter write cannot duplicate or skip a number. When the
     * cap forces a drop, ONE `agent_lifecycle` event records how many went (agent-v1 §8:
     * "catat satu AGENT_LIFECYCLE_KIND_OUTBOX_OVERFLOW dengan jumlahnya").
     */
    fun append(kind: String, payload: Map<String, Any?>, occurredAtEpochMs: Long, clientEventId: String? = null): OutboxEvent {
        synchronized(lock) {
            appendFast(kind, payload, occurredAtEpochMs, clientEventId)?.let { return it }
            val all = readAll()
            // ACKed events disappear from JSONL, so keep the last allocated sequence in a
            // separate atomic file. Otherwise a drained queue would restart at zero and the
            // server would RETRY every subsequent event as out_of_order.
            val lastSequence = maxOf(readLastSequence(), all.maxOfOrNull { it.sequence } ?: -1L)
            check(lastSequence < Long.MAX_VALUE) { "event sequence exhausted" }
            val nextSeq = lastSequence + 1
            val event = OutboxEvent(
                clientEventId = clientEventId ?: java.util.UUID.randomUUID().toString(),
                kind = kind,
                sequence = nextSeq,
                payload = payload,
                occurredAtEpochMs = occurredAtEpochMs,
            )
            val (trimmed, dropped) = trimToLimit(all + event)
            val overflow = if (dropped > 0) {
                OutboxEvent(
                    clientEventId = java.util.UUID.randomUUID().toString(),
                    kind = "agent_lifecycle",
                    sequence = nextSeq + 1,
                    payload = mapOf("event" to "outbox_overflow", "count" to dropped),
                    occurredAtEpochMs = occurredAtEpochMs,
                )
            } else null
            // Persist the sequence first: a crash can create a harmless gap, but can never
            // reuse a sequence that may already have reached the server.
            writeLastSequence(overflow?.sequence ?: event.sequence)
            writeAll(if (overflow == null) trimmed else fitWithOverflow(trimmed + overflow))
            return event
        }
    }

    /** Empties the queue and restarts sequencing when the device identity changes. */
    fun clear() {
        synchronized(lock) {
            if (file.exists()) writeAll(emptyList())
            if (sequenceFile.exists() && !sequenceFile.delete()) throw IOException("outbox sequence reset failed")
        }
    }

    /**
     * Recovers when the server's watermark is ahead of queued sequences (agent-v1 §8):
     * the device kept its identity but its local counter fell behind (e.g. re-provisioned
     * on the same device row), so the server refuses every unseen event as out_of_order
     * forever. Events the server already answered for are gone by now (removeAcked runs
     * first); the rest keep their client_event_id (idempotency) and relative order, and
     * are renumbered contiguously past the watermark — including the ones already above
     * it, so no duplicate sequence can appear. A negative watermark (server did not say)
     * is a no-op, and the persistent counter is moved past the new numbers.
     */
    fun renumberAfter(watermark: Long): Boolean {
        if (watermark < 0) return false
        synchronized(lock) {
            val all = readAll()
            // Nothing at or below the watermark: the queue is already past it.
            if (all.none { it.sequence <= watermark }) return false
            var next = watermark + 1
            val renumbered = all.map { it.copy(sequence = next++) }
            // Counter first: the append fast path trusts it to be at or above every queued
            // sequence, so a crash between the two writes must leave it ahead, never behind.
            writeLastSequence(next - 1)
            writeAll(renumbered)
            return true
        }
    }

    /** Drops every event whose id is in [acked] (ACCEPTED/DUPLICATE/REJECTED). */
    fun removeAcked(acked: Set<String>) {
        if (acked.isEmpty()) return
        synchronized(lock) {
            // Rewrites keep every surviving line's ciphertext as stored: re-encrypting the whole
            // backlog through the Keystore on every ACK cost one hardware operation per queued
            // event (thousands on a device that was offline for a shift).
            val stored = readStored()
            val kept = stored.filter { it.first.clientEventId !in acked }
            if (kept.size != stored.size) writeLines(kept.map { it.second })
        }
    }

    /**
     * The overflow rule of agent-v1 §8: keep custody-critical events; for now the lowest
     * priority is the lifecycle telemetry, so the oldest lifecycle event goes first.
     * Returns the kept events plus how many were dropped.
     */
    private fun trimToLimit(events: List<OutboxEvent>): Pair<List<OutboxEvent>, Int> {
        if (events.size <= maxEvents) return events to 0
        val overflow = events.size - maxEvents
        val lifecycle = events.filter { !isCustodyEvent(it) && it.kind != "policy_applied" }.sortedBy { it.sequence }
        if (lifecycle.isNotEmpty()) {
            val drop = lifecycle.take(overflow).map { it.clientEventId }.toSet()
            val kept = events.filter { it.clientEventId !in drop }
            if (kept.size <= maxEvents) return kept to overflow
        }
        val custody = events.filter { isCustodyEvent(it) }.sortedBy { it.sequence }
        val nonCustody = events.filterNot { isCustodyEvent(it) }.sortedBy { it.sequence }
        if (custody.size <= maxEvents) {
            return (custody + nonCustody.takeLast(maxEvents - custody.size)) to (events.size - maxOf(maxEvents, custody.size))
        }
        // Custody alone can exceed the configured cap in tests or in an extreme offline
        // backlog. Never invent a partially intact custody state, and never let the generated
        // overflow note displace a custody event; allow temporary over-capacity instead.
        return events to 0
    }

    /**
     * Adding the overflow note may itself push the list over the cap; drop the oldest
     * non-custody, non-policy event first (never the note we just wrote), then the oldest
     * event, once.
     */
    private fun fitWithOverflow(events: List<OutboxEvent>): List<OutboxEvent> {
        if (events.size <= maxEvents) return events
        val overflow = events.size - maxEvents
        val droppable = events.filter { e -> !isCustodyEvent(e) && e.kind != "policy_applied" && e.payload["event"] != "outbox_overflow" }
            .sortedBy { it.sequence }
        if (droppable.size >= overflow) {
            val drop = droppable.take(overflow).map { it.clientEventId }.toSet()
            val kept = events.filter { it.clientEventId !in drop }
            if (kept.size <= maxEvents) return kept
        }
        val custody = events.filter { isCustodyEvent(it) }.sortedBy { it.sequence }
        val nonCustody = events.filterNot { isCustodyEvent(it) }.sortedBy { it.sequence }
        if (custody.size <= maxEvents) return custody + nonCustody.takeLast(maxEvents - custody.size)
        // A custody-only overflow must not drop custody or displace the overflow note;
        // allow temporary over-capacity instead of inventing partial custody state.
        val custodyEvents = events.filter { isCustodyEvent(it) }.sortedBy { it.sequence }
        val overflowNote = events.lastOrNull { it.payload["event"] == "outbox_overflow" }
        val trailing = events.filterNot { isCustodyEvent(it) || it.payload["event"] == "outbox_overflow" }
        val tailRoom = (maxEvents - custodyEvents.size - if (overflowNote != null) 1 else 0).coerceAtLeast(0)
        return custodyEvents + listOfNotNull(overflowNote) + trailing.takeLast(tailRoom)
    }

    private fun ageMs(occurredAtEpochMs: Long): Long = System.currentTimeMillis() - occurredAtEpochMs

    private fun readLastSequence(): Long {
        if (!sequenceFile.exists()) return -1L
        return try {
            sequenceFile.readText().trim().toLong().coerceAtLeast(-1L)
        } catch (e: Exception) {
            // Recover from a corrupt counter using queued events; next append rewrites it.
            -1L
        }
    }

    private fun writeLastSequence(sequence: Long) {
        sequenceFile.parentFile?.mkdirs()
        val tmp = File(sequenceFile.parentFile, sequenceFile.name + ".tmp")
        try {
            tmp.writeText(sequence.toString())
            if (!tmp.renameTo(sequenceFile)) {
                if (sequenceFile.exists() && !sequenceFile.delete()) throw IOException("outbox sequence replace failed")
                if (!tmp.renameTo(sequenceFile)) throw IOException("outbox sequence rename failed")
            }
        } finally {
            tmp.delete()
        }
    }

    private fun readAll(): List<OutboxEvent> = readStored().map { it.first }

    /** Each queued event with the exact line it is stored as (ciphertext when encrypted). */
    private fun readStored(): List<Pair<OutboxEvent, String>> {
        if (!file.exists()) return emptyList()
        val out = ArrayList<Pair<OutboxEvent, String>>()
        try {
            file.useLines { lines ->
                for (line in lines) {
                    if (line.isBlank()) continue
                    // A line that does not decrypt or parse is skipped, not fatal: with the
                    // append fast path a crash can leave a torn last line, and one bad line
                    // must not hide every other event (or wedge the sync loop).
                    val plain = try { cipher.decrypt(line) } catch (e: Exception) { continue }
                    parseLine(plain)?.let { out.add(it to line) }
                }
            }
        } catch (e: IOException) {
            // An unreadable outbox is treated as empty: events are advisory telemetry, and
            // a corrupt file must not wedge the sync loop. The next append rewrites cleanly.
            return emptyList()
        }
        return out
    }

    /**
     * O(1) append: encrypt only the new event and add one line. Taken only when the
     * persistent sequence counter exists (it is always at or above every queued sequence)
     * and the cap is not reached; otherwise the full path below handles numbering, trimming
     * and the overflow note.
     */
    private fun appendFast(kind: String, payload: Map<String, Any?>, occurredAtEpochMs: Long, clientEventId: String?): OutboxEvent? {
        if (!sequenceFile.exists() || !file.exists()) return null
        val last = readLastSequence()
        if (last < 0 || last == Long.MAX_VALUE) return null
        val lines = try { file.useLines { s -> s.count { it.isNotBlank() } } } catch (e: IOException) { return null }
        if (lines + 1 > maxEvents) return null
        val event = OutboxEvent(
            clientEventId = clientEventId ?: java.util.UUID.randomUUID().toString(),
            kind = kind,
            sequence = last + 1,
            payload = payload,
            occurredAtEpochMs = occurredAtEpochMs,
        )
        // Sequence first, like the full path: a failed or crashed append leaves a harmless
        // gap, never a reused number.
        writeLastSequence(event.sequence)
        val line = cipher.encrypt(encodeLine(event))
        if (line.isEmpty()) throw IOException("outbox cipher produced no ciphertext for " + event.clientEventId)
        // A torn last line (crash mid-append) has no newline; start on a fresh line so the
        // new event is not glued onto the fragment and lost with it.
        val needsBreak = file.length() > 0 && java.io.RandomAccessFile(file, "r").use { raf ->
            raf.seek(raf.length() - 1)
            raf.read() != '\n'.code
        }
        java.io.FileOutputStream(file, true).use { out ->
            out.write(((if (needsBreak) "\n" else "") + line + "\n").toByteArray(Charsets.UTF_8))
            out.fd.sync()
        }
        return event
    }

    /** Atomically replaces the file with already-encoded lines (no re-encryption). */
    private fun writeLines(lines: List<String>) {
        file.parentFile?.mkdirs()
        val tmp = File(file.parentFile, file.name + ".tmp")
        try {
            tmp.bufferedWriter().use { w ->
                for (line in lines) {
                    w.write(line)
                    w.write("\n")
                }
            }
            if (!tmp.renameTo(file)) {
                if (file.exists() && !file.delete()) throw IOException("outbox replace failed")
                if (!tmp.renameTo(file)) throw IOException("outbox rename failed")
            }
        } finally {
            tmp.delete()
        }
    }

    private fun writeAll(events: List<OutboxEvent>) {
        // The outbox subdirectory may not exist yet (fresh install); mkdirs is idempotent.
        file.parentFile?.mkdirs()
        val tmp = File(file.parentFile, file.name + ".tmp")
        try {
            tmp.bufferedWriter().use { w ->
                for (e in events) {
                    val line = cipher.encrypt(encodeLine(e))
                    // Defence in depth against a cipher that breaks its contract: a blank
                    // line would read back as nothing, so storing one is a silent event
                    // drop. Failing here leaves the previous file untouched (the rename
                    // never happens) and lets the caller tell the operator.
                    if (line.isEmpty()) throw IOException("outbox cipher produced no ciphertext for " + e.clientEventId)
                    w.write(line)
                    w.write("\n")
                }
            }
            if (!tmp.renameTo(file)) {
                // Windows/Android rename-over-existing differs; fall back to delete+rename.
                if (file.exists() && !file.delete()) throw IOException("outbox replace failed")
                if (!tmp.renameTo(file)) throw IOException("outbox rename failed")
            }
        } finally {
            tmp.delete()
        }
    }

    @Suppress("UNCHECKED_CAST")
    private fun parseLine(line: String): OutboxEvent? {
        if (line.isBlank()) return null
        return try {
            val obj = Json.parseObject(line)
            val payloadRaw = obj["payload"]
            val payload = (payloadRaw as? Map<*, *>)?.mapKeys { it.key.toString() } ?: emptyMap<Any, Any?>()
            val sequence = (obj["sequence"] as? Long) ?: (obj["sequence"] as? Int)?.toLong() ?: return null
            val occurred = (obj["occurred_at"] as? Long) ?: (obj["occurred_at"] as? Int)?.toLong() ?: return null
            OutboxEvent(
                clientEventId = obj["client_event_id"] as? String ?: return null,
                kind = obj["kind"] as? String ?: return null,
                sequence = sequence,
                payload = payload as Map<String, Any?>,
                occurredAtEpochMs = occurred,
            )
        } catch (e: JsonException) {
            null
        }
    }

    private fun encodeLine(e: OutboxEvent): String = Json.encode(
        linkedMapOf<String, Any?>(
            "client_event_id" to e.clientEventId,
            "kind" to e.kind,
            "sequence" to e.sequence,
            "payload" to e.payload,
            "occurred_at" to e.occurredAtEpochMs,
        ),
    )

    companion object {
        private val PROCESS_LOCK = Any()
    }
}
