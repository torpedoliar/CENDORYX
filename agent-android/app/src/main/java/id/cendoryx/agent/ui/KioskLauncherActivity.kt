package id.cendoryx.agent.ui

import android.app.Activity
import android.app.ActivityManager
import android.app.admin.DevicePolicyManager
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.os.Bundle
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.GridLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskPlan
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.store.AgentStore

/**
 * Multi-app kiosk launcher (ADR 0049): the home target while a multi-package kiosk rule is
 * in force. It pins itself with startLockTask() (it is in the allowlist by definition of
 * the LAUNCHER plan) and offers one big tile per allowlisted, installed app — Clean
 * Industrial: dark graphite, large labels, no decoration, glove-sized targets. When the
 * policy no longer plans a launcher the activity finishes immediately; clearing the home
 * preference (AndroidPolicyApplier) restores the platform home.
 */
class KioskLauncherActivity : Activity() {

    private val store by lazy { AgentStore(this) }

    override fun onResume() {
        super.onResume()
        val dpm = getSystemService(DevicePolicyManager::class.java)
        if (dpm == null || !dpm.isDeviceOwnerApp(packageName)) { finish(); return }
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

    private fun kioskAllowlist(): List<String> {
        val snapshot = store.policySnapshot() ?: return emptyList()
        val rules = try {
            val obj = Json.parseObject(snapshot)
            @Suppress("UNCHECKED_CAST")
            (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
        } catch (e: JsonException) {
            return emptyList()
        }
        val kiosk = PolicyRules.parse(rules).rules.filterIsInstance<id.cendoryx.agent.core.KioskRule>().firstOrNull()
        return kiosk?.allowlist ?: emptyList()
    }

    private fun isLaunchable(pkg: String): Boolean = try {
        packageManager.getLaunchIntentForPackage(pkg) != null
    } catch (_: Exception) {
        false
    }

    private fun buildTiles(allowlist: List<String>) {
        val grid = GridLayout(this).apply {
            columnCount = 2
            useDefaultMargins = true
        }
        for (pkg in allowlist.distinct()) {
            if (pkg == packageName) continue // the launcher itself is not a tile
            val launch = try { packageManager.getLaunchIntentForPackage(pkg) } catch (_: Exception) { null }
            grid.addView(tile(pkg, launch))
        }
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Color.parseColor("#141414"))
            gravity = Gravity.CENTER
            addView(header())
            addView(grid)
        }
        setContentView(root)
    }

    private fun header(): View = TextView(this).apply {
        text = packageManager.getApplicationLabel(try {
            packageManager.getApplicationInfo(packageName, 0)
        } catch (_: PackageManager.NameNotFoundException) { throw IllegalStateException() })
        textSize = 18f
        typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
        setTextColor(Color.WHITE)
        setPadding(0, 48, 0, 24)
    }

    private fun tile(pkg: String, launch: Intent?): View {
        val icon = ImageView(this).apply {
            val size = (96 * resources.displayMetrics.density).toInt()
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
            setTextColor(if (launch == null) Color.parseColor("#8a8a8a") else Color.WHITE)
            gravity = Gravity.CENTER
            maxLines = 2
        }
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setPadding(24, 24, 24, 24)
            background = GradientDrawable().apply {
                cornerRadius = 24f
                setColor(Color.parseColor("#1f1f1f"))
            }
            addView(icon)
            addView(label)
            layoutParams = ViewGroup.LayoutParams(
                (280 * resources.displayMetrics.density).toInt(),
                ViewGroup.LayoutParams.WRAP_CONTENT,
            )
            if (launch != null) setOnClickListener { startActivity(launch) }
            else alpha = 0.45f // honest: still in the allowlist, just not installed (yet)
        }
        return box
    }
}
