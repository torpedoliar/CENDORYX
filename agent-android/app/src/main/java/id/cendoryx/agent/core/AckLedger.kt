package id.cendoryx.agent.core

/**
 * Remembers which command ids were already executed and what the recorded outcome was, so a
 * re-delivered command is never executed twice and a lost ack can be re-sent with the same
 * result (ADR 0034 answers a second ack with 404, but the agent must not depend on that).
 *
 * `reboot` relies on this: the id is recorded as succeeded *before* `DevicePolicyManager
 * .reboot` is called (agent-v1 §6). If the process dies before the ack reaches the server,
 * the lease redelivery finds the id here and re-acks instead of rebooting again.
 *
 * Bounded FIFO: the oldest id is dropped once [capacity] is reached — a re-delivered
 * command that old is already expired server-side (24 h TTL).
 *
 * Not thread-safe on purpose: one sync pass runs on one WorkManager thread.
 */
class AckLedger(
    capacity: Int = 512,
    initial: Map<String, AckOutcome> = emptyMap(),
    startedIds: Set<String> = emptySet(),
    pendingAckIds: Set<String> = emptySet(),
    pendingSelfUpdates: Map<String, Long> = emptyMap(),
) {
    private val max = capacity
    private val order = ArrayDeque<String>()
    private val seen = LinkedHashMap<String, AckOutcome>()
    // Ids whose platform effect this agent BEGAN but whose outcome is not recorded. Kept
    // apart from `seen` because an AckOutcome must be a final wire result.
    private val started = LinkedHashSet<String>()
    // Ids with a recorded final outcome whose server ack has not landed yet (e.g. reboot).
    private val pendingAcks = LinkedHashSet<String>()
    // Self-update install_app commands awaiting post-restart version confirmation (ADR 0015).
    private val selfUpdates = LinkedHashMap<String, Long>()

    init {
        require(capacity >= 1) { "capacity must be at least 1" }
        initial.forEach { (id, outcome) -> record(id, outcome) }
        startedIds.forEach { markStarted(it) }
        pendingSelfUpdates.forEach { (id, target) -> markSelfUpdateStarted(id, target) }
        pendingAckIds.forEach { if (seen.containsKey(it)) pendingAcks.add(it) }
    }

    val size: Int get() = order.size

    fun contains(id: String): Boolean = seen.containsKey(id) || started.contains(id)

    /** True when this id was begun but its outcome was never recorded (a crash window). */
    fun isStartedUnresolved(id: String): Boolean = started.contains(id) && !seen.containsKey(id)

    /** Persist BEFORE a platform effect; cleared by [record] once the outcome is known. */
    fun markStarted(id: String) {
        if (id.isEmpty() || seen.containsKey(id)) return
        if (started.add(id)) {
            order.addLast(id)
            evictIfFull()
        }
    }

    /** Persist BEFORE a self-update install_app so restart confirms [targetVersionCode]. */
    fun markSelfUpdateStarted(id: String, targetVersionCode: Long) {
        if (id.isEmpty() || seen.containsKey(id)) return
        selfUpdates[id] = targetVersionCode
        if (started.add(id)) {
            order.addLast(id)
            evictIfFull()
        }
    }

    fun pendingSelfUpdateVersionOf(id: String): Long? = selfUpdates[id]

    /** Marks a recorded outcome as still needing delivery to the server without redelivery. */
    fun markAckPending(id: String) {
        if (id.isEmpty() || !seen.containsKey(id)) return
        pendingAcks.add(id)
    }

    fun clearAckPending(id: String) {
        pendingAcks.remove(id)
    }

    private fun evictIfFull() {
        while (order.size > max) {
            val dropped = order.removeFirst()
            seen.remove(dropped)
            started.remove(dropped)
            pendingAcks.remove(dropped)
            selfUpdates.remove(dropped)
        }
    }

    /** The recorded outcome of an already-executed command, or null when unknown. */
    fun outcomeOf(id: String): String? = seen[id]?.result
    fun ackOf(id: String): AckOutcome? = seen[id]

    fun record(id: String, outcome: String) = record(id, AckOutcome(outcome, null))

    /**
     * Drops a started marker that never became durable (the store refused the write), so the
     * next pass begins the command again instead of treating it as an interrupted effect.
     */
    fun clearStarted(id: String) {
        if (seen.containsKey(id)) return
        started.remove(id)
        selfUpdates.remove(id)
        order.remove(id)
    }

    /** Records id -> outcome; the newest outcome for an id wins. */
    fun record(id: String, outcome: AckOutcome) {
        if (id.isEmpty()) return
        val wasStarted = started.remove(id)
        selfUpdates.remove(id)
        if (seen.put(id, outcome) != null || wasStarted) {
            // Already present (recorded or started): refresh outcome only, FIFO position stays.
            return
        }
        order.addLast(id)
        evictIfFull()
    }

    /** Oldest first; persist this and restore it with the constructor. */
    fun snapshot(): Map<String, AckOutcome> = LinkedHashMap(seen)

    /** Ids whose effect was begun without a recorded outcome; persisted alongside. */
    fun startedSnapshot(): Set<String> = LinkedHashSet(started)

    /** Recorded ids whose server ack has not been confirmed yet. */
    fun pendingAckIdsSnapshot(): Set<String> = LinkedHashSet(pendingAcks)

    /** Unresolved self-update ids mapped to their target versionCode. */
    fun pendingSelfUpdatesSnapshot(): Map<String, Long> = LinkedHashMap(selfUpdates)
}
