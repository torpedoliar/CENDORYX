package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RemoteInputTest {
    @Test fun parsesValidInputPayloads() {
        val tap = RemoteInput.parse("""{"op":"tap","x":0.5,"y":0.25}""".toByteArray())
        assertEquals(RemoteInputOp.Tap(0.5f, 0.25f), tap)

        val swipe = RemoteInput.parse("""{"op":"swipe","x1":0.1,"y1":0.9,"x2":0.1,"y2":0.2,"duration_ms":320}""".toByteArray())
        assertEquals(RemoteInputOp.Swipe(0.1f, 0.9f, 0.1f, 0.2f, 320L), swipe)

        val text = RemoteInput.parse("""{"op":"text","text":"wifi setting"}""".toByteArray())
        assertEquals(RemoteInputOp.Text("wifi setting"), text)

        assertEquals(RemoteInputOp.Action(NavAction.BACK), RemoteInput.parse("""{"op":"action","action":"back"}""".toByteArray()))
        assertEquals(RemoteInputOp.Action(NavAction.HOME), RemoteInput.parse("""{"op":"action","action":"home"}""".toByteArray()))
        assertEquals(RemoteInputOp.Action(NavAction.RECENTS), RemoteInput.parse("""{"op":"action","action":"recents"}""".toByteArray()))
    }

    @Test fun rejectsMalformedOrOutOfBoundsPayloads() {
        val bad = listOf(
            "",
            "{}",
            """{"op":"tap","x":-0.1,"y":0.5}""",
            """{"op":"tap","x":1.1,"y":0.5}""",
            """{"op":"tap","x":0.5}""",
            """{"op":"swipe","x1":0.1,"y1":0.2,"x2":0.3,"y2":0.4,"duration_ms":10}""",
            """{"op":"swipe","x1":0.1,"y1":0.2,"x2":0.3,"y2":0.4,"duration_ms":5000}""",
            """{"op":"action","action":"power"}""",
            """{"op":"text"}""",
            """{"op":"shell","cmd":"id"}""",
        )
        for (raw in bad) {
            assertNull("expected null for $raw", RemoteInput.parse(raw.toByteArray()))
        }
    }

    @Test fun mapsNormalizedCoordinatesAcrossOrientations() {
        // Portrait 1080x2400
        assertEquals(0f to 0f, RemoteInput.toPixelCoords(0f, 0f, 1080, 2400))
        assertEquals(1079f to 2399f, RemoteInput.toPixelCoords(1f, 1f, 1080, 2400))
        assertEquals(540f to 1200f, RemoteInput.toPixelCoords(0.5f, 0.5f, 1080, 2400))
        // Clamping out-of-range inputs safely
        assertEquals(0f to 2399f, RemoteInput.toPixelCoords(-0.2f, 1.5f, 1080, 2400))
        // Landscape 2400x1080
        assertEquals(2399f to 1079f, RemoteInput.toPixelCoords(1f, 1f, 2400, 1080))
    }

    @Test fun classifiesPointerMotionAsTapOrSwipe() {
        assertTrue(RemoteInput.isTapDelta(0.005f, 0.005f))
        assertFalse(RemoteInput.isTapDelta(0.05f, 0.0f))
    }
}
