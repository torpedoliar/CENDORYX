package id.cendoryx.agent.admin

import android.app.Activity
import android.app.admin.DevicePolicyManager
import android.content.Intent
import android.os.Build
import android.os.Bundle

/**
 * Android 10+ (API 29): setup wizard asks which mode to provision. Cendoryx is
 * company-owned only, so we always answer FULLY_MANAGED_DEVICE (Device Owner),
 * or cancel when the platform does not offer it (API 31+ allowed-modes list).
 */
class GetProvisioningModeActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT < 29) { setResult(RESULT_CANCELED); finish(); return }
        val allowed = if (Build.VERSION.SDK_INT >= 31) {
            intent.getIntegerArrayListExtra(DevicePolicyManager.EXTRA_PROVISIONING_ALLOWED_PROVISIONING_MODES)
        } else null
        val fullyManaged = DevicePolicyManager.PROVISIONING_MODE_FULLY_MANAGED_DEVICE
        if (allowed != null && fullyManaged !in allowed) {
            setResult(RESULT_CANCELED)
        } else {
            setResult(RESULT_OK, Intent().putExtra(DevicePolicyManager.EXTRA_PROVISIONING_MODE, fullyManaged))
        }
        finish()
    }
}
