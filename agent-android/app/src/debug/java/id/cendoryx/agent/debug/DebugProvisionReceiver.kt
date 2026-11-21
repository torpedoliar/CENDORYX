package id.cendoryx.agent.debug

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.admin.Provisioning
import id.cendoryx.agent.core.AgentStateMachine
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.sync.AgentSync
import id.cendoryx.agent.work.AgentScheduler

/** Debug-only emulator seam. This receiver is not packaged in the release manifest. */
class DebugProvisionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            ACTION_PROVISION -> {
                val server = intent.getStringExtra(EXTRA_SERVER) ?: return
                val token = intent.getStringExtra(EXTRA_TOKEN) ?: return
                // Emulator test runs often reuse the same AVD. Force a fresh enrollment even
                // when a prior debug run left a live credential; this receiver exists only in
                // the debug APK, never the release manifest.
                val store = AgentStore(context)
                store.saveState(AgentStateMachine.Initial)
                store.clearEnrollmentToken()
                val bundle = PersistableBundle().apply {
                    putString("server", server)
                    putString("token", token)
                    intent.getStringExtra(EXTRA_PINS)?.let { putString("server_spki_pins", it) }
                }
                val result = Provisioning.accept(context, bundle)
                Log.i(TAG, "debug provisioning processed: " + result.javaClass.simpleName + "; token redacted")
            }
            ACTION_SYNC -> {
                AgentScheduler.syncNow(context, retryOnFailure = false)
                Log.i(TAG, "debug sync requested")
            }
            ACTION_SHIFT_LOGIN -> {
                val employee = intent.getStringExtra(EXTRA_EMPLOYEE) ?: return
                AgentSync.shiftLogin(context, employee)
                Log.i(TAG, "debug shift login queued")
            }
            ACTION_SHIFT_LOGOUT -> {
                AgentSync.shiftLogout(context)
                Log.i(TAG, "debug shift logout queued")
            }
            ACTION_FORCE_RENEW -> {
                // Debug-only: prove the rekey path on demand (the certificate is nowhere near
                // expiry; only the debug build carries this receiver).
                AgentStore(context).requestForcedRenewal()
                AgentScheduler.syncNow(context, retryOnFailure = false)
                Log.i(TAG, "debug forced rekey requested")
            }
            ACTION_RESET -> {
                AgentScheduler.cancelAll(context)
                AgentStore(context).apply {
                    saveState(AgentStateMachine.Initial)
                    clearEnrollmentToken()
                    clearActiveShift()
                    // A kiosk pause from an earlier run would make the next kiosk check vacuous.
                    setKioskPausedUntil(0L)
                    setExitPinThrottle(id.cendoryx.agent.core.ExitPinThrottle())
                }
                AgentSync.clearOutbox(context)
                Log.i(TAG, "debug agent state cleared; credential redacted")
            }
        }
    }

    companion object {
        const val ACTION_PROVISION = "id.cendoryx.agent.DEBUG_PROVISION"
        const val ACTION_SYNC = "id.cendoryx.agent.DEBUG_SYNC"
        const val ACTION_FORCE_RENEW = "id.cendoryx.agent.DEBUG_FORCE_RENEW"
        const val ACTION_SHIFT_LOGIN = "id.cendoryx.agent.DEBUG_SHIFT_LOGIN"
        const val ACTION_SHIFT_LOGOUT = "id.cendoryx.agent.DEBUG_SHIFT_LOGOUT"
        const val ACTION_RESET = "id.cendoryx.agent.DEBUG_RESET"
        const val EXTRA_SERVER = "server"
        const val EXTRA_TOKEN = "token"
        const val EXTRA_PINS = "server_spki_pins"
        const val EXTRA_EMPLOYEE = "employee"
        private const val TAG = "CendoryxDebugProvision"
    }
}
