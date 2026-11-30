package id.cendoryx.agent.sync

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class RingPlaybackTest {
    @Test fun `cleanup stops playback and restores the original alarm volume only once`() {
        var volume = 6
        var playing = false
        var releases = 0
        val ring = RingPlayback({ volume }, { volume = it }) { playing = false; releases++ }

        ring.start(7) { playing = true }
        assertTrue(playing)
        assertEquals(7, volume)

        ring.close()
        assertFalse(playing)
        assertEquals(6, volume)

        volume = 4 // Subsequent service teardown must not undo another volume change.
        ring.close()
        assertEquals(4, volume)
        assertEquals(1, releases)
    }

    @Test fun `alarm volume is restored even if releasing playback throws`() {
        var volume = 6
        val ring = RingPlayback({ volume }, { volume = it }) { error("release failed") }
        ring.start(7) {}

        assertThrows(IllegalStateException::class.java) { ring.close() }
        assertEquals(6, volume)
    }

    @Test fun `a failed start releases the player and restores the volume immediately`() {
        var volume = 6
        var released = false
        val ring = RingPlayback({ volume }, { volume = it }) { released = true }

        assertThrows(IllegalStateException::class.java) { ring.start(7) { error("start failed") } }

        assertEquals(6, volume)
        assertTrue(released)
    }
}
