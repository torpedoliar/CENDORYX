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
    object Wipe : CommandAction()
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

object CommandMapping {
    const val WIPE_CONFIRMATION_REASON = "wipe requires on-device confirmation"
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
        "wipe" -> CommandAction.Wipe
        else -> CommandAction.Unsupported("unsupported command type: " + safeType(command.type))
    }

    /** Types come from the server but are echoed into an ack reason: keep them tame. */
    private fun safeType(raw: String): String {
        val trimmed = raw.trim()
        if (trimmed.isEmpty() || trimmed.length > 64) return "unknown"
        return if (trimmed.all { it.isLetterOrDigit() || it == '_' || it == '-' || it == '.' }) trimmed else "unknown"
    }
}
