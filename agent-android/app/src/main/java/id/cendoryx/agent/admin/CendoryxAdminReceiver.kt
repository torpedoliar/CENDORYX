package id.cendoryx.agent.admin

import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.PersistableBundle
import android.util.Log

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

    companion object {
        private const val TAG = "CendoryxAdmin"
        fun component(context: Context) = ComponentName(context, CendoryxAdminReceiver::class.java)
        fun isDeviceOwner(context: Context): Boolean {
            val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return false
            return dpm.isDeviceOwnerApp(context.packageName)
        }
    }
}
