package id.cendoryx.agent.core

/**
 * What the agent should do with a claimed command. Pure mapping (ADR 0035): the Android
 * layer turns an action into a notification or a DevicePolicyManager call; [CommandAction.Wipe]
 * is deliberately never executed by the loop.
 */
sealed class CommandAction {
    data class ShowMessage(val text: String) : CommandAction()
    object Lock : CommandAction()
    object Reboot : CommandAction()

    /** Sound the alarm at full volume for a fixed time so a misplaced device can be found. */
    object Ring : CommandAction()

    /**
     * Set a new screen-lock PIN/password with the reset token armed after enrollment
     * (ADR 0054). [toString] never prints the password, so a stray log line cannot leak it.
     */
    class ResetPassword(val password: String) : CommandAction() {
        override fun toString(): String = "ResetPassword(password=***)"
        override fun equals(other: Any?): Boolean = other is ResetPassword && other.password == password
        override fun hashCode(): Int = password.hashCode()
    }
    object Wipe : CommandAction()

    /**
     * Silent install of one catalog build (Fase 2, App Catalog). The payload is fully
     * self-describing: the agent downloads [url] (a path on its own server), verifies
     * [sha256], and the install must land [packageName]/[versionCode].
     */
    data class InstallApp(
        val releaseId: String,
        val packageName: String,
        val versionCode: Long,
        val sha256: String,
        val sizeBytes: Long,
        val url: String,
    ) : CommandAction()

    /**
     * Silent uninstall of one application id (ADR 0015). Device Owner removes it without
     * a prompt; a package that is not installed reports succeeded with the absence noted.
     */
    data class UninstallApp(val packageName: String) : CommandAction()

    /**
     * Clears one installed application's user data without uninstalling it (API 28+).
     * Never targets the Cendoryx agent itself.
     */
    data class ClearAppData(val packageName: String) : CommandAction()

    /**
     * One pushed file (T9): the download verifies [sha256] and the file lands inside the
     * agent's own storage as [name] — never anywhere else on the device.
     */
    data class PushFile(val name: String, val sha256: String, val sizeBytes: Long, val url: String) : CommandAction()

    /**
     * Live screen viewing relay session (Task 22).
     */
    data class RemoteSession(val sessionId: String, val maxIdleSeconds: Int) : CommandAction()

    /**
     * Clears an active admin-PIN pause and immediately re-enters kiosk mode.
     */
    object ResumeKiosk : CommandAction()

    data class Unsupported(val reason: String) : CommandAction()
}

/** Body sent to POST /v1/agent/commands/{id}/ack. */
data class AckOutcome(val result: String, val reason: String?) {
    companion object {
        const val SUCCEEDED = "succeeded"
        const val FAILED = "failed"
        const val MAX_REASON_CHARS = 200
        const val UNKNOWN_FAILURE = "unknown failure"

        val Succeeded = AckOutcome(SUCCEEDED, null)

        fun failed(reason: String): AckOutcome = AckOutcome(FAILED, sanitizeReason(reason))

        /**
         * The server stores [reason] verbatim in `command.failure_reason`; keep it short,
         * single-line and free of anything secret. A blank reason would be a useless history
         * row, so it becomes a constant instead.
         */
        fun sanitizeReason(reason: String): String {
            val collapsed = reason.trim().replace(Regex("\\s+"), " ")
            if (collapsed.isEmpty()) return UNKNOWN_FAILURE
            return if (collapsed.length <= MAX_REASON_CHARS) collapsed else collapsed.take(MAX_REASON_CHARS - 1) + "…"
        }
    }

    init {
        require(result == SUCCEEDED || result == FAILED) { "result must be succeeded or failed" }
    }
}

/**
 * Fetches one catalog APK into [dest] and verifies its hash. Injected into the executor so
 * the network stack and the Device Owner install path stay separable (and the JVM tests can
 * fake the download).
 */
fun interface ApkDownloader {
    fun download(action: CommandAction.InstallApp, dest: java.io.File): AgentResponse<Unit>
}

object CommandMapping {
    const val MAX_MESSAGE_CHARS = 500

    /**
     * Maps a wire command to an action. Unknown types and a `message` without text become
     * [CommandAction.Unsupported]: the loop then acks `failed` with the reason instead of
     * silently dropping work the server believes was delivered.
     */
    fun actionFor(command: AgentCommand): CommandAction = when (command.type) {
        "message" -> {
            val text = (command.payload["text"] as? String)?.trim().orEmpty()
            if (text.isEmpty()) {
                CommandAction.Unsupported("message command without text")
            } else {
                CommandAction.ShowMessage(text.take(MAX_MESSAGE_CHARS))
            }
        }
        "lock" -> CommandAction.Lock
        "reboot" -> CommandAction.Reboot
        "ring" -> CommandAction.Ring
        "reset_password" -> {
            val password = command.payload["password"] as? String
            if (password == null || password.length < 4 || password.length > 64) {
                CommandAction.Unsupported("reset_password without a 4..64 character password")
            } else {
                CommandAction.ResetPassword(password)
            }
        }
        "wipe" -> CommandAction.Wipe
        "install_app" -> installApp(command)
        "uninstall_app" -> packageCommand(command, CommandAction::UninstallApp)
        "clear_app_data" -> packageCommand(command, CommandAction::ClearAppData)
        "push_file" -> pushFile(command)
        "remote_session" -> remoteSession(command)
        "resume_kiosk" -> CommandAction.ResumeKiosk
        else -> CommandAction.Unsupported("unsupported command type: " + safeType(command.type))
    }

