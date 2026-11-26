package id.cendoryx.agent.ui

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.media.projection.MediaProjectionManager
import android.os.Bundle
import id.cendoryx.agent.sync.RemoteSessionService

/**
 * Prompts the standard OS screen-capture dialog when Remote View is requested (Task 22)
 * and forwards the projection token straight to [RemoteSessionService].
 */
class RemoteConsentActivity : Activity() {
    private var requested = false
    private lateinit var sessionId: String
    private var maxIdleSeconds: Int = 300

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        sessionId = intent.getStringExtra(EXTRA_SESSION_ID).orEmpty()
        maxIdleSeconds = intent.getIntExtra(EXTRA_MAX_IDLE, 300)
        if (sessionId.isBlank()) {
            finish()
            return
        }
        requested = savedInstanceState?.getBoolean(KEY_REQUESTED) == true
        if (!requested) {
            requested = true
            val mpm = getSystemService(MediaProjectionManager::class.java)
            if (mpm == null) {
                RemoteSessionService.reportStartError(sessionId, "media projection unavailable")
                finish()
                return
            }
            @Suppress("DEPRECATION")
            startActivityForResult(mpm.createScreenCaptureIntent(), REQ_CAPTURE)
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean(KEY_REQUESTED, requested)
        super.onSaveInstanceState(outState)
    }

    @Suppress("DEPRECATION")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        if (requestCode == REQ_CAPTURE) {
            if (resultCode == RESULT_OK && data != null) {
                RemoteSessionService.startSession(this, sessionId, maxIdleSeconds, resultCode, data)
            } else {
                RemoteSessionService.reportStartError(sessionId, "media projection denied")
            }
            finish()
            return
        }
        super.onActivityResult(requestCode, resultCode, data)
    }

    companion object {
        private const val REQ_CAPTURE = 7401
        private const val EXTRA_SESSION_ID = "session_id"
        private const val EXTRA_MAX_IDLE = "max_idle_seconds"
        private const val KEY_REQUESTED = "requested"

        fun launch(context: Context, sessionId: String, maxIdleSeconds: Int) {
            val i = Intent(context, RemoteConsentActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)
                .putExtra(EXTRA_SESSION_ID, sessionId)
                .putExtra(EXTRA_MAX_IDLE, maxIdleSeconds)
            context.startActivity(i)
        }
    }
}
