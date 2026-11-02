package id.cendoryx.agent.admin

import android.Manifest
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.PersistableBundle
import android.util.Log
import id.cendoryx.agent.BuildConfig
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.core.ParseResult
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler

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

    /**
     * Parses, persists and schedules the agent. Returns the parse outcome.
     *
     * Provisioning runs as a broadcast receiver / transparent activity, so no foreground
     * service is started from here (Android 12+ background start limits). The actual work is a
     * WorkManager one-shot plus the 15-minute periodic request (ADR 0035).
     */
    fun accept(context: Context, extras: PersistableBundle?): ParseResult {
        val result = EnrollmentConfig.parse(flatten(extras), allowCleartextDev = BuildConfig.ALLOW_CLEARTEXT_DEV)
        val store = AgentStore(context)
        when (result) {
            is ParseResult.Ok -> {
                val keptCredential = store.applyConfig(result.config)
                Log.i(TAG, "enrollment config accepted: " + result.config + " (existing credential kept: " + keptCredential + ")")
                grantAgentPermissions(context)
                AgentScheduler.schedulePeriodic(context)
                AgentScheduler.syncNow(context)
            }
            is ParseResult.Invalid -> {
                store.saveConfigError(result.error.name)
                // A malformed QR must not destroy a working enrollment: only the error is stored.
                Log.w(TAG, "enrollment config rejected: " + result.error)
            }
            ParseResult.Missing -> Log.w(TAG, "no admin extras bundle in provisioning intent")
        }
        return result
    }

    /**
     * Device Owner grants the agent its own runtime permissions without a dialog:
     * POST_NOTIFICATIONS so an admin `message` is visible on API 33+, and READ_PHONE_STATE so
     * the hardware serial can seed the enrollment device key (ADR 0033/0035). Failures are
     * logged and ignored — the agent degrades (minted device key, ack failed for messages).
     */
    private fun grantAgentPermissions(context: Context) {
        val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return
        if (!dpm.isDeviceOwnerApp(context.packageName)) return
        val permissions = mutableListOf(Manifest.permission.READ_PHONE_STATE)
        if (Build.VERSION.SDK_INT >= 33) permissions.add(Manifest.permission.POST_NOTIFICATIONS)
        for (permission in permissions) {
            if (context.checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED) continue
            try {
                dpm.setPermissionGrantState(
                    CendoryxAdminReceiver.component(context),
                    context.packageName,
                    permission,
                    DevicePolicyManager.PERMISSION_GRANT_STATE_GRANTED,
                )
            } catch (e: SecurityException) {
                Log.w(TAG, "could not grant " + permission)
            } catch (e: IllegalArgumentException) {
                Log.w(TAG, "permission is not granted by policy: " + permission)
            }
        }
    }
}
