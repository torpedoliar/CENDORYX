package id.cendoryx.agent.ui

import android.app.Activity
import android.app.ActivityManager
import android.app.admin.DevicePolicyManager
import android.content.Intent
import android.graphics.Typeface
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.BatteryManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.GridLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextClock
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.KioskLayout
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskPlan
import id.cendoryx.agent.core.KioskResolver
import id.cendoryx.agent.core.KioskSingleAppGuard
import id.cendoryx.agent.core.KioskStripConfig
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AndroidPolicyApplier
import id.cendoryx.agent.sync.KioskCategoryMatcher
import id.cendoryx.agent.work.AgentScheduler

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

    private enum class ScheduledKind { NONE, AUTO_LAUNCH, UPDATE_RETRY, BACKOFF_RETRY }

    private val store by lazy { AgentStore(this) }
    private val exitGesture by lazy {
        KioskExitGesture(this, store, onExit = { leaveKiosk() }, onTap = { cancelAutoLaunchForExitGesture() })
    }
    private val autoLaunchHandler = Handler(Looper.getMainLooper())
    private var pendingAutoLaunch: Runnable? = null
    private var scheduledKind: ScheduledKind = ScheduledKind.NONE
    private var statusMessageView: TextView? = null
    private var autoLaunchCancelled = false

    override fun onPause() {
        super.onPause()
        cancelScheduledLaunch()
    }

    override fun onDestroy() {
        cancelScheduledLaunch()
        super.onDestroy()
    }

    private fun cancelScheduledLaunch() {
        pendingAutoLaunch?.let(autoLaunchHandler::removeCallbacks)
        pendingAutoLaunch = null
        scheduledKind = ScheduledKind.NONE
    }

    private fun cancelAutoLaunchForExitGesture() {
        if (pendingAutoLaunch == null || scheduledKind != ScheduledKind.AUTO_LAUNCH) return
        autoLaunchCancelled = true
        cancelScheduledLaunch()
        statusMessageView?.setText(R.string.kiosk_launch_paused)
    }

    private fun isPackageInstalled(pkg: String): Boolean = try {
        packageManager.getPackageInfo(pkg, 0)
        true
    } catch (_: android.content.pm.PackageManager.NameNotFoundException) {
        false
    } catch (_: Exception) {
        false
    }

    override fun onResume() {
        super.onResume()
        cancelScheduledLaunch()
        autoLaunchCancelled = false
        val dpm = getSystemService(DevicePolicyManager::class.java)
        if (dpm == null || !dpm.isDeviceOwnerApp(packageName)) { finish(); return }
        if (KioskExitGesture.paused(store)) {
            // The admin unlocked the kiosk with the exit PIN (ADR 0055): stay out of the way
            // until the pause ends; the next resume after that holds again.
            leaveKiosk()
            return
        }
        val rulesMap = KioskExitGesture.policyRulesMap(store)
        val rule = KioskExitGesture.kioskRule(store)
        val installed = KioskCategoryMatcher.collect(this)
        val plan = rule?.let {
            KioskResolver.resolve(
                rule = it,
                blockedPackages = KioskExitGesture.blockedPackages(store),
                manufacturer = Build.MANUFACTURER ?: "",
                model = Build.MODEL ?: "",
                installedApps = installed,
                agentPackage = packageName,
                installedPackages = installed.mapTo(HashSet()) { app -> app.packageName },
            )
        }
        val safeFallback = if (plan?.decision?.mode == KioskMode.FAILED || (rule == null && rulesMap.containsKey("kiosk"))) {
            store.lastSafeKiosk()?.takeIf { it.mode == KioskMode.LAUNCHER }
        } else null

        val tiles: List<String>
        val layout: KioskLayout?
        val autoLaunchPkg: String?
        if (plan?.decision?.mode == KioskMode.LAUNCHER) {
            tiles = plan.tilePackages
            layout = rule.layout
            autoLaunchPkg = plan.autoLaunchPackage
        } else if (safeFallback != null) {
            tiles = safeFallback.tilePackages
            layout = safeFallback.layout
            autoLaunchPkg = safeFallback.autoLaunchPackage
        } else {
            // The kiosk rule is gone or non-launcher and no safe launcher fallback applies:
            // hand the user to the stock home explicitly instead (ADR 0049).
            handOffToSystemHome()
            finish()
            return
        }
        val manager = getSystemService(ActivityManager::class.java)
        val locked = manager?.lockTaskModeState == ActivityManager.LOCK_TASK_MODE_LOCKED
        if (!locked) {
            try { startLockTask() } catch (_: Exception) { /* next resume retries */ }
        }
        if (autoLaunchPkg != null && autoLaunchPkg != packageName) {
            renderSingleAppHolder(autoLaunchPkg, layout)
        } else {
            statusMessageView = null
            buildTiles(tiles, layout)
        }
    }

    private fun renderSingleAppHolder(targetPkg: String, layout: KioskLayout?) {
        val nowMs = System.currentTimeMillis()
        val guardResult = KioskSingleAppGuard.onResume(store.singleAppGuardState(), targetPkg, nowMs)
        store.saveSingleAppGuardState(guardResult.state)
        if (guardResult.enteredBackoff) {
            runCatching { AgentScheduler.syncNow(applicationContext) }
        }
        val isInstalled = isPackageInstalled(targetPkg)
        val launch = if (isInstalled) {
            try { packageManager.getLaunchIntentForPackage(targetPkg) } catch (_: Exception) { null }
        } else null
        val darkWallpaper = layout?.wallpaper == "graphite"
        val bgColor = when (layout?.wallpaper) {
            "graphite" -> getColor(R.color.op_graphite)
            "blueprint" -> getColor(R.color.op_blueprint_bg)
            else -> getColor(R.color.op_paper)
        }
        val appName = if (!isInstalled) targetPkg else try {
            packageManager.getApplicationLabel(packageManager.getApplicationInfo(targetPkg, 0)).toString()
        } catch (_: Exception) { targetPkg }

        val icon = ImageView(this).apply {
            val sz = dp(72)
            layoutParams = LinearLayout.LayoutParams(sz, sz).apply { bottomMargin = dp(12) }
            if (isInstalled) {
                try { setImageDrawable(packageManager.getApplicationIcon(targetPkg)) } catch (_: Exception) {}
            } else {
                setImageResource(android.R.drawable.ic_menu_report_image)
            }
        }
        val nameView = TextView(this).apply {
            text = appName
            textSize = 20f
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(getColor(if (darkWallpaper) R.color.op_on_graphite else R.color.op_ink))
            gravity = Gravity.CENTER
        }
        val statusText = when {
            guardResult.remainingBackoffMs > 0L ->
                getString(R.string.kiosk_app_crashing, (guardResult.remainingBackoffMs / 1000L).coerceAtLeast(1L))
            !isInstalled -> getString(R.string.kiosk_not_installed)
            launch == null -> getString(R.string.kiosk_app_updating)
            else -> getString(R.string.kiosk_launching_in, (KioskSingleAppGuard.AUTO_LAUNCH_DELAY_MS / 1000L).toInt())
        }
        val msgView = TextView(this).apply {
            text = statusText
            textSize = 15f
            setTextColor(getColor(if (darkWallpaper) R.color.op_on_graphite else R.color.op_ink2))
            gravity = Gravity.CENTER
            setPadding(0, dp(8), 0, dp(16))
        }.also { statusMessageView = it }

        val hintView = TextView(this).apply {
            setText(R.string.kiosk_tap_to_exit_hint)
            textSize = 13f
            setTextColor(getColor(if (darkWallpaper) R.color.op_on_graphite else R.color.op_ink2))
            gravity = Gravity.CENTER
            setPadding(0, dp(16), 0, 0)
        }

        val body = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setPadding(dp(24), dp(24), dp(24), dp(24))
            addView(icon)
            addView(nameView)
            addView(msgView)
            if (launch != null && guardResult.remainingBackoffMs == 0L) {
                addView(Button(this@KioskLauncherActivity).apply {
                    setText(R.string.kiosk_open_now)
                    setOnClickListener {
                        cancelScheduledLaunch()
                        launchSingleApp(targetPkg, launch)
                    }
                })
            }
            addView(hintView)
        }
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(bgColor)
            addView(statusStrip(layout))
            addView(body, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
        }
        setContentView(root)

        val retryRunnable = Runnable {
            pendingAutoLaunch = null
            if (isFinishing || isDestroyed || KioskExitGesture.paused(store)) return@Runnable
            if (guardResult.remainingBackoffMs > 0L || launch == null) {
                renderSingleAppHolder(targetPkg, layout)
            } else if (!autoLaunchCancelled) {
                launchSingleApp(targetPkg, launch)
            }
        }
        val delayMs = when {
            guardResult.remainingBackoffMs > 0L -> guardResult.remainingBackoffMs
            launch == null -> KioskSingleAppGuard.UPDATE_RETRY_MS
            else -> KioskSingleAppGuard.AUTO_LAUNCH_DELAY_MS
        }
        scheduledKind = when {
            guardResult.remainingBackoffMs > 0L -> ScheduledKind.BACKOFF_RETRY
            launch == null -> ScheduledKind.UPDATE_RETRY
            else -> ScheduledKind.AUTO_LAUNCH
        }
        pendingAutoLaunch = retryRunnable
        autoLaunchHandler.postDelayed(retryRunnable, delayMs)
    }

    private fun launchSingleApp(targetPkg: String, launch: Intent) {
        val nowMs = System.currentTimeMillis()
        val current = store.singleAppGuardState()
        if (KioskSingleAppGuard.isInBackoff(current, targetPkg, nowMs)) return
        val nextState = KioskSingleAppGuard.onLaunch(current, targetPkg, nowMs)
        store.saveSingleAppGuardState(nextState)
        try {
            startActivity(launch)
            // After a crash loop, report recovery once the app survives past CRASH_WINDOW_MS.
            if (nextState.crashing) {
                runCatching {
                    AgentScheduler.scheduleRetryAfter(
                        applicationContext,
                        KioskSingleAppGuard.CRASH_WINDOW_MS + 1_000L,
                    )
                }
            }
        } catch (_: Exception) {
            val failed = KioskSingleAppGuard.onLaunchFailed(store.singleAppGuardState(), targetPkg, nowMs)
            store.saveSingleAppGuardState(failed.state)
            if (failed.enteredBackoff) {
                runCatching { AgentScheduler.syncNow(applicationContext) }
            }
            statusMessageView?.text = when {
                failed.remainingBackoffMs > 0L ->
                    getString(R.string.kiosk_app_crashing, (failed.remainingBackoffMs / 1000L).coerceAtLeast(1L))
                !isPackageInstalled(targetPkg) -> getString(R.string.kiosk_not_installed)
                else -> getString(R.string.kiosk_app_updating)
            }
        }
    }

    private fun leaveKiosk() {
        // Release every lock-task task (not only this one) and HOME before handing off;
        // otherwise HOME resolves back here and onResume loops through leaveKiosk.
        AndroidPolicyApplier(this, CendoryxAdminReceiver.component(this), store).releaseKioskForPause()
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

    private fun dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    private fun isOnlineWifi(): Boolean {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return false
        val active = cm.activeNetwork ?: return false
        val caps = cm.getNetworkCapabilities(active) ?: return false
        return caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
            caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)
    }

    private fun buildTiles(tilePackages: List<String>, layout: KioskLayout?) {
        val widthDp = resources.configuration.screenWidthDp
        val columns = KioskPlan.resolvedColumns(layout, widthDp)
        val outer = dp(16)
        val gap = dp(12)
        // Tiles share the width so they always fit the screen; never narrower than 96dp.
        val tileWidth = KioskPlan.tileWidthPx(dp(widthDp), outer, gap, columns, dp(96))
        val darkWallpaper = layout?.wallpaper == "graphite"
        val bgColor = when (layout?.wallpaper) {
            "graphite" -> getColor(R.color.op_graphite)
            "blueprint" -> getColor(R.color.op_blueprint_bg)
            else -> getColor(R.color.op_paper)
        }
        val grid = GridLayout(this).apply { columnCount = columns }
        var index = 0
        for (pkg in tilePackages.distinct()) {
            if (pkg == packageName) continue // the launcher itself is not a tile
            val launch = try { packageManager.getLaunchIntentForPackage(pkg) } catch (_: Exception) { null }
            val params = GridLayout.LayoutParams().apply {
                width = tileWidth
                height = ViewGroup.LayoutParams.WRAP_CONTENT
                if (index % columns != 0) leftMargin = gap
                topMargin = gap
            }
            grid.addView(tile(pkg, launch, layout, darkWallpaper), params)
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
            setBackgroundColor(bgColor)
            addView(statusStrip(layout))
            addView(scroll, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
        }
        setContentView(root)
    }

    /**
     * Fixed status strip (design-system §12b): organisation label/logo on the left, optional
     * shift status, connectivity, clock and battery on the right. Exit PIN gesture stays
     * attached regardless of which strip badges are hidden.
     */
    private fun statusStrip(layout: KioskLayout?): View {
        val strip = layout?.strip ?: KioskStripConfig()
        val onGraphite = getColor(R.color.op_on_graphite)
        val logo = if (layout?.showLogo != false) {
            ImageView(this).apply {
                val sz = dp(24)
                layoutParams = LinearLayout.LayoutParams(sz, sz).apply { marginEnd = dp(10) }
                setImageDrawable(applicationInfo.loadIcon(packageManager))
            }
        } else null
        val customTitle = layout?.headerTitle?.trim()?.takeIf { it.isNotEmpty() }
        val label = TextView(this).apply {
            text = customTitle ?: applicationInfo.loadLabel(packageManager)
            textSize = 16f
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(onGraphite)
        }
        // Both targets count toward the same five taps across re-renders (e.g. 2s update/deleted retry).
        exitGesture.attach(label)
        logo?.let(exitGesture::attach)

        val titleCol = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            addView(label)
            if (strip.operator) {
                val active = store.activeShift()
                addView(TextView(this@KioskLauncherActivity).apply {
                    text = active?.let { "${it.second} (${it.first})" } ?: getString(R.string.shift_none)
                    textSize = 11f
                    setTextColor(onGraphite)
                })
            }
        }

        val bar = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(getColor(R.color.op_graphite))
            setPadding(dp(16), dp(12), dp(16), dp(12))
            minimumHeight = dp(56)
            if (logo != null) addView(logo)
            addView(titleCol, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
        }
        if (strip.endShift && store.activeShift() != null) {
            bar.addView(Button(this).apply {
                setText(R.string.end_shift)
                textSize = 11f
                setPadding(dp(8), 0, dp(8), 0)
                setOnClickListener { startActivity(Intent(this@KioskLauncherActivity, StatusActivity::class.java)) }
            })
        }
        if (strip.wifi) {
            bar.addView(TextView(this).apply {
                text = if (isOnlineWifi()) "Wi-Fi  " else "Offline  "
                textSize = 12f
                typeface = Typeface.MONOSPACE
                setTextColor(onGraphite)
            })
        }
        if (strip.clock) {
            bar.addView(TextClock(this).apply {
                format12Hour = null
                format24Hour = "HH:mm"
                textSize = 16f
                typeface = Typeface.MONOSPACE
                setTextColor(onGraphite)
            })
        }
        if (strip.battery) {
            bar.addView(TextView(this).apply {
                val pct = getSystemService(BatteryManager::class.java)
                    ?.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY) ?: -1
                text = if (pct in 0..100) "  $pct%" else ""
                textSize = 16f
                typeface = Typeface.MONOSPACE
                setTextColor(onGraphite)
            })
        }
        return bar
    }

    private fun tile(pkg: String, launch: Intent?, layout: KioskLayout?, dark: Boolean): View {
        val icon = ImageView(this).apply {
            val size = dp(KioskPlan.iconSizeDp(layout))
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
            textSize = if (layout?.tile == "l") 17f else 16f
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(getColor(if (dark) R.color.op_on_graphite else R.color.op_ink))
            gravity = Gravity.CENTER
            maxLines = 2
            setPadding(0, dp(8), 0, 0)
        }
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            minimumHeight = dp(KioskPlan.tileHeightDp(layout))
            setPadding(dp(12), dp(16), dp(12), dp(16))
            setBackgroundResource(if (dark) R.drawable.op_tile_graphite else R.drawable.op_tile)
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
                    setTextColor(getColor(if (dark) R.color.op_on_graphite else R.color.op_ink2))
                    gravity = Gravity.CENTER
                })
            }
        }
        return box
    }
}
