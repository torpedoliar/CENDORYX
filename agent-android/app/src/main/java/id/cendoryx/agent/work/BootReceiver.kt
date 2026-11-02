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
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return
        if (AgentStore(context).serverUrl() == null) return
        AgentScheduler.schedulePeriodic(context)
        AgentScheduler.syncNow(context)
        Log.i(TAG, "boot completed: agent sync scheduled")
    }

    private companion object {
        const val TAG = "CendoryxBoot"
    }
}
