package id.cendoryx.agent.sync

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.IntentSender
import android.content.pm.PackageInstaller
import android.os.Build
import id.cendoryx.agent.core.ExecutionResult
import java.util.UUID
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException

internal fun packageResultPendingIntentFlags(sdk: Int): Int =
    if (sdk >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0

/** Wait on the sync worker, not the receiver's main thread. Each callback has a private target. */
internal fun awaitPackageOperation(
    context: Context,
    dispatch: (IntentSender) -> Unit,
): PackageOperationResult? {
    val action = context.packageName + ".PACKAGE_RESULT." + UUID.randomUUID()
    val result = CompletableFuture<PackageOperationResult>()
    val receiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            val status = if (intent.hasExtra(PackageInstaller.EXTRA_STATUS)) {
                intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
            } else null
            result.complete(PackageOperationResult(status, intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)))
        }
    }
    // The installer fills in EXTRA_STATUS on send. The package-scoped intent satisfies Android
    // 14's mutable PendingIntent requirement. A signature permission protects the receiver before API 33.
    val pending = PendingIntent.getBroadcast(context, 0, Intent(action).setPackage(context.packageName),
        packageResultPendingIntentFlags(Build.VERSION.SDK_INT))
    try {
        val filter = IntentFilter(action)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag")
            context.registerReceiver(receiver, filter, context.packageName + ".permission.PACKAGE_RESULT", null)
        }
        try {
            dispatch(pending.intentSender)
            return result.get(120, TimeUnit.SECONDS)
        } catch (_: TimeoutException) {
            return null
        } finally {
            context.unregisterReceiver(receiver)
        }
    } finally {
        pending.cancel()
    }
}

internal data class PackageOperationResult(val status: Int?, val message: String?) {
    fun toExecutionResult(operation: String, checkState: () -> String?): ExecutionResult {
        val finalStatus = status ?: return ExecutionResult.Failed("$operation callback missing status")
        if (finalStatus == PackageInstaller.STATUS_SUCCESS) {
            return checkState()?.let { ExecutionResult.Failed(it) } ?: ExecutionResult.Succeeded
        }
        val why = message?.trim()?.take(120)
        return ExecutionResult.Failed(
            when (finalStatus) {
                PackageInstaller.STATUS_PENDING_USER_ACTION -> "$operation requires user action"
                else -> "$operation failed: " + (if (why.isNullOrEmpty()) "status $finalStatus" else why)
            },
        )
    }
}
