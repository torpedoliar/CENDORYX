package id.cendoryx.agent.admin

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.store.AgentStore

/**
 * Release-safe USB ADB provisioning entry point guarded by `android.permission.DUMP` (held by
 * ADB shell, never normal apps), [CendoryxAdminReceiver.isDeviceOwner], and unenrolled state.
 * Works across all Android brands after skipping Setup Wizard offline with 0 accounts.
 */
class UsbProvisionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != ACTION_USB_PROVISION) return
        val isDo = CendoryxAdminReceiver.isDeviceOwner(context)
        val st = AgentStore(context).state()
        if (!EnrollmentConfig.canAcceptUsbProvision(isDo, st.phase, st.credential != null)) {
            Log.w(TAG, "usb provisioning refused: deviceOwner=$isDo phase=${st.phase}")
            return
        }
        val server = intent.getStringExtra(EnrollmentConfig.KEY_SERVER) ?: return
        val token = intent.getStringExtra(EnrollmentConfig.KEY_TOKEN) ?: return
        val bundle = PersistableBundle().apply {
            putString(EnrollmentConfig.KEY_SERVER, server)
            putString(EnrollmentConfig.KEY_TOKEN, token)
            intent.getStringExtra(EnrollmentConfig.KEY_PINS)?.let {
                putString(EnrollmentConfig.KEY_PINS, it)
            }
        }
        val result = Provisioning.accept(context, bundle)
        Log.i(TAG, "usb provisioning processed: " + result.javaClass.simpleName + "; token redacted")
    }

    companion object {
        private const val TAG = "CendoryxUsbProvision"
        const val ACTION_USB_PROVISION = "id.cendoryx.agent.USB_PROVISION"
    }
}
