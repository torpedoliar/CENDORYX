package id.cendoryx.agent.core

/** The device-facing calls the sync loop needs. Implemented by [HttpAgentApi]; faked in tests. */
interface AgentApi {
    fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant>
    fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<Unit>
    fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?>
    fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>>
    fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckDisposition>
}

/** Executes one mapped action. The Android implementation uses notifications and the DPM. */
interface CommandExecutor {
    fun execute(action: CommandAction): ExecutionResult

    /**
     * A `wipe` arrived. It is never executed here: the operator must confirm in the app
     * (ADR 0028 §4, ADR 0035). The implementation stores the pending command for the UI.
     */
    fun requestWipeConfirmation(command: AgentCommand)
}

sealed class ExecutionResult {
    object Succeeded : ExecutionResult()
    data class Failed(val reason: String) : ExecutionResult()
}

enum class SyncOutcome { SYNCED, NOT_ENROLLED, REENROLL_REQUIRED, RETRY_LATER, PERMANENT_FAILURE }

data class SyncReport(
    val outcome: SyncOutcome,
    val heartbeat: Boolean = false,
    val claimed: Int = 0,
    val executed: Int = 0,
    val acked: Int = 0,
    val skipped: Int = 0,
    val pendingWipe: AgentCommand? = null,
    val detail: String? = null,
)

enum class EnrollOutcome { ENROLLED, NO_TOKEN, REFUSED, RETRY_LATER, PERMANENT_FAILURE }

data class EnrollReport(val outcome: EnrollOutcome, val detail: String? = null, val deviceId: String? = null)

/**
 * One heartbeat + claim + execute + ack pass (ADR 0034). Pure Kotlin: no Android, no HTTP
 * stack, no wall clock — everything is injected, so the loop's behaviour is asserted on the JVM.
 *
 * Guarantees:
 *  - Only an ENROLLED agent with a live credential touches the network; a rejected credential
 *    clears it and every later [sync] returns [SyncOutcome.REENROLL_REQUIRED] without a request.
 *  - A command id is executed and acked at most once per [AckLedger] memory; a command the
 *    server considers already acked (404) is remembered rather than retried forever.
 *  - `wipe` is never executed by the loop: it is remembered for the UI and acked `failed`.
 */
