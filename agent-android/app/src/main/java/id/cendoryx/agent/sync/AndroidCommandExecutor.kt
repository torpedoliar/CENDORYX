package id.cendoryx.agent.sync

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.os.Build
import id.cendoryx.agent.R
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentCommand
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.ApkDownloader
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.CommandExecutor
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.ResumableDownloads
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler
import java.io.File
import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executor
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/**
 * Turns a [CommandAction] into an Android effect. `lock`/`reboot` need Device Owner;
 * `message` needs notifications to be enabled (the agent grants itself POST_NOTIFICATIONS as
 * Device Owner). `wipe` runs after its success ack reached the server (ADR 0053).
 *
 * `install_app` downloads a catalog build through [ApkDownloader] (which verifies the
 * SHA-256), then commits it through a PackageInstaller session. Blocking is intentional:
 * the executor runs on the sync worker thread, never the main thread.
 */
class AndroidCommandExecutor(
    private val context: Context,
    private val store: AgentStore,
    private val apkDownloader: ApkDownloader? = null,
    private val resumeKiosk: (() -> ExecutionResult)? = null,
    private val resetRunner: (DevicePolicyManager) -> Unit = ::factoryReset,
    private val downloadProgressBytes: (String) -> Long = { sha ->
        ResumableDownloads.partialFile(File(context.filesDir, "download-partials"), sha)?.takeIf { it.isFile }?.length() ?: 0L
    },
    private val downloadSleep: (Long) -> Unit = Thread::sleep,
    private val downloadNowMs: () -> Long = { System.nanoTime() / 1_000_000L },
) : CommandExecutor {

    override fun execute(action: CommandAction): ExecutionResult = when (action) {
        is CommandAction.ShowMessage -> showMessage(action.text)
        is CommandAction.Lock -> lockNow()
        is CommandAction.Reboot -> reboot()
        is CommandAction.Ring -> RingService.play(context)
        is CommandAction.ResetPassword -> resetPassword(action.password)
        is CommandAction.Wipe -> wipe()
        is CommandAction.InstallApp -> installApp(action)
        is CommandAction.UninstallApp -> uninstallApp(action)
        is CommandAction.ClearAppData -> clearAppData(action.packageName)
        is CommandAction.PushFile -> pushFile(action)
        is CommandAction.RemoteSession -> startRemoteSession(action)
        is CommandAction.ResumeKiosk -> resumeKiosk?.invoke() ?: ExecutionResult.Failed("resume kiosk is unavailable")
        is CommandAction.Unsupported -> ExecutionResult.Failed(action.reason)
    }

    override fun wipeBlockedReason(): String? {
        val dpm = devicePolicy() ?: return "device policy service unavailable"
        if (!isDeviceOwner(dpm)) return "device owner required"
        return null
    }

    /**
     * Remote factory reset (ADR 0053). Runs only after the success ack reached the server;
     * on success the process dies with the data. A refusal here is logged — the ack already
     * left, so the next enrollment (or the 24 h credential fallback) tells the real story.
     */
    private fun wipe(): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        // A refusal can also happen inside system_server after wipeData returned normally (7-40):
        // the only tell is that the handset is still here. Stored before the call, past the
        // server's 1-minute wipeContactMargin; a reset that works erases it with everything else.
        runCatching {
            AgentScheduler.scheduleRetryAfter(context, WIPE_SURVIVED_CHECK_MS, AgentScheduler.WIPE_REPORT_WORK)
                .result.get(5, TimeUnit.SECONDS)
        }.onFailure { android.util.Log.w("CendoryxWipe", "could not schedule the follow-up: " + it.javaClass.simpleName) }
        return try {
            resetRunner(dpm)
            ExecutionResult.Succeeded
        } catch (_: InterruptedException) {
            Thread.currentThread().interrupt()
            ExecutionResult.Succeeded
        } catch (e: RuntimeException) {
            android.util.Log.e("CendoryxWipe", "the platform rejected the wipe after the ack", e)
            ExecutionResult.Failed("wipe rejected by the device: " + e.javaClass.simpleName)
        }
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

    /**
     * New screen-lock PIN/password through the reset token armed after enrollment (ADR 0054).
     * The token only works once it is active: immediately when the device had no lock at
     * arming time, otherwise after the next unlock — the failure reason says which.
     */
    private fun resetPassword(password: String): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        val admin = id.cendoryx.agent.admin.CendoryxAdminReceiver.component(context)
        val token = store.resetPasswordToken() ?: return ExecutionResult.Failed("reset token is not armed yet")
        if (!dpm.isResetPasswordTokenActive(admin)) {
            return ExecutionResult.Failed("reset token is not active yet: unlock the device once")
        }
        return try {
            if (dpm.resetPasswordWithToken(admin, password, token, 0)) ExecutionResult.Succeeded
            else ExecutionResult.Failed("password does not meet the device password policy")
        } catch (e: SecurityException) {
            ExecutionResult.Failed("reset rejected by the device")
        } catch (e: IllegalStateException) {
            ExecutionResult.Failed("reset token is not usable")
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

    /** Download, verify (inside the downloader), then silent-install one catalog build. */
    private fun installApp(action: CommandAction.InstallApp): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        val downloader = apkDownloader ?: return ExecutionResult.Failed("apk download is unavailable")
        val dest = File(context.cacheDir, "command-" + action.releaseId + ".apk")
        return try {
            when (val res = downloadWithRetry(downloader, action, dest)) {
                is AgentResponse.Success -> Unit
                is AgentResponse.Unauthorized -> return ExecutionResult.Failed("apk download refused (HTTP " + res.status + ")")
                is AgentResponse.Retryable -> return ExecutionResult.Failed("apk download failed: " + (res.reason ?: "network"))
                is AgentResponse.Rejected -> return ExecutionResult.Failed("apk download rejected: " + (res.reason ?: "refused"))
            }
            installSession(installerFor(), action.packageName, dest, action.versionCode)
        } finally {
            dest.delete()
        }
    }

    private fun downloadWithRetry(
        downloader: ApkDownloader,
        action: CommandAction.InstallApp,
        dest: File,
    ): AgentResponse<Unit> = ResumableDownloads.downloadWithRetry(
        progressBytes = { downloadProgressBytes(action.sha256) },
        sleep = downloadSleep,
        nowMs = downloadNowMs,
    ) {
        downloader.download(action, dest)
    }

    private fun installerFor(): android.content.pm.PackageInstaller =
        context.packageManager.packageInstaller ?: throw IOException("package installer unavailable")

    /**
     * Installs one already-verified APK file (T8): the self-update path calls this from the
     * heartbeat hook with the server-resolved package name; install_app reaches it through
     * its downloaded file. The process dies committing its own update — confirmation is
     * the next heartbeat's version code, never an ack (ADR 0015).
     */
    fun installApk(packageName: String, apk: File, expectedVersionCode: Long): ExecutionResult {
        val installer = context.packageManager.packageInstaller
            ?: return ExecutionResult.Failed("package installer unavailable")
        return try {
            installSession(installer, packageName, apk, expectedVersionCode)
        } catch (e: SecurityException) {
            ExecutionResult.Failed("install rejected by the device")
        } catch (e: IOException) {
            ExecutionResult.Failed("install stream failed")
        }
    }

    private fun installSession(installer: android.content.pm.PackageInstaller, packageName: String, apk: File, expectedVersionCode: Long): ExecutionResult {
        val params = try {
            PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
                setAppPackageName(packageName)
                // Policy installs are the Device Owner's job; the platform records the reason.
                setInstallReason(PackageManager.INSTALL_REASON_POLICY)
            }
        } catch (e: IllegalArgumentException) {
            return ExecutionResult.Failed("installer rejected the package name")
        }
        val sessionId = try {
            installer.createSession(params)
        } catch (e: IOException) {
            return ExecutionResult.Failed("could not open an install session")
        } catch (e: SecurityException) {
            return ExecutionResult.Failed("install session refused by the device")
        }
        var committed = false
        try {
            installer.openSession(sessionId).use { session ->
                apk.inputStream().use { input ->
                    session.openWrite("base.apk", 0, apk.length()).use { out ->
                        input.copyTo(out)
                        session.fsync(out)
                    }
                }
                // The commit result arrives as a broadcast; block this worker thread until
                // it lands or the timeout fires (the command ack must reflect the real end).
                val result = awaitPackageOperation(context) { sender ->
                    session.commit(sender)
                    committed = true
                } ?: return ExecutionResult.Failed("install timed out")
                return result.toExecutionResult("install") {
                    val installed = installedVersionCode(packageName)
                    when {
                        installed == null -> "install reported success but the package is missing"
                        installed < expectedVersionCode -> "install reported success but version $installed is installed"
                        else -> null
                    }
                }
            }
        } catch (e: SecurityException) {
            return ExecutionResult.Failed("install rejected by the device")
        } catch (e: IOException) {
            return ExecutionResult.Failed("install stream failed")
        } finally {
            // A committed session is owned by the system; only an abandoned one is cleaned.
            if (!committed) runCatching { installer.abandonSession(sessionId) }
        }
    }

    /**
     * Pushed file (T9): download through the same credential + digest verification into
     * the agent's private files dir (not the cache, which the system may purge mid-transfer),
     * then publish it to the shared Download/Cendoryx folder where the plant's apps and the
     * file manager can open it ([PublicDownloads]). The name arrived path-separator-free
     * (mapping), so it cannot escape that folder.
     */
    private fun pushFile(action: CommandAction.PushFile): ExecutionResult {
        val downloader = apkDownloader ?: return ExecutionResult.Failed("file download is unavailable")
        val staging = File(context.filesDir, "push-staging")
        if (!staging.exists() && !staging.mkdirs()) return ExecutionResult.Failed("could not stage the file")
        val dest = File(staging, action.sha256 + ".tmp")
        return try {
            val proxy = CommandAction.InstallApp(action.name, "push", 1, action.sha256, action.sizeBytes, action.url)
            when (val res = downloadWithRetry(downloader, proxy, dest)) {
                is AgentResponse.Success -> Unit
                is AgentResponse.Unauthorized -> return ExecutionResult.Failed("file download refused (HTTP " + res.status + ")")
                is AgentResponse.Retryable -> return ExecutionResult.Failed("file download failed: " + (res.reason ?: "network"))
                is AgentResponse.Rejected -> return ExecutionResult.Failed("file download rejected: " + (res.reason ?: "refused"))
            }
            // The digest was verified during the download; the published size is re-checked.
            val written = try {
                PublicDownloads.place(context, action.name, dest)
            } catch (e: IOException) {
                return ExecutionResult.Failed("could not place the file in Download/" + PublicDownloads.FOLDER + ": " + (e.message ?: e.javaClass.simpleName))
            }
            if (written != action.sizeBytes) return ExecutionResult.Failed("stored file size mismatch")
            ExecutionResult.Succeeded
        } catch (e: IOException) {
            ExecutionResult.Failed("file write failed")
        } finally {
            dest.delete()
        }
    }

    /**
     * Silent uninstall as Device Owner (ADR 0015). The broadcast is the platform's word;
     * the package manager is the fact. A package that was never installed reaches the
     * desired end state, so it reports succeeded rather than pretending it removed one.
     */
    // DELETE_PACKAGES is a protected permission the platform grants to the Device Owner at
    // provisioning; a manifest declaration would be a lint error for a non-system app.
    @android.annotation.SuppressLint("MissingPermission")
    private fun uninstallApp(action: CommandAction.UninstallApp): ExecutionResult {
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        val installer = context.packageManager.packageInstaller
            ?: return ExecutionResult.Failed("package installer unavailable")
        // The command's goal is "this package is not on the device". A device that never
        // had it is already there, so the platform is not asked to remove anything —
        // PackageInstaller answers FAILURE for an absent package, which would turn an
        // already-satisfied request into a false alarm.
        if (installedVersionCode(action.packageName) == null) {
            return ExecutionResult.Succeeded
        }
        val result = try {
            awaitPackageOperation(context) { sender -> installer.uninstall(action.packageName, sender) }
        } catch (e: SecurityException) {
            return ExecutionResult.Failed("uninstall rejected by the device")
        } catch (e: IllegalArgumentException) {
            return ExecutionResult.Failed("uninstaller rejected the package name")
        } ?: return ExecutionResult.Failed("uninstall timed out")
        return result.toExecutionResult("uninstall") {
            if (installedVersionCode(action.packageName) == null) null
            else "uninstall reported success but the package is present"
        }
    }

    /** Clears another app's user data without uninstalling it; never clears the agent itself. */
    private fun clearAppData(packageName: String): ExecutionResult {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) {
            return ExecutionResult.Failed("clear_app_data requires Android 9 or newer")
        }
        val dpm = devicePolicy() ?: return ExecutionResult.Failed("device policy service unavailable")
        if (!isDeviceOwner(dpm)) return ExecutionResult.Failed("device owner required")
        if (packageName.equals(context.packageName, ignoreCase = true)) {
            return ExecutionResult.Failed("cannot clear Cendoryx agent data")
        }
        if (installedVersionCode(packageName) == null) {
            return ExecutionResult.Failed("package not installed")
        }
        val succeeded = AtomicReference<Boolean?>(null)
        val latch = CountDownLatch(1)
        return try {
            dpm.clearApplicationUserData(
                CendoryxAdminReceiver.component(context),
                packageName,
                Executor(Runnable::run),
            ) { _, ok ->
                succeeded.set(ok)
                latch.countDown()
            }
            if (!latch.await(CLEAR_DATA_TIMEOUT_SECONDS, TimeUnit.SECONDS)) {
                ExecutionResult.Failed("clear_app_data timed out")
            } else if (succeeded.get() == true) {
                ExecutionResult.Succeeded
            } else {
                ExecutionResult.Failed("clear_app_data rejected by system")
            }
        } catch (e: SecurityException) {
            ExecutionResult.Failed("clear_app_data rejected by the device")
        } catch (e: IllegalArgumentException) {
            ExecutionResult.Failed("clear_app_data rejected package name")
        }
    }

    /** The version code the platform reports for [pkg], or null when it is not installed. */
    @Suppress("DEPRECATION")
    private fun installedVersionCode(pkg: String): Long? = try {
        val info = context.packageManager.getPackageInfo(pkg, 0)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) info.longVersionCode else info.versionCode.toLong()
    } catch (e: PackageManager.NameNotFoundException) {
        null
    }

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

    private fun startRemoteSession(action: CommandAction.RemoteSession): ExecutionResult {
        if (RemoteSessionService.isRunning) {
            return ExecutionResult.Failed("remote session already active")
        }
        RemoteSessionService.prepareWaiter(action.sessionId)
        try {
            id.cendoryx.agent.ui.RemoteConsentActivity.launch(context, action.sessionId, action.maxIdleSeconds)
        } catch (e: Exception) {
            RemoteSessionService.reportStartError(action.sessionId, "cannot prompt screen capture")
            return ExecutionResult.Failed("cannot prompt screen capture")
        }
        val err = RemoteSessionService.awaitSessionStart(action.sessionId, 45)
        return if (err == null) ExecutionResult.Succeeded else ExecutionResult.Failed(err)
    }

    companion object {
        /** Late enough that a handset really resetting is gone, not contacting the server. */
        const val WIPE_SURVIVED_CHECK_MS = 90_000L

        /**
         * Factory reset as Device Owner. Android 14 (API 34) refuses wipeData on the system
         * user for apps targeting 34+ (IllegalStateException); wipeDevice is the replacement.
         */
        fun factoryReset(dpm: DevicePolicyManager) {
            if (android.os.Build.VERSION.SDK_INT >= 34) dpm.wipeDevice(0) else dpm.wipeData(0)
        }

        private const val COMMAND_CHANNEL_ID = "agent_commands"
        private const val COMMAND_NOTIFICATION_ID = 2
        private const val CLEAR_DATA_TIMEOUT_SECONDS = 30L
    }
}
