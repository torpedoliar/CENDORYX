package id.cendoryx.agent.admin

import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler

class CendoryxAdminReceiver : DeviceAdminReceiver() {
    /**
     * Legacy completion path (API 26-28 QR / NFC provisioning). On Android 10+ the
     * same extras also arrive at [AdminPolicyComplianceActivity]; handling both is
     * idempotent because [Provisioning.accept] simply overwrites the stored config.
     */
    override fun onProfileProvisioningComplete(context: Context, intent: Intent) {
        val extras: PersistableBundle? = Provisioning.adminExtras(intent)
        Provisioning.accept(context, extras)
    }

    override fun onEnabled(context: Context, intent: Intent) {
        Log.i(TAG, "device admin enabled")
    }

    override fun onLockTaskModeExiting(context: Context, intent: Intent) {
        if (!AgentStore(context).isKioskPaused()) {
            Log.w(TAG, "lock task exiting outside admin pause; scheduling sync")
            runCatching { AgentScheduler.syncNow(context) }
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onPasswordChanged(context: Context, intent: Intent) {
        Log.i(TAG, "screen lock changed; scheduling sync")
        runCatching { AgentScheduler.syncNow(context) }
    }

    companion object {
        private const val TAG = "CendoryxAdmin"
        fun component(context: Context) = ComponentName(context, CendoryxAdminReceiver::class.java)
        fun isDeviceOwner(context: Context): Boolean {
            val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return false
            return dpm.isDeviceOwnerApp(context.packageName)
        }
    }
}
