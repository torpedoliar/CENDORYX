package id.cendoryx.agent.sync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.admin.DevicePolicyManager
import android.content.Context
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentCommand
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.CommandExecutor
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.store.AgentStore

/**
 * Turns a [CommandAction] into an Android effect. `lock`/`reboot` need Device Owner;
 * `message` needs notifications to be enabled (the agent grants itself POST_NOTIFICATIONS as
 * Device Owner). `wipe` is refused here by construction — [id.cendoryx.agent.core.SyncEngine]
 * only ever asks the UI to confirm it.
 */
class AndroidCommandExecutor(
    private val context: Context,
    private val store: AgentStore,
) : CommandExecutor {

    override fun execute(action: CommandAction): ExecutionResult = when (action) {
        is CommandAction.ShowMessage -> showMessage(action.text)
        is CommandAction.Lock -> lockNow()
        is CommandAction.Reboot -> reboot()
        is CommandAction.Wipe -> ExecutionResult.Failed("wipe is never executed by the sync loop")
        is CommandAction.Unsupported -> ExecutionResult.Failed(action.reason)
    }

    override fun requestWipeConfirmation(command: AgentCommand) {
        store.savePendingWipe(command)
    }

    private fun showMessage(text: String): ExecutionResult {
        val manager = context.getSystemService(NotificationManager::class.java)
            ?: return ExecutionResult.Failed("notification service unavailable")
        if (!manager.areNotificationsEnabled()) {
            return ExecutionResult.Failed("notifications are disabled on this device")
        }
        ensureChannel(manager)
        val notification = Notification.Builder(context, COMMAND_CHANNEL_ID)
            .setContentTitle(context.getString(R.string.command_message_title))
            .setContentText(text)
            .setStyle(Notification.BigTextStyle().bigText(text))
            .setSmallIcon(android.R.drawable.ic_dialog_email)
            .setAutoCancel(true)
            .build()
        return try {
            manager.notify(COMMAND_NOTIFICATION_ID, notification)
            ExecutionResult.Succeeded
        } catch (e: SecurityException) {
            ExecutionResult.Failed("notification permission denied")
        }
    }

    private fun ensureChannel(manager: NotificationManager) {
        if (manager.getNotificationChannel(COMMAND_CHANNEL_ID) == null) {
            manager.createNotificationChannel(
                NotificationChannel(
                    COMMAND_CHANNEL_ID,
                    context.getString(R.string.command_channel_name),
                    NotificationManager.IMPORTANCE_HIGH,
                ),
            )
        }
    }

    private fun devicePolicy(): DevicePolicyManager? =
        context.getSystemService(DevicePolicyManager::class.java)

    private fun isDeviceOwner(dpm: DevicePolicyManager): Boolean =
        dpm.isDeviceOwnerApp(context.packageName)

    @Suppress("DEPRECATION")
    private fun lockNow(): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        return try {
            dpm.lockNow()
            ExecutionResult.Succeeded
        } catch (e: SecurityException) {
            ExecutionResult.Failed("lock rejected by the device")
        }
    }

    private fun reboot(): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        return try {
            dpm.reboot(CendoryxAdminReceiver.component(context))
            ExecutionResult.Succeeded
        } catch (e: SecurityException) {
            ExecutionResult.Failed("reboot rejected by the device")
        }
    }

    private companion object {
        const val COMMAND_CHANNEL_ID = "agent_commands"
        const val COMMAND_NOTIFICATION_ID = 2
    }
}