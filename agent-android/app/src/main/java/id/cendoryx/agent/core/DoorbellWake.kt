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
    class HoldHandle internal constructor(private val closeable: Closeable) {
        @Volatile var wokenByLocal: Boolean = false
            internal set

        internal fun close() {
            runCatching { closeable.close() }
        }
    }

    private val lock = Any()
    private var inFlight: HoldHandle? = null
    private var woken = false
    private val lastDetachedWasWoken = ThreadLocal<Boolean>()

    /** A local caller wants a pass now (shift event, provisioning, operator tap). */
    fun wake() {
        val handle = synchronized(lock) {
            woken = true
            inFlight?.also { it.wokenByLocal = true }
        }
        handle?.close()
    }

    /** True once per wake; clears the mark. */
    fun consume(): Boolean = synchronized(lock) {
        val w = woken
        woken = false
        w
    }

    /**
     * Marks that the calling thread skipped starting a hold because a wake was already pending.
     */
    fun recordSkippedForWake() {
        lastDetachedWasWoken.set(true)
    }

    /** True once if the calling thread's most recent hold was closed or skipped by [wake]. */
    fun consumeLastHoldWoken(): Boolean {
        val value = lastDetachedWasWoken.get() == true
        lastDetachedWasWoken.set(false)
        return value
    }

    /**
     * Registers the hold's connection. Returns null when a wake is already pending, so the
     * caller skips the hold instead of starting one that would be closed immediately.
     */
    fun attach(conn: Closeable): HoldHandle? = synchronized(lock) {
        lastDetachedWasWoken.set(false)
        if (woken) return null
        HoldHandle(conn).also { inFlight = it }
    }

    fun detach(handle: HoldHandle? = null) {
        val wasWoken = synchronized(lock) {
            if (handle == null) {
                val prev = inFlight
                inFlight = null
                prev?.wokenByLocal == true
            } else {
                if (inFlight === handle) inFlight = null
                handle.wokenByLocal
            }
        }
        lastDetachedWasWoken.set(wasWoken)
    }
}
