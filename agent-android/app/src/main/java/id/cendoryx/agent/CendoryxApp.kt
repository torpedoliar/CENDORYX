package id.cendoryx.agent

import android.app.Application
import android.util.Log
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.DnsFilterVpnService

/**
 * Process start hook. The only job: bring the web filter back after the process died.
 *
 * The filter's "active" flag is cleared on every orderly stop, so a flag still set when a new
 * process starts means the previous one died with the filter up (low-memory kill, crash). On
 * Android 14 the VPN framework only rebinds the service and a sticky restart can be delayed
 * by minutes, so without this the device would resolve unfiltered until the next sync pass.
 * The start reloads the rules from the stored policy and tears down if the policy says off.
 */
class CendoryxApp : Application() {
    override fun onCreate() {
        super.onCreate()
        if (AgentStore(this).webFilterActive()) {
            runCatching { DnsFilterVpnService.start(this) }
                .onSuccess { Log.i("CendoryxVpn", "filter restarted after the process died") }
                .onFailure { Log.w("CendoryxVpn", "filter restart refused: " + it.javaClass.simpleName) }
        }
    }
}