    /** Upper bound mirrors the server's 100 MiB upload cap; a larger build is not real. */
    const val MAX_APK_BYTES = 100L * 1024 * 1024
    private val SHA256_RE = Regex("^[0-9a-f]{64}$")
    private val RELEASE_PATH_RE = Regex("^/v1/agent/apps/[0-9a-fA-F-]{36}/apk$")
    private val FILES_PATH_RE = Regex("^/v1/agent/files/[0-9a-f]{64}$")
    private val UUID_RE = Regex("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

    private fun remoteSession(command: AgentCommand): CommandAction {
        val sid = (command.payload["session_id"] as? String)?.trim().orEmpty()
        val idle = (command.payload["max_idle_seconds"] as? Number)?.toInt() ?: 0
        val extra = command.payload.keys - setOf("session_id", "max_idle_seconds")
        if (!UUID_RE.matches(sid) || idle < 30 || idle > 1800 || extra.isNotEmpty()) {
            return CommandAction.Unsupported("remote_session command is malformed")
        }
        return CommandAction.RemoteSession(sid.lowercase(), idle)
    }

    /**
     * A malformed install_app becomes Unsupported (acked failed with a reason) instead of
     * executing half an install: the package, the hash and the URL all have to be present
     * and well-formed before anything touches the disk.
     */
    private fun installApp(command: AgentCommand): CommandAction {
        val releaseId = (command.payload["release_id"] as? String)?.trim().orEmpty()
        val pkg = (command.payload["package"] as? String)?.trim().orEmpty()
        val sha = (command.payload["sha256"] as? String)?.trim()?.lowercase().orEmpty()
        val url = (command.payload["url"] as? String)?.trim().orEmpty()
        val versionCode = (command.payload["version_code"] as? Number)?.toLong() ?: 0L
        val sizeBytes = (command.payload["size_bytes"] as? Number)?.toLong() ?: 0L
        val malformed = releaseId.isEmpty() ||
            pkg.isEmpty() || pkg.length > 200 ||
            !SHA256_RE.matches(sha) ||
            !RELEASE_PATH_RE.matches(url) ||
            versionCode <= 0 ||
            sizeBytes <= 0 || sizeBytes > MAX_APK_BYTES
        if (malformed) return CommandAction.Unsupported("install_app command is malformed")
        return CommandAction.InstallApp(releaseId, pkg, versionCode, sha, sizeBytes, url)
    }

    /**
     * A malformed package-only command becomes Unsupported instead of acting on something the
     * admin did not name: exactly one well-formed package field, nothing else.
     */
    private fun packageCommand(command: AgentCommand, build: (String) -> CommandAction): CommandAction {
        val pkg = (command.payload["package"] as? String)?.trim().orEmpty()
        val extra = command.payload.keys - "package"
        if (pkg.isEmpty() || pkg.length > 200 || extra.isNotEmpty()) {
            return CommandAction.Unsupported("${command.type} command is malformed")
        }
        return build(pkg)
    }

    /**
     * A malformed push_file becomes Unsupported instead of writing somewhere unexpected:
     * one name without path separators, a well-formed digest and the files URL shape.
     */
    private fun pushFile(command: AgentCommand): CommandAction {
        val name = (command.payload["name"] as? String)?.trim().orEmpty()
        val sha = (command.payload["sha256"] as? String)?.trim()?.lowercase().orEmpty()
        val url = (command.payload["url"] as? String)?.trim().orEmpty()
        val size = (command.payload["size_bytes"] as? Number)?.toLong() ?: 0L
        val extra = command.payload.keys - setOf("name", "sha256", "size_bytes", "url")
        val malformed = extra.isNotEmpty() ||
            name.isEmpty() || name.length > 200 || name.contains('/') || name.contains('\\') ||
            !SHA256_RE.matches(sha) ||
            !FILES_PATH_RE.matches(url) ||
            size <= 0 || size > MAX_APK_BYTES
        if (malformed) return CommandAction.Unsupported("push_file command is malformed")
        return CommandAction.PushFile(name, sha, size, url)
    }

    /** Types come from the server but are echoed into an ack reason: keep them tame. */
    private fun safeType(raw: String): String {
        val trimmed = raw.trim()
        if (trimmed.isEmpty() || trimmed.length > 64) return "unknown"
        return if (trimmed.all { it.isLetterOrDigit() || it == '_' || it == '-' || it == '.' }) trimmed else "unknown"
    }
}
