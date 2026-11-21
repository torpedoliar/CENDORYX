package id.cendoryx.agent.ui

import android.app.Activity
import android.app.ActivityManager
import android.app.admin.DevicePolicyManager
import android.content.Intent
import android.graphics.Typeface
import android.os.BatteryManager
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.GridLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextClock
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskPlan
import id.cendoryx.agent.store.AgentStore

/**
 * Multi-app kiosk launcher (ADR 0049): the home target while a multi-package kiosk rule is
 * in force. It pins itself with startLockTask() (it is in the allowlist by definition of
 * the LAUNCHER plan) and offers one big tile per allowlisted app — Clean Industrial operator
 * screen (design-system §8/§12b): light paper, fixed colours, a graphite status strip, large
 * labels and glove-sized tiles that always fit the screen width. When the
 * policy no longer plans a launcher the activity finishes immediately; clearing the home
 * preference (AndroidPolicyApplier) restores the platform home.
 */
class KioskLauncherActivity : Activity() {

    private val store by lazy { AgentStore(this) }

    override fun onResume() {
        super.onResume()
        val dpm = getSystemService(DevicePolicyManager::class.java)
        if (dpm == null || !dpm.isDeviceOwnerApp(packageName)) { finish(); return }
        if (KioskExitGesture.paused(store)) {
            // The admin unlocked the kiosk with the exit PIN (ADR 0055): stay out of the way
            // until the pause ends; the next resume after that holds again.
            leaveKiosk()
            return
        }
        val allowlist = kioskAllowlist()
        val plan = KioskPlan.forAllowlist(allowlist, packageName, ::isLaunchable)
        if (plan.mode != KioskMode.LAUNCHER) {
            // The kiosk rule is gone but the platform may still hold the HOME role for this
            // app (a DO persistent-preferred activity registers one, and no public API
            // revokes it). Finishing alone would bounce home back here; hand the user to
            // the stock home explicitly instead (ADR 0049).
            handOffToSystemHome()
            finish()
            return
        }
        val manager = getSystemService(ActivityManager::class.java)
        val locked = manager?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        if (!locked) {
            try { startLockTask() } catch (_: Exception) { /* next resume retries */ }
        }
        buildTiles(allowlist)
    }

    private fun leaveKiosk() {
        try { stopLockTask() } catch (_: Exception) { /* not pinned */ }
        handOffToSystemHome()
        finish()
    }

