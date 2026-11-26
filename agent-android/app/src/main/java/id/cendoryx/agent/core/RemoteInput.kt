package id.cendoryx.agent.core

import kotlin.math.hypot
import kotlin.math.roundToInt

enum class NavAction { BACK, HOME, RECENTS }

sealed class RemoteInputOp {
    data class Tap(val x: Float, val y: Float) : RemoteInputOp()
    data class Swipe(val x1: Float, val y1: Float, val x2: Float, val y2: Float, val durationMs: Long) : RemoteInputOp()
    data class Text(val text: String) : RemoteInputOp()
    data class Action(val action: NavAction) : RemoteInputOp()
}

/**
 * Pure-JVM parser and coordinate scaler for Task 23 Remote Control input frames (`FrameKindInput = 6`).
 */
object RemoteInput {
    const val MAX_INPUT_BYTES = 4096
    const val MAX_TEXT_CODEPOINTS = 500
    const val DEFAULT_SWIPE_MS = 250L
    const val MIN_SWIPE_MS = 60L
    const val MAX_SWIPE_MS = 1200L
    const val TAP_DISTANCE_THRESHOLD = 0.015f

    fun parse(raw: ByteArray): RemoteInputOp? {
        if (raw.isEmpty() || raw.size > MAX_INPUT_BYTES) return null
        val obj = try {
            Json.parseObject(String(raw, Charsets.UTF_8))
        } catch (_: JsonException) {
            return null
        }
        return when (obj["op"] as? String) {
            "tap" -> {
                val x = readUnitCoord(obj["x"]) ?: return null
                val y = readUnitCoord(obj["y"]) ?: return null
                RemoteInputOp.Tap(x, y)
            }
            "swipe" -> {
                val x1 = readUnitCoord(obj["x1"]) ?: return null
                val y1 = readUnitCoord(obj["y1"]) ?: return null
                val x2 = readUnitCoord(obj["x2"]) ?: return null
                val y2 = readUnitCoord(obj["y2"]) ?: return null
                val rawDur = obj["duration_ms"]
                val duration = when (rawDur) {
                    null -> DEFAULT_SWIPE_MS
                    is Number -> rawDur.toLong().takeIf { it in MIN_SWIPE_MS..MAX_SWIPE_MS } ?: return null
                    else -> return null
                }
                RemoteInputOp.Swipe(x1, y1, x2, y2, duration)
            }
            "text" -> {
                val text = obj["text"] as? String ?: return null
                if (text.toByteArray(Charsets.UTF_8).size > 1000) return null
                if (text.codePointCount(0, text.length) > MAX_TEXT_CODEPOINTS) return null
                RemoteInputOp.Text(text)
            }
            "action" -> {
                val nav = when (obj["action"] as? String) {
                    "back" -> NavAction.BACK
                    "home" -> NavAction.HOME
                    "recents" -> NavAction.RECENTS
                    else -> return null
                }
                RemoteInputOp.Action(nav)
            }
            else -> null
        }
    }

    fun toPixelCoords(normX: Float, normY: Float, displayWidthPx: Int, displayHeightPx: Int): Pair<Float, Float> {
        require(displayWidthPx > 0 && displayHeightPx > 0) { "display size must be positive" }
        val cx = if (normX.isFinite()) normX.coerceIn(0f, 1f) else 0f
        val cy = if (normY.isFinite()) normY.coerceIn(0f, 1f) else 0f
        val px = (cx * (displayWidthPx - 1)).roundToInt().coerceIn(0, displayWidthPx - 1).toFloat()
        val py = (cy * (displayHeightPx - 1)).roundToInt().coerceIn(0, displayHeightPx - 1).toFloat()
        return px to py
    }

    fun isTapDelta(dxNorm: Float, dyNorm: Float): Boolean =
        hypot(dxNorm.toDouble(), dyNorm.toDouble()) < TAP_DISTANCE_THRESHOLD.toDouble()

    private fun readUnitCoord(value: Any?): Float? {
        val d = (value as? Number)?.toDouble() ?: return null
        if (!d.isFinite() || d < 0.0 || d > 1.0) return null
        return d.toFloat()
    }
}
