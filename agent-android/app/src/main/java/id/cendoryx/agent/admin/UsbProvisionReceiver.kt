package id.cendoryx.agent.admin

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.ConfigError
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.ParseResult
import id.cendoryx.agent.store.AgentStore

/**
 * Release-safe USB ADB provisioning entry point guarded by `android.permission.DUMP` (held by
 * ADB shell, never normal apps), [CendoryxAdminReceiver.isDeviceOwner], and unenrolled state.
 * Works across all Android brands after skipping Setup Wizard offline with 0 accounts.
 */
class UsbProvisionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != ACTION_USB_PROVISION) {
            Log.w(TAG, "usb provisioning refused: invalid action")
            finish(Activity.RESULT_CANCELED, ERR_INVALID_ACTION)
            return
        }

        val isDo = CendoryxAdminReceiver.isDeviceOwner(context)
        val store = AgentStore(context)
        val st = try {
            store.state()
        } catch (e: Exception) {
            Log.e(TAG, "usb provisioning state read failed: ${e.javaClass.simpleName}")
            finish(Activity.RESULT_CANCELED, ERR_PERSIST_FAILED)
            return
        }

        if (!EnrollmentConfig.canAcceptUsbProvision(isDo, st.phase, st.credential != null)) {
            val code = when {
                !isDo -> ERR_NOT_DEVICE_OWNER
                st.phase == AgentPhase.ENROLLED && st.credential != null -> ERR_ALREADY_ENROLLED
                else -> ERR_PROVISION_REFUSED
            }
            Log.w(TAG, "usb provisioning refused: deviceOwner=$isDo phase=${st.phase} code=$code")
            finish(Activity.RESULT_CANCELED, code)
            return
        }

        val bundle = PersistableBundle().apply {
            intent.getStringExtra(EnrollmentConfig.KEY_SERVER)?.let {
                putString(EnrollmentConfig.KEY_SERVER, it)
            }
            intent.getStringExtra(EnrollmentConfig.KEY_TOKEN)?.let {
                putString(EnrollmentConfig.KEY_TOKEN, it)
            }
            intent.getStringExtra(EnrollmentConfig.KEY_PINS)?.let {
                putString(EnrollmentConfig.KEY_PINS, it)
            }
        }

        val result = try {
            Provisioning.accept(context, bundle)
        } catch (e: Exception) {
            Log.e(TAG, "usb provisioning persistence failed: ${e.javaClass.simpleName}")
            finish(Activity.RESULT_CANCELED, ERR_PERSIST_FAILED)
            return
        }

        when (result) {
            is ParseResult.Ok -> {
                val persisted = try {
                    store.config() != null
                } catch (e: Exception) {
                    Log.e(TAG, "usb provisioning verify failed: ${e.javaClass.simpleName}")
                    false
                }
                if (!persisted) {
                    Log.e(TAG, "usb provisioning persistence check failed")
                    finish(Activity.RESULT_CANCELED, ERR_PERSIST_FAILED)
                    return
                }
                Log.i(TAG, "usb provisioning processed: Ok; token redacted")
                finish(Activity.RESULT_OK, RESULT_OK)
            }
            is ParseResult.Invalid -> {
                val code = errorCodeFor(result.error)
                Log.w(TAG, "usb provisioning processed: Invalid(${result.error}) code=$code; token redacted")
                finish(Activity.RESULT_CANCELED, code)
            }
            ParseResult.Missing -> {
                Log.w(TAG, "usb provisioning processed: Missing code=$ERR_INVALID_SERVER")
                finish(Activity.RESULT_CANCELED, ERR_INVALID_SERVER)
            }
        }
    }

    private fun finish(code: Int, data: String) {
        // Non-ordered sendBroadcast() has no PendingResult; am broadcast always attaches one.
        try {
            setResultCode(code)
            setResultData(data)
        } catch (_: IllegalStateException) {
        }
    }

    companion object {
        private const val TAG = "CendoryxUsbProvision"
        const val ACTION_USB_PROVISION = "id.cendoryx.agent.USB_PROVISION"

        const val RESULT_OK = "OK"
        const val ERR_INVALID_ACTION = "ERR_INVALID_ACTION"
        const val ERR_NOT_DEVICE_OWNER = "ERR_NOT_DEVICE_OWNER"
        const val ERR_ALREADY_ENROLLED = "ERR_ALREADY_ENROLLED"
        const val ERR_PROVISION_REFUSED = "ERR_PROVISION_REFUSED"
        const val ERR_INVALID_SERVER = "ERR_INVALID_SERVER"
        const val ERR_MISSING_TOKEN = "ERR_MISSING_TOKEN"
        const val ERR_INVALID_TOKEN = "ERR_INVALID_TOKEN"
        const val ERR_MISSING_PINS = "ERR_MISSING_PINS"
        const val ERR_INVALID_PINS = "ERR_INVALID_PINS"
        const val ERR_PERSIST_FAILED = "ERR_PERSIST_FAILED"

        internal fun errorCodeFor(error: ConfigError): String = when (error) {
            ConfigError.SERVER_MISSING,
            ConfigError.SERVER_INVALID,
            ConfigError.SERVER_NOT_HTTPS,
            -> ERR_INVALID_SERVER
            ConfigError.TOKEN_MISSING -> ERR_MISSING_TOKEN
            ConfigError.TOKEN_MALFORMED -> ERR_INVALID_TOKEN
            ConfigError.PINS_MISSING -> ERR_MISSING_PINS
            ConfigError.PINS_MALFORMED -> ERR_INVALID_PINS
        }
    }
}
