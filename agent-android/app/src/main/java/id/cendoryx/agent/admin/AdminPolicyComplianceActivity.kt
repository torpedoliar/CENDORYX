package id.cendoryx.agent.admin

import android.app.Activity
import android.os.Bundle

/**
 * Android 10+: last provisioning step, already running as Device Owner. Admin
 * extras (server + token) arrive here. Baseline policies are NOT applied yet
 * (stub, ADR 0030); we only persist the config and start the agent service.
 */
class AdminPolicyComplianceActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        Provisioning.accept(this, Provisioning.adminExtras(intent))
        // Always OK: a malformed QR must not brick setup; status screen shows the error.
        setResult(RESULT_OK)
        finish()
    }
}