class SyncEngine(
    private val api: AgentApi,
    private val executor: CommandExecutor,
    private val ledger: AckLedger,
    private val session: AgentSession,
    private val retrier: Retrier = Retrier(),
    private val now: () -> Long = { System.currentTimeMillis() },
    private val commandLimit: Int = AgentWire.DEFAULT_COMMAND_LIMIT,
    private val retainPolicy: (PublishedAgentPolicy) -> Boolean = { false },
) {
    fun enroll(token: String?, facts: DeviceFacts): EnrollReport {
        if (token.isNullOrBlank()) return EnrollReport(EnrollOutcome.NO_TOKEN, "no enrollment token")
        return when (val result = retrier.run({ api.enroll(token, facts) }, ::isRetryable)) {
            is AgentResponse.Success -> {
                session.onEnrolled(result.value.credential)
                EnrollReport(EnrollOutcome.ENROLLED, deviceId = result.value.credential.deviceId)
            }
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("enrollment refused (HTTP " + result.status + ")")
                EnrollReport(EnrollOutcome.REFUSED, "enrollment refused (HTTP " + result.status + ")")
            }
            is AgentResponse.Retryable -> EnrollReport(EnrollOutcome.RETRY_LATER, result.reason)
            is AgentResponse.Rejected -> EnrollReport(EnrollOutcome.PERMANENT_FAILURE, result.reason)
        }
    }

    fun sync(facts: HeartbeatFacts): SyncReport {
        val state = session.state
        if (state.phase != AgentPhase.ENROLLED) {
            val outcome = if (state.phase == AgentPhase.REENROLL_REQUIRED) SyncOutcome.REENROLL_REQUIRED else SyncOutcome.NOT_ENROLLED
            return SyncReport(outcome, detail = state.lastError)
        }
        val credential = state.credential
            ?: return SyncReport(SyncOutcome.REENROLL_REQUIRED, detail = "credential missing")
        if (credential.isExpired(now())) {
            session.onExpired(now())
            return SyncReport(SyncOutcome.REENROLL_REQUIRED, detail = "credential expired")
        }

        // Fetch the latest published policy before the heartbeat. We persist the snapshot but
        // do not claim enforcement: this build reports policy_version_seen, not applied.
        var seenVersion = facts.policyVersionSeen
        when (val policy = retrier.run({ api.fetchPolicy(credential.secret) }, ::isRetryable)) {
            is AgentResponse.Success -> policy.value?.let { fetched ->
                if (retainPolicy(fetched)) {
                    seenVersion = fetched.version
                } else {
                    return SyncReport(SyncOutcome.RETRY_LATER, detail = "policy snapshot could not be retained")
                }
            }
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("policy fetch refused (HTTP " + policy.status + ")")
                return SyncReport(SyncOutcome.REENROLL_REQUIRED, detail = "credential rejected")
            }
            is AgentResponse.Retryable -> Unit // keep heartbeat/commands moving; retain last version
            is AgentResponse.Rejected -> Unit // future versions may add fields; rules are not enforced yet
        }
        val heartbeatFacts = facts.copy(policyVersionSeen = seenVersion)
        val heartbeat = retrier.run({ api.heartbeat(credential.secret, heartbeatFacts) }, ::isRetryable)
        when (heartbeat) {
            is AgentResponse.Success -> Unit
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("heartbeat refused (HTTP " + heartbeat.status + ")")
                return SyncReport(SyncOutcome.REENROLL_REQUIRED, detail = "credential rejected")
            }
            is AgentResponse.Retryable -> return SyncReport(SyncOutcome.RETRY_LATER, detail = heartbeat.reason)
            is AgentResponse.Rejected -> return SyncReport(SyncOutcome.PERMANENT_FAILURE, detail = heartbeat.reason)
        }

        val claim = retrier.run({ api.claimCommands(credential.secret, commandLimit) }, ::isRetryable)
        val commands = when (claim) {
            is AgentResponse.Success -> claim.value
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("command claim refused (HTTP " + claim.status + ")")
                return SyncReport(SyncOutcome.REENROLL_REQUIRED, heartbeat = true, detail = "credential rejected")
            }
            is AgentResponse.Retryable -> return SyncReport(SyncOutcome.RETRY_LATER, heartbeat = true, detail = claim.reason)
            is AgentResponse.Rejected -> return SyncReport(SyncOutcome.PERMANENT_FAILURE, heartbeat = true, detail = claim.reason)
        }

        var executed = 0
        var acked = 0
        var skipped = 0
        var pendingWipe: AgentCommand? = null
        var detail: String? = null
        val nowMs = now()

        for (command in commands) {
            if (ledger.contains(command.id)) {
                skipped++
                continue
            }
            val outcome = executeAndMap(command, nowMs) { pendingWipe = it }
            if (outcome == null) {
                // Executed nothing: the loop already accounted for it (expired command).
                skipped++
            } else {
                if (outcome.executedSomething) executed++
            }

            // A wipe is not acknowledged here. The server must keep it claimable until the
            // operator either confirms (ack succeeded/failed after wipeData) or declines
            // (dismissWipe acks failed). Acking failed on delivery would make that later
            // confirmation impossible because AcknowledgeCommand only accepts status='sent'.
            // null ack means "wait for the operator": keep the server command claimable.
            if (outcome != null && outcome.ack == null) continue
            val ackOutcome = outcome?.ack ?: AckOutcome.failed("command expired before execution")
            when (val ack = retrier.run({ api.ack(credential.secret, command.id, ackOutcome) }, ::isRetryable)) {
                is AgentResponse.Success -> {
                    ledger.record(command.id)
                    acked++
                }
                is AgentResponse.Unauthorized -> {
                    session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                    return SyncReport(
                        SyncOutcome.REENROLL_REQUIRED,
                        heartbeat = true, claimed = commands.size, executed = executed,
                        acked = acked, skipped = skipped, pendingWipe = pendingWipe,
                        detail = "credential rejected",
                    )
                }
                is AgentResponse.Retryable -> return SyncReport(
                    SyncOutcome.RETRY_LATER,
                    heartbeat = true, claimed = commands.size, executed = executed,
                    acked = acked, skipped = skipped, pendingWipe = pendingWipe,
                    detail = ack.reason,
                )
                is AgentResponse.Rejected -> {
                    // The body will never be accepted; remembering the id stops a hot loop.
                    ledger.record(command.id)
                    detail = "ack rejected: " + ack.reason
                }
            }
        }

        return SyncReport(
            SyncOutcome.SYNCED,
            heartbeat = true, claimed = commands.size, executed = executed,
            acked = acked, skipped = skipped, pendingWipe = pendingWipe, detail = detail,
        )
    }

    private class MappedOutcome(val ack: AckOutcome?, val executedSomething: Boolean)

    private fun executeAndMap(
        command: AgentCommand,
        nowMs: Long,
        onWipe: (AgentCommand) -> Unit,
    ): MappedOutcome? {
        val expiresAt = command.expiresAtEpochMs
        if (expiresAt != null && expiresAt <= nowMs) return null
        return when (val action = CommandMapping.actionFor(command)) {
            is CommandAction.Wipe -> {
                // Two things, one of them deliberately absent: the command is handed to the
                // UI layer for an explicit confirmation and reported to the caller; the loop
                // itself never calls wipeData.
                executor.requestWipeConfirmation(command)
                onWipe(command)
                MappedOutcome(null, executedSomething = false)
            }
            is CommandAction.Unsupported -> MappedOutcome(AckOutcome.failed(action.reason), executedSomething = false)
            is CommandAction.ShowMessage, is CommandAction.Lock, is CommandAction.Reboot -> {
                val ack = when (val result = executor.execute(action)) {
                    is ExecutionResult.Succeeded -> AckOutcome.Succeeded
                    is ExecutionResult.Failed -> AckOutcome.failed(result.reason)
                }
                MappedOutcome(ack, executedSomething = true)
            }
        }
    }

    private fun isRetryable(response: AgentResponse<*>): Boolean = response is AgentResponse.Retryable
}
