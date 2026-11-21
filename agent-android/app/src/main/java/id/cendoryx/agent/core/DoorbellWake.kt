package id.cendoryx.agent.core

import java.io.Closeable

/**
 * Lets local work cut a doorbell hold short (agent-v1 §5). A hold keeps one sync pass busy
 * for up to [Doorbell.MAX_HOLD_SECONDS]; every pass is serialised, so a Check In queued by
 * the operator would otherwise wait out the whole hold before its event leaves the device.
 *
 * [wake] marks the wake and closes the in-flight long-poll connection, if any. The doorbell
 * loop then [consume]s the mark and ends its pass WITHOUT treating the dropped connection as
 * a proxy cutting long requests (which would shrink and lock the hold for hours).
 */
object DoorbellWake {
    private val lock = Any()
    private var inFlight: Closeable? = null
    private var woken = false

    /** A local caller wants a pass now (shift event, provisioning, operator tap). */
    fun wake() {
        val conn = synchronized(lock) {
            woken = true
            inFlight
        }
        runCatching { conn?.close() }
    }

    /** True once per wake; clears the mark. */
    fun consume(): Boolean = synchronized(lock) {
        val w = woken
        woken = false
        w
    }

    /**
     * Registers the hold's connection. Returns false when a wake is already pending, so the
     * caller skips the hold instead of starting one that would be closed immediately.
     */
    fun attach(conn: Closeable): Boolean = synchronized(lock) {
        if (woken) return false
        inFlight = conn
        true
    }

    fun detach() {
        synchronized(lock) { inFlight = null }
    }
}
