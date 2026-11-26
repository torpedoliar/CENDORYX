package id.cendoryx.agent.sync

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.GestureDescription
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Path
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.util.DisplayMetrics
import android.view.WindowManager
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import id.cendoryx.agent.core.NavAction
import id.cendoryx.agent.core.RemoteInput
import id.cendoryx.agent.core.RemoteInputOp

/**
 * AccessibilityService executing Task 23 Remote Control actions (`dispatchGesture`,
 * `ACTION_SET_TEXT`, and `GLOBAL_ACTION_*`) strictly while [RemoteSessionService.isRunning] is true.
 */
class RemoteControlAccessibilityService : AccessibilityService() {

    override fun onServiceConnected() {
        super.onServiceConnected()
        instance = this
    }

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        // Commands arrive reactively over RemoteSessionService WebSocket.
    }

    override fun onInterrupt() {}

    override fun onUnbind(intent: Intent?): Boolean {
        if (instance === this) instance = null
        return super.onUnbind(intent)
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        super.onDestroy()
    }

    private fun execute(op: RemoteInputOp): Boolean {
        if (!RemoteSessionService.isRunning) return false
        return when (op) {
            is RemoteInputOp.Tap -> performTap(op.x, op.y)
            is RemoteInputOp.Swipe -> performSwipe(op.x1, op.y1, op.x2, op.y2, op.durationMs)
            is RemoteInputOp.Text -> performSetText(op.text)
            is RemoteInputOp.Action -> performNav(op.action)
        }
    }

    private fun performTap(normX: Float, normY: Float): Boolean {
        val (w, h) = displayBoundsPx() ?: return false
        val (px, py) = RemoteInput.toPixelCoords(normX, normY, w, h)
        val path = Path().apply { moveTo(px, py) }
        val stroke = GestureDescription.StrokeDescription(path, 0L, 60L)
        return dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), null, null)
    }

    private fun performSwipe(x1: Float, y1: Float, x2: Float, y2: Float, durationMs: Long): Boolean {
        val (w, h) = displayBoundsPx() ?: return false
        val (sx, sy) = RemoteInput.toPixelCoords(x1, y1, w, h)
        val (ex, ey) = RemoteInput.toPixelCoords(x2, y2, w, h)
        val path = Path().apply {
            moveTo(sx, sy)
            lineTo(ex, ey)
        }
        val stroke = GestureDescription.StrokeDescription(path, 0L, durationMs)
        return dispatchGesture(GestureDescription.Builder().addStroke(stroke).build(), null, null)
    }

    private fun performSetText(text: String): Boolean {
        val target = findEditableTarget() ?: return false
        target.performAction(AccessibilityNodeInfo.ACTION_FOCUS)
        val args = Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text)
        }
        return target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)
    }

    private fun performNav(action: NavAction): Boolean {
        val global = when (action) {
            NavAction.BACK -> GLOBAL_ACTION_BACK
            NavAction.HOME -> GLOBAL_ACTION_HOME
            NavAction.RECENTS -> GLOBAL_ACTION_RECENTS
        }
        return performGlobalAction(global)
    }

    private fun findEditableTarget(): AccessibilityNodeInfo? {
        val roots = ArrayList<AccessibilityNodeInfo>()
        rootInActiveWindow?.let { roots.add(it) }
        windows.orEmpty().forEach { w ->
            w.root?.let { r -> if (roots.none { it == r }) roots.add(r) }
        }
        for (root in roots) {
            root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT)?.takeIf { it.isEditable && it.isEnabled }?.let {
                return it
            }
        }
        for (root in roots) {
            val found = bfsEditable(root)
            if (found != null) return found
        }
        return null
    }

    private fun bfsEditable(root: AccessibilityNodeInfo): AccessibilityNodeInfo? {
        val queue = ArrayDeque<AccessibilityNodeInfo>()
        queue.addLast(root)
        var fallback: AccessibilityNodeInfo? = null
        var visited = 0
        while (queue.isNotEmpty() && visited < 256) {
            val node = queue.removeFirst()
            visited++
            if (node.isEditable && node.isEnabled && node.isVisibleToUser) {
                if (node.isFocused) return node
                if (fallback == null) fallback = node
            }
            for (i in 0 until node.childCount) {
                node.getChild(i)?.let { queue.addLast(it) }
            }
        }
        return fallback
    }

    private fun displayBoundsPx(): Pair<Int, Int>? {
        val wm = getSystemService(WindowManager::class.java) ?: return null
        val (w, h) = if (Build.VERSION.SDK_INT >= 30) {
            val b = wm.currentWindowMetrics.bounds
            b.width() to b.height()
        } else {
            val dm = DisplayMetrics()
            @Suppress("DEPRECATION")
            wm.defaultDisplay.getRealMetrics(dm)
            dm.widthPixels to dm.heightPixels
        }
        return if (w > 0 && h > 0) w to h else null
    }

    companion object {
        @Volatile
        private var instance: RemoteControlAccessibilityService? = null

        fun isEnabled(context: Context): Boolean {
            if (instance != null) return true
            val enabled = runCatching {
                Settings.Secure.getInt(context.contentResolver, Settings.Secure.ACCESSIBILITY_ENABLED, 0) == 1
            }.getOrDefault(false)
            if (!enabled) return false
            val flat = Settings.Secure.getString(context.contentResolver, Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES)
                ?: return false
            val target = ComponentName(context, RemoteControlAccessibilityService::class.java)
            return flat.split(':').any { entry ->
                ComponentName.unflattenFromString(entry) == target
            }
        }

        fun dispatch(op: RemoteInputOp): Boolean {
            if (!RemoteSessionService.isRunning) return false
            return instance?.execute(op) == true
        }
    }
}
