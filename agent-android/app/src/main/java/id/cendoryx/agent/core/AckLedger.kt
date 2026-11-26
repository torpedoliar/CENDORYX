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
class AckLedger(capacity: Int = 512, initial: Map<String, AckOutcome> = emptyMap()) {
    private val max = capacity
    private val order = ArrayDeque<String>()
    private val seen = LinkedHashMap<String, AckOutcome>()

    init {
        require(capacity >= 1) { "capacity must be at least 1" }
        initial.forEach { (id, outcome) -> record(id, outcome) }
    }

    val size: Int get() = order.size

    fun contains(id: String): Boolean = seen.containsKey(id)

    /** The recorded outcome of an already-executed command, or null when unknown. */
    fun outcomeOf(id: String): String? = seen[id]?.result
    fun ackOf(id: String): AckOutcome? = seen[id]

    fun record(id: String, outcome: String) = record(id, AckOutcome(outcome, null))

    /** Records id -> outcome; the newest outcome for an id wins. */
    fun record(id: String, outcome: AckOutcome) {
        if (id.isEmpty()) return
        if (seen.put(id, outcome) != null) {
            // Already present: refresh outcome only, the FIFO position stays.
            return
        }
        order.addLast(id)
        while (order.size > max) seen.remove(order.removeFirst())
    }

    /** Oldest first; persist this and restore it with the constructor. */
    fun snapshot(): Map<String, AckOutcome> = LinkedHashMap(seen)
}
