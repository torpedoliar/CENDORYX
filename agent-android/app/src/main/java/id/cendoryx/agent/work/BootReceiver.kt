package id.cendoryx.agent.work

import android.app.admin.DevicePolicyManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.Build
import android.util.Log
import id.cendoryx.agent.core.KioskMode
import id.cendoryx.agent.core.KioskResolver
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.KioskCategoryMatcher
import id.cendoryx.agent.ui.KioskExitGesture
import id.cendoryx.agent.ui.KioskLauncherActivity

/**
 * One heartbeat after boot plus (re)registration of the periodic work: WorkManager persists
 * its queue across reboots, but re-enqueueing with KEEP is idempotent and covers a queue that
 * was pruned. Also re-opens [KioskLauncherActivity] locally when a kiosk policy is active so
 * reboot / self-update does not wait for the network. Does nothing on an unconfigured device.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED && action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        val store = AgentStore(context)
        if (store.serverUrl() == null) return
        AgentScheduler.schedulePeriodic(context)
        AgentScheduler.syncNow(context)
        launchKioskIfActive(context, store)
        val reason = if (action == Intent.ACTION_MY_PACKAGE_REPLACED) "package replaced" else "boot completed"
        Log.i(TAG, "$reason: agent sync scheduled")
    }

    private fun launchKioskIfActive(context: Context, store: AgentStore) {
        runCatching {
            val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return
            if (!dpm.isDeviceOwnerApp(context.packageName) || store.isKioskPaused()) return
            val rule = KioskExitGesture.kioskRule(store)
            val launcherFromPolicy = rule?.let {
                val installed = KioskCategoryMatcher.collect(context)
                KioskResolver.resolve(
                    rule = it,
                    blockedPackages = KioskExitGesture.blockedPackages(store),
                    manufacturer = Build.MANUFACTURER ?: "",
                    model = Build.MODEL ?: "",
                    installedApps = installed,
                    agentPackage = context.packageName,
                    installedPackages = installed.mapTo(HashSet()) { app -> app.packageName },
                ).decision.mode == KioskMode.LAUNCHER
            } == true
            if (!launcherFromPolicy && store.lastSafeKiosk()?.mode != KioskMode.LAUNCHER) return
            val home = Intent(Intent.ACTION_MAIN)
                .addCategory(Intent.CATEGORY_HOME)
                .setClassName(context, KioskLauncherActivity::class.java.name)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            context.startActivity(home)
        }.onFailure { err ->
            Log.w(TAG, "kiosk launcher start skipped: ${err.javaClass.simpleName}")
        }
    }

    private companion object {
        const val TAG = "CendoryxBoot"
    }
}
