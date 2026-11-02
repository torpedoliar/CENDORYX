package id.cendoryx.agent.admin

import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.BuildConfig
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.ParseResult
import id.cendoryx.agent.service.HeartbeatService
import id.cendoryx.agent.store.AgentStore

/** Android glue: PersistableBundle -> Map -> pure-Kotlin [EnrollmentConfig] parser. */
object Provisioning {
    private const val TAG = "CendoryxProvisioning"

    fun adminExtras(intent: Intent?): PersistableBundle? {
        intent ?: return null
        return if (Build.VERSION.SDK_INT >= 33) {
            intent.getParcelableExtra(DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE, PersistableBundle::class.java)
        } else {
            @Suppress("DEPRECATION")
            intent.getParcelableExtra(DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE)
        }
    }

    fun flatten(bundle: PersistableBundle?): Map<String, Any?>? {
        bundle ?: return null
        @Suppress("DEPRECATION")
        return bundle.keySet().associateWith { bundle.get(it) }
    }

    /** Parses, persists and (if valid) starts the agent. Returns the parse outcome. */
    fun accept(context: Context, extras: PersistableBundle?): ParseResult {
        val result = EnrollmentConfig.parse(flatten(extras), allowCleartextDev = BuildConfig.ALLOW_CLEARTEXT_DEV)
        val store = AgentStore(context)
        when (result) {
            is ParseResult.Ok -> {
                store.saveConfig(result.config)
                Log.i(TAG, "enrollment config accepted: " + result.config)
                HeartbeatService.start(context)
            }
            is ParseResult.Invalid -> {
                store.saveConfigError(result.error.name)
                Log.w(TAG, "enrollment config rejected: " + result.error)
            }
            ParseResult.Missing -> Log.w(TAG, "no admin extras bundle in provisioning intent")
        }
        return result
    }
}
