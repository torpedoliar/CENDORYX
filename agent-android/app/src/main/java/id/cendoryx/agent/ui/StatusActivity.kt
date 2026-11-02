package id.cendoryx.agent.ui

import android.app.Activity
import android.os.Bundle
import android.widget.Button
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.service.HeartbeatService
import id.cendoryx.agent.store.AgentStore

/** Minimal read-only status screen. Never shows the full enrollment token. */
class StatusActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_status)
        findViewById<Button>(R.id.start_service).setOnClickListener {
            HeartbeatService.start(this)
            render()
        }
    }

    override fun onResume() {
        super.onResume()
        render()
    }

    private fun render() {
        val store = AgentStore(this)
        val config = store.config()
        val owner = CendoryxAdminReceiver.isDeviceOwner(this)
        text(R.id.device_owner, R.string.status_device_owner, getString(if (owner) R.string.yes else R.string.no))
        val server = config?.serverUrl ?: store.configError()?.let { getString(R.string.not_configured) + " (" + it + ")" }
            ?: getString(R.string.not_configured)
        text(R.id.server, R.string.status_server, server)
        text(R.id.token, R.string.status_token, config?.let { EnrollmentConfig.mask(it.token) } ?: getString(R.string.absent))
        text(R.id.enrollment, R.string.status_enrollment, store.deviceId() ?: getString(R.string.not_configured))
        text(R.id.service, R.string.status_service, getString(if (HeartbeatService.isRunning) R.string.running else R.string.stopped))
    }

    private fun text(viewId: Int, fmt: Int, arg: String) {
        findViewById<TextView>(viewId).text = getString(fmt, arg)
    }
}
