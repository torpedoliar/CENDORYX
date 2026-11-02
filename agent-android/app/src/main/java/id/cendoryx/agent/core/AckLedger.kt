package id.cendoryx.agent.core

/**
 * Remembers which command ids were already acknowledged, so a re-delivered command is never
 * executed or acked twice (ADR 0034 §5 answers a second ack with 404, but the agent must not
 * depend on that). Bounded FIFO: the oldest id is dropped once [capacity] is reached — a
 * re-delivered command that old is already expired server-side (24 h TTL).
 *
 * Not thread-safe on purpose: one sync pass runs on one WorkManager thread.
 */
class AckLedger(capacity: Int = 512, initial: Collection<String> = emptyList()) {
    private val max = capacity
    private val order = ArrayDeque<String>()
    private val seen = HashSet<String>()

    init {
        require(capacity >= 1) { "capacity must be at least 1" }
        initial.forEach { record(it) }
    }

    val size: Int get() = order.size

    fun contains(id: String): Boolean = seen.contains(id)

    fun record(id: String) {
        if (id.isEmpty() || !seen.add(id)) return
        order.addLast(id)
        while (order.size > max) seen.remove(order.removeFirst())
    }

    /** Oldest first; persist this and restore it with the constructor. */
    fun snapshot(): List<String> = order.toList()
}
