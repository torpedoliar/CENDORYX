package id.cendoryx.agent.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class RemoteFrameTest {
    @Test fun roundTripsHeaderAndPayload() {
        val payload = byteArrayOf(0x00, 0x00, 0x00, 0x01, 0x65, 0x11)
        val raw = RemoteFrame.encode(RemoteFrame.KIND_H264_KEY, seq = 42u, tsMs = 1735123456789L, payload = payload)
        assertEquals(RemoteFrame.HEADER_BYTES + payload.size, raw.size)

        val decoded = RemoteFrame.decode(raw)!!
        assertEquals(RemoteFrame.KIND_H264_KEY, decoded.kind)
        assertEquals(42L, decoded.seq.toLong())
        assertEquals(1735123456789L, decoded.tsMs)
        assertArrayEquals(payload, decoded.payload)
    }

    @Test fun rejectsTruncatedAndBadVersion() {
        assertNull(RemoteFrame.decode(ByteArray(RemoteFrame.HEADER_BYTES - 1)))
        val badVer = ByteArray(RemoteFrame.HEADER_BYTES).apply {
            this[0] = 2
            this[1] = RemoteFrame.KIND_JPEG
        }
        assertNull(RemoteFrame.decode(badVer))
    }

    @Test fun roundTripsInputKind() {
        val body = """{"op":"tap","x":0.5,"y":0.5}""".toByteArray()
        val raw = RemoteFrame.encode(RemoteFrame.KIND_INPUT, seq = 9u, tsMs = 1000L, payload = body)
        val decoded = RemoteFrame.decode(raw)!!
        assertEquals(RemoteFrame.KIND_INPUT, decoded.kind)
        assertArrayEquals(body, decoded.payload)
    }
}
