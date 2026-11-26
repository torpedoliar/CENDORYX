package id.cendoryx.agent.core

import java.nio.ByteBuffer
import java.nio.ByteOrder

/**
 * Shared 14-byte big-endian binary frame header for Remote View streams:
 * `[version:1B][kind:1B][seq:4B][ts_ms:8B][payload...]`.
 */
object RemoteFrame {
    const val VERSION: Byte = 1
    const val HEADER_BYTES = 14
    const val MAX_PAYLOAD_BYTES = 2 shl 20

    const val KIND_H264_CONFIG: Byte = 1
    const val KIND_H264_KEY: Byte = 2
    const val KIND_H264_DELTA: Byte = 3
    const val KIND_JPEG: Byte = 4
    const val KIND_CONTROL: Byte = 5
    const val KIND_INPUT: Byte = 6

    data class Decoded(val kind: Byte, val seq: UInt, val tsMs: Long, val payload: ByteArray)

    fun encode(kind: Byte, seq: UInt, tsMs: Long, payload: ByteArray): ByteArray {
        require(kind in KIND_H264_CONFIG..KIND_INPUT) { "unknown frame kind: $kind" }
        require(payload.size <= MAX_PAYLOAD_BYTES) { "frame too large: ${payload.size}" }
        val buf = ByteBuffer.allocate(HEADER_BYTES + payload.size).order(ByteOrder.BIG_ENDIAN)
        buf.put(VERSION)
        buf.put(kind)
        buf.putInt(seq.toInt())
        buf.putLong(tsMs)
        buf.put(payload)
        return buf.array()
    }

    fun decode(raw: ByteArray): Decoded? {
        if (raw.size < HEADER_BYTES) return null
        if (raw[0] != VERSION) return null
        val kind = raw[1]
        if (kind !in KIND_H264_CONFIG..KIND_INPUT) return null
        if (raw.size - HEADER_BYTES > MAX_PAYLOAD_BYTES) return null
        val buf = ByteBuffer.wrap(raw).order(ByteOrder.BIG_ENDIAN)
        buf.position(2)
        val seq = buf.int.toUInt()
        val ts = buf.long
        val payload = raw.copyOfRange(HEADER_BYTES, raw.size)
        return Decoded(kind, seq, ts, payload)
    }

    fun encodeControl(
        seq: UInt,
        tsMs: Long,
        event: String,
        codec: String? = null,
        width: Int? = null,
        height: Int? = null,
        reason: String? = null,
    ): ByteArray {
        val sb = StringBuilder("{\"event\":\"").append(escapeJson(event)).append("\"")
        if (codec != null) sb.append(",\"codec\":\"").append(escapeJson(codec)).append("\"")
        if (width != null) sb.append(",\"width\":").append(width)
        if (height != null) sb.append(",\"height\":").append(height)
        if (reason != null) sb.append(",\"reason\":\"").append(escapeJson(reason)).append("\"")
        sb.append("}")
        return encode(KIND_CONTROL, seq, tsMs, sb.toString().toByteArray(Charsets.UTF_8))
    }

    private fun escapeJson(s: String): String =
        s.replace("\\", "\\\\").replace("\"", "\\\"").replace("\n", " ").replace("\r", " ")
}
