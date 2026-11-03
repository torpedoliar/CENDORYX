package id.cendoryx.agent.core

/** Where the agent is in its lifecycle. Only [ENROLLED] may talk to the device endpoints. */
enum class AgentPhase { UNENROLLED, ENROLLED, REENROLL_REQUIRED }

/** Persisted agent state. [credential] is stored encrypted by the Android layer. */
data class AgentState(
    val phase: AgentPhase,
    val credential: AgentCredential? = null,
    val lastError: String? = null,
) {
    override fun toString(): String = "AgentState(phase=$phase, lastError=$lastError)"
}

/**
 * The re-enroll state machine (ADR 0035). One rule matters most: a rejected credential moves
 * the agent to [AgentPhase.REENROLL_REQUIRED] **once** and clears the secret, so the next
 * sync returns without any network call instead of hammering a server that already said 401.
 */
object AgentStateMachine {
    val Initial = AgentState(AgentPhase.UNENROLLED)

    /** A state read back from disk may disagree with itself after a partial write. */
    fun normalize(state: AgentState): AgentState {
        val credential = state.credential
        return when {
            // An empty secret is the legitimate certificate-only shape (ADR 0032 §3: the
            // server blanks the bearer once it issues a client certificate, and the device
            // authenticates over mTLS); only a credential without a device id is corrupt.
            state.phase == AgentPhase.ENROLLED && (credential == null || credential.deviceId.isEmpty()) ->
                AgentState(AgentPhase.REENROLL_REQUIRED, null, state.lastError ?: "credential missing")
            state.phase != AgentPhase.ENROLLED && credential != null -> state.copy(credential = null)
            else -> state
        }
    }

    fun canSync(state: AgentState, nowEpochMs: Long): Boolean =
        state.phase == AgentPhase.ENROLLED && state.credential?.isExpired(nowEpochMs) == false

    /** New QR material arrived: the old credential (if any) is worthless, start over. */
    fun onConfigAccepted(): AgentState = Initial

    fun onEnrolled(credential: AgentCredential): AgentState = AgentState(AgentPhase.ENROLLED, credential, null)

    /**
     * 401/403 from any device endpoint, or a refused enrollment: the credential/token is dead,
     * so the agent must wait for a new QR instead of retrying. Idempotent by design — a second
     * rejection is a no-op, which is what stops the "401 every 15 minutes" loop.
     */
    fun onUnauthorized(state: AgentState, reason: String): AgentState = when (state.phase) {
        AgentPhase.REENROLL_REQUIRED -> state
        else -> AgentState(AgentPhase.REENROLL_REQUIRED, null, reason)
    }

    fun onExpired(state: AgentState, nowEpochMs: Long): AgentState =
        if (state.phase == AgentPhase.ENROLLED && state.credential?.isExpired(nowEpochMs) == true) {
            onUnauthorized(state, "credential expired")
        } else {
            state
        }
}

/**
 * Mutable holder around [AgentStateMachine] that persists every real transition exactly once.
 * [persist] is not called for a no-op event, so the Android layer can write on every change
 * without worrying about write amplification.
 */
class AgentSession(initial: AgentState, private val persist: (AgentState) -> Unit = {}) {
    var state: AgentState = AgentStateMachine.normalize(initial)
        private set

    fun canSync(nowEpochMs: Long): Boolean = AgentStateMachine.canSync(state, nowEpochMs)

    fun onEnrolled(credential: AgentCredential) = apply(AgentStateMachine.onEnrolled(credential))

    fun onUnauthorized(reason: String) = apply(AgentStateMachine.onUnauthorized(state, reason))

    fun onExpired(nowEpochMs: Long) = apply(AgentStateMachine.onExpired(state, nowEpochMs))

    fun onConfigAccepted() = apply(AgentStateMachine.onConfigAccepted())

    private fun apply(next: AgentState) {
        if (next == state) return
        state = next
        persist(next)
    }
}