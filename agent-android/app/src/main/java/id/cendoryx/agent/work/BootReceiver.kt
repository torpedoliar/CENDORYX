package id.cendoryx.agent.work

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import id.cendoryx.agent.store.AgentStore

/**
 * One heartbeat after boot plus (re)registration of the periodic work: WorkManager persists
 * its queue across reboots, but re-enqueueing with KEEP is idempotent and covers a queue that
 * was pruned. Does nothing on an unconfigured device.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val action = intent.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED && action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        if (AgentStore(context).serverUrl() == null) return
        AgentScheduler.schedulePeriodic(context)
        AgentScheduler.syncNow(context)
        val reason = if (action == Intent.ACTION_MY_PACKAGE_REPLACED) "package replaced" else "boot completed"
        Log.i(TAG, "$reason: agent sync scheduled")
    }

    private companion object {
        const val TAG = "CendoryxBoot"
    }
}
