package id.cendoryx.agent.sync

internal class RingPlayback(
    private val getVolume: () -> Int,
    private val setVolume: (Int) -> Unit,
    private val releasePlayer: () -> Unit,
) {
    private var previousVolume: Int? = null
    private var closed = false

    fun start(maxVolume: Int, startPlayer: () -> Unit) {
        try {
            previousVolume = getVolume()
            setVolume(maxVolume)
            startPlayer()
        } catch (e: Exception) {
            runCatching { close() }.onFailure { e.addSuppressed(it) }
            throw e
        }
    }

    fun close() {
        if (closed) return
        closed = true
        try {
            releasePlayer() // Releasing a MediaPlayer also stops playback.
        } finally {
            previousVolume?.let(setVolume)
        }
    }
}