    private fun handOffToSystemHome() {
        val home = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME)
        val target = try {
            packageManager.queryIntentActivities(home, 0)
                .mapNotNull { it.activityInfo }
                .firstOrNull { info ->
                    info.packageName != packageName &&
                        (info.applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_SYSTEM) != 0
                }
        } catch (_: Exception) {
            null
        } ?: return
        try {
            startActivity(Intent(home).setClassName(target.packageName, target.name))
        } catch (_: Exception) {
            // No hand-off target; the home picker resolves the next candidate by itself.
        }
    }

    private fun kioskAllowlist(): List<String> = KioskExitGesture.kioskRule(store)?.allowlist ?: emptyList()

    private fun isLaunchable(pkg: String): Boolean = try {
        packageManager.getLaunchIntentForPackage(pkg) != null
    } catch (_: Exception) {
        false
    }

    private fun dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    /** design-system §12b: 2 columns on a handheld, 3 on a small tablet, 4 on a large one. */
    private fun columnsFor(widthDp: Int): Int = when {
        widthDp >= 840 -> 4
        widthDp >= 600 -> 3
        else -> 2
    }

    private fun buildTiles(allowlist: List<String>) {
        val widthDp = resources.configuration.screenWidthDp
        val columns = columnsFor(widthDp)
        val outer = dp(16)
        val gap = dp(12)
        // Tiles share the width so they always fit the screen; never narrower than 96dp.
        val tileWidth = maxOf(dp(96), (dp(widthDp) - 2 * outer - (columns - 1) * gap) / columns)
        val grid = GridLayout(this).apply { columnCount = columns }
        var index = 0
        for (pkg in allowlist.distinct()) {
            if (pkg == packageName) continue // the launcher itself is not a tile
            val launch = try { packageManager.getLaunchIntentForPackage(pkg) } catch (_: Exception) { null }
            val params = GridLayout.LayoutParams().apply {
                width = tileWidth
                height = ViewGroup.LayoutParams.WRAP_CONTENT
                if (index % columns != 0) leftMargin = gap
                topMargin = gap
            }
            grid.addView(tile(pkg, launch), params)
            index++
        }
        val scroll = ScrollView(this).apply {
            isFillViewport = true
            addView(LinearLayout(this@KioskLauncherActivity).apply {
                orientation = LinearLayout.VERTICAL
                setPadding(outer, dp(8), outer, outer)
                addView(grid)
            })
        }
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(getColor(R.color.op_paper))
            addView(statusStrip())
            addView(scroll, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
        }
        setContentView(root)
    }

    /**
     * Fixed status strip (design-system §12b): organisation label on the left, clock and
     * battery on the right, graphite so it reads as system chrome rather than an app tile.
     */
    private fun statusStrip(): View {
        val onGraphite = getColor(R.color.op_on_graphite)
        val label = TextView(this).apply {
            // applicationInfo is always available for our own package; no lookup can fail.
            text = applicationInfo.loadLabel(packageManager)
            textSize = 16f
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(onGraphite)
        }
        val clock = TextClock(this).apply {
            format12Hour = null
            format24Hour = "HH:mm"
            textSize = 16f
            typeface = Typeface.MONOSPACE
            setTextColor(onGraphite)
        }
        val battery = TextView(this).apply {
            val pct = getSystemService(BatteryManager::class.java)
                ?.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY) ?: -1
            text = if (pct in 0..100) "  $pct%" else ""
            textSize = 16f
            typeface = Typeface.MONOSPACE
            setTextColor(onGraphite)
        }
        // The organisation label is the exit gesture target: five taps open the admin PIN.
        KioskExitGesture(this, store) { leaveKiosk() }.attach(label)
        return LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(getColor(R.color.op_graphite))
            setPadding(dp(16), dp(12), dp(16), dp(12))
            minimumHeight = dp(56)
            addView(label, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
            addView(clock)
            addView(battery)
        }
    }

    private fun tile(pkg: String, launch: Intent?): View {
        val icon = ImageView(this).apply {
            val size = dp(64)
            layoutParams = LinearLayout.LayoutParams(size, size)
            if (launch != null) {
                try { setImageDrawable(packageManager.getApplicationIcon(pkg)) } catch (_: Exception) {}
            } else {
                setImageResource(android.R.drawable.ic_menu_report_image)
            }
        }
        val label = TextView(this).apply {
            val name = if (launch == null) pkg else try {
                packageManager.getApplicationLabel(packageManager.getApplicationInfo(pkg, 0)).toString()
            } catch (_: Exception) { pkg }
            text = name
            textSize = 16f
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(getColor(R.color.op_ink))
            gravity = Gravity.CENTER
            maxLines = 2
            setPadding(0, dp(8), 0, 0)
        }
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            minimumHeight = dp(120)
            setPadding(dp(12), dp(16), dp(12), dp(16))
            setBackgroundResource(R.drawable.op_tile)
            addView(icon)
            addView(label)
            if (launch != null) {
                setOnClickListener { startActivity(launch) }
            } else {
                // Honest: still in the allowlist, just not installed yet. Said in words with
                // full-contrast ink, never by fading the tile below readable contrast.
                addView(TextView(this@KioskLauncherActivity).apply {
                    setText(R.string.kiosk_not_installed)
                    textSize = 13f
                    setTextColor(getColor(R.color.op_ink2))
                    gravity = Gravity.CENTER
                })
            }
        }
        return box
    }
}
