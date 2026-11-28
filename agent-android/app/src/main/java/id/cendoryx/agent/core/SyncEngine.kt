package id.cendoryx.agent.core

/** The device-facing calls the sync loop needs. Implemented by [HttpAgentApi]; faked in tests. */
interface AgentApi {
    fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant>
    fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply>
    fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?>
    fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>>
    fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckDisposition>
}

/** Executes one mapped action. The Android implementation uses notifications and the DPM. */
interface CommandExecutor {
    fun execute(action: CommandAction): ExecutionResult

    /**
     * Why a remote wipe cannot run right now (not Device Owner, no policy service), or null
     * when it can. Asked BEFORE the ack: a wipe is acked first and executed second, because
     * the reset erases the agent before any later ack could leave the device (ADR 0053).
     */
    fun wipeBlockedReason(): String?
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
    val appliedPolicy: PolicyApplyResult? = null,
    val detail: String? = null,
)

enum class EnrollOutcome { ENROLLED, NO_TOKEN, REFUSED, RETRY_LATER, PERMANENT_FAILURE }

data class EnrollReport(
    val outcome: EnrollOutcome,
    val detail: String? = null,
    val deviceId: String? = null,
    val clientCertificate: String? = null,
    val certificateExpiresAtEpochMs: Long? = null,
)

/**
 * One heartbeat + claim + execute + ack pass (ADR 0034). Pure Kotlin: no Android, no HTTP
 * stack, no wall clock — everything is injected, so the loop's behaviour is asserted on the JVM.
 *
 * Guarantees:
 *  - Only an ENROLLED agent with a live credential touches the network; a rejected credential
 *    clears it and every later [sync] returns [SyncOutcome.REENROLL_REQUIRED] without a request.
 *  - A command id is executed at most once per [AckLedger] memory; a re-delivered command is
 *    re-acked with its recorded outcome instead of being run again, and a command the server
 *    considers already acked (404) is remembered rather than retried forever.
 *  - `wipe` is never executed by the loop: it is remembered for the UI and acked `failed`.
 *  - `reboot` records its id in the ledger before calling the platform, so a process death
 *    mid-reboot cannot turn redelivery into a reboot loop (agent-v1 §6).
 *  - Policy rules are applied per item (ADR 0041); `applied_policy_version` is reported only
 *    after every rule reached a terminal state and that report survived a synchronous commit.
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
    private val policyApplier: PolicyApplier? = null,
    private val persistApplyState: (PolicyApplyResult) -> Boolean = { true },
    private val onLedgerChanged: () -> Boolean = { true },
    // The heartbeat answer names the device's custody mode (ADR 0009); the caller persists
    // it so the operator screen can gate Check In on shared_login even before any shift.
    private val onHeartbeat: (AgentWire.HeartbeatReply) -> Unit = {},
    // Persist the wipe intent BEFORE the acceptance ack leaves. A false answer means the
    // store refused, so nothing is acknowledged and nothing is erased.
    private val onWipeAccepted: (String) -> Boolean = { true },
) {
    fun enroll(token: String?, facts: DeviceFacts): EnrollReport {
        if (token.isNullOrBlank()) return EnrollReport(EnrollOutcome.NO_TOKEN, "no enrollment token")
        return when (val result = retrier.run({ api.enroll(token, facts) }, ::isRetryable)) {
            is AgentResponse.Success -> {
                session.onEnrolled(result.value.credential)
                EnrollReport(
                    EnrollOutcome.ENROLLED,
                    deviceId = result.value.credential.deviceId,
                    clientCertificate = result.value.clientCertificate,
                    certificateExpiresAtEpochMs = result.value.certificateExpiresAtEpochMs,
                )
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

        // Fetch the latest published policy, retain it durably, then apply its rules one by
        // one (ADR 0041). The version is "seen" as soon as the snapshot is retained; it is
        // only "applied" after every rule outcome is terminal and that report survived a
        // synchronous commit.
        var seenVersion = facts.policyVersionSeen
        var applyResult: PolicyApplyResult? = null
        when (val policy = retrier.run({ api.fetchPolicy(credential.secret) }, ::isRetryable)) {
            is AgentResponse.Success -> policy.value?.let { fetched ->
                if (retainPolicy(fetched)) {
                    seenVersion = fetched.version
                    val applier = policyApplier
                    if (applier != null) {
                        val parsed = PolicyRules.parse(fetched.rules)
                        val result = PolicyApplyResult(fetched.version, applier.applyAll(parsed.rules) + unsupportedOutcomes(parsed))
                        // Persist before the heartbeat can claim anything: the server must
                        // only hear about a version after the local commit confirmed it.
                        if (!persistApplyState(result)) {
                            return SyncReport(SyncOutcome.RETRY_LATER, detail = "policy apply state could not be retained")
                        }
                        applyResult = result
                    }
                } else {
                    return SyncReport(SyncOutcome.RETRY_LATER, detail = "policy snapshot could not be retained")
                }
            }
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("policy fetch refused (HTTP " + policy.status + ")")
                return SyncReport(SyncOutcome.REENROLL_REQUIRED, detail = "credential rejected")
            }
            is AgentResponse.Retryable -> Unit // keep heartbeat/commands moving; retain last version
            is AgentResponse.Rejected -> Unit // future versions may add fields; last policy stays in force
        }
        val heartbeatFacts = facts.copy(
            policyVersionSeen = seenVersion,
            appliedPolicyVersion = applyResult?.takeIf { it.allTerminal }?.version,
            policyApplyState = applyResult?.level(),
            policyRuleStatus = applyResult?.toWire() ?: emptyList(),
        )
        val heartbeat = retrier.run({ api.heartbeat(credential.secret, heartbeatFacts) }, ::isRetryable)
        when (heartbeat) {
            is AgentResponse.Success -> onHeartbeat(heartbeat.value)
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
        var detail: String? = null
        val nowMs = now()

        for (command in commands) {
            if (ledger.contains(command.id)) {
                // Already executed in an earlier pass whose ack may not have landed (a
                // reboot, a crash). Re-ack with the recorded outcome; never execute again.
                // A started-without-outcome entry means the previous process began the
                // effect and died before it could record the result. Re-running it could
                // double an effect that is not safe to repeat, and reporting success would
                // assert a result that was never observed, so it becomes a visible failure.
                val unresolved = ledger.isStartedUnresolved(command.id)
                val prior = if (unresolved) {
                    AckOutcome.failed("outcome unknown after a restart; not repeated")
                } else {
                    requireNotNull(ledger.ackOf(command.id))
                }
                if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                when (val ack = retrier.run({ api.ack(credential.secret, command.id, prior) }, ::isRetryable)) {
                    is AgentResponse.Unauthorized -> {
                        session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                        return SyncReport(
                            SyncOutcome.REENROLL_REQUIRED,
                            heartbeat = true, claimed = commands.size, skipped = skipped + 1,
                            detail = "credential rejected",
                        )
                    }
                    is AgentResponse.Retryable -> return SyncReport(
                        SyncOutcome.RETRY_LATER,
                        heartbeat = true, claimed = commands.size, skipped = skipped,
                        detail = ack.reason,
                    )
                    else -> Unit // 200 (the earlier ack was lost) or 404 (already recorded): done either way
                }
                // Only NOW is the started marker resolved: the server holds a result. Clearing
                // it earlier (when the outcome was merely computed) would let a lost acks'
                // next pass find neither a marker nor an outcome and execute the effect again.
                if (unresolved) {
                    ledger.record(command.id, prior)
                    if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                }
                skipped++
                continue
            }
            val outcome = executeAndMap(command, nowMs)
            if (outcome?.storageFailed == true) {
                return ledgerWriteFailure(commands.size, executed, acked, skipped)
            }
            if (outcome == null) {
                // Executed nothing: the loop already accounted for it (expired command).
                skipped++
            } else {
                if (outcome.executedSomething) executed++
            }

            if (outcome != null && outcome.ack == null) continue
            val ackOutcome = outcome?.ack ?: AckOutcome.failed("command expired before execution")
            if (outcome?.wipeAfterAck != true) {
                ledger.record(command.id, ackOutcome)
                if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
            }
            when (val ack = retrier.run({ api.ack(credential.secret, command.id, ackOutcome) }, ::isRetryable)) {
                is AgentResponse.Success -> {
                    acked++
                    if (outcome?.wipeAfterAck == true) {
                        // The server now holds the result; erase the device. Nothing after
                        // this line is expected to run when the platform accepts the wipe.
                        val result = safeExecute(CommandAction.Wipe)
                        executed++
                        return SyncReport(
                            SyncOutcome.SYNCED,
                            heartbeat = true, claimed = commands.size, executed = executed,
                            acked = acked, skipped = skipped, appliedPolicy = applyResult,
                            detail = (result as? ExecutionResult.Failed)?.let { "wipe failed after ack: " + it.reason } ?: "wipe started",
                        )
                    }
                }
                is AgentResponse.Unauthorized -> {
                    session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                    return SyncReport(
                        SyncOutcome.REENROLL_REQUIRED,
                        heartbeat = true, claimed = commands.size, executed = executed,
                        acked = acked, skipped = skipped,
                        detail = "credential rejected",
                    )
                }
                is AgentResponse.Retryable -> return SyncReport(
                    SyncOutcome.RETRY_LATER,
                    heartbeat = true, claimed = commands.size, executed = executed,
                    acked = acked, skipped = skipped,
                    detail = ack.reason,
                )
                is AgentResponse.Rejected -> {
                    detail = "ack rejected: " + ack.reason
                }
            }
        }

        return SyncReport(
            SyncOutcome.SYNCED,
            heartbeat = true, claimed = commands.size, executed = executed,
            acked = acked, skipped = skipped, appliedPolicy = applyResult, detail = detail,
        )
    }

    /**
     * An executor that throws must not leave the command un-acked (it would be redelivered
     * and fail again every pass until it expires): any runtime failure becomes a failed ack
     * naming the exception class, never its message.
     */
    private fun safeExecute(action: CommandAction): ExecutionResult = try {
        executor.execute(action)
    } catch (e: RuntimeException) {
        ExecutionResult.Failed("execution failed: " + e.javaClass.simpleName)
    }

    private fun ledgerWriteFailure(claimed: Int, executed: Int, acked: Int, skipped: Int) = SyncReport(
        SyncOutcome.RETRY_LATER, heartbeat = true, claimed = claimed, executed = executed,
        acked = acked, skipped = skipped, detail = "could not persist command result",
    )

    private class MappedOutcome(
        val ack: AckOutcome?,
        val executedSomething: Boolean,
        val wipeAfterAck: Boolean = false,
        // The local marker could not be persisted, so nothing ran and nothing may be
        // recorded: the pass ends as a storage failure and the command is retried later.
        val storageFailed: Boolean = false,
    )

    private fun executeAndMap(
        command: AgentCommand,
        nowMs: Long,
    ): MappedOutcome? {
        val expiresAt = command.expiresAtEpochMs
        if (expiresAt != null && expiresAt <= nowMs) return null
        return when (val action = CommandMapping.actionFor(command)) {
            is CommandAction.Wipe -> {
                // Remote wipe (ADR 0053): the admin's typed confirmation and 5-second undo on
                // the dashboard are the decision; no operator tap is needed. The ack goes out
                // first (the reset erases the agent), and the loop wipes only once it landed.
                val blocked = executor.wipeBlockedReason()
                when {
                    blocked != null -> MappedOutcome(AckOutcome.failed(blocked), executedSomething = false)
                    // Durable intent first: a crash between the ack and the reset must leave a
                    // marker that a later pass can resume, or the server believes a device
                    // was wiped while it is still holding its data.
                    !onWipeAccepted(command.id) -> MappedOutcome(null, executedSomething = false, storageFailed = true)
                    else -> MappedOutcome(AckOutcome.Succeeded, executedSomething = false, wipeAfterAck = true)
                }
            }
            is CommandAction.Reboot -> {
                // agent-v1 §6: record the id as executed BEFORE the platform call. If the
                // process dies mid-reboot, redelivery re-acks instead of rebooting again;
                // if reboot() throws, the recorded outcome is corrected to failed.
                ledger.record(command.id, AckOutcome.SUCCEEDED)
                if (!onLedgerChanged()) {
                    return MappedOutcome(AckOutcome.failed("reboot not attempted: could not persist command result"), executedSomething = false)
                }
                val result = safeExecute(action)
                val ack = if (result is ExecutionResult.Failed) {
                    ledger.record(command.id, AckOutcome.FAILED)
                    onLedgerChanged()
                    AckOutcome.failed(result.reason)
                } else {
                    AckOutcome.Succeeded
                }
                MappedOutcome(ack, executedSomething = true)
            }
            is CommandAction.Unsupported -> MappedOutcome(AckOutcome.failed(action.reason), executedSomething = false)
            is CommandAction.ShowMessage, is CommandAction.Lock, is CommandAction.Ring, is CommandAction.ResetPassword,
            is CommandAction.InstallApp, is CommandAction.UninstallApp, is CommandAction.ClearAppData, is CommandAction.PushFile,
            is CommandAction.RemoteSession -> {
                // Write the local marker before the platform call: if the process dies
                // between the effect and the final record, redelivery must not repeat it
                // (agent-v1 §6 rule 1). The marker is never sent as an ack.
                ledger.markStarted(command.id)
                if (!onLedgerChanged()) {
                    // The marker must be durable before the effect; the store refused it,
                    // so the effect does not run and the next pass starts over. Nothing is
                    // recorded, or the retry would re-ack instead of executing.
                    ledger.clearStarted(command.id)
                    return MappedOutcome(null, executedSomething = false, storageFailed = true)
                }
                val ack = when (val result = safeExecute(action)) {
                    is ExecutionResult.Succeeded -> AckOutcome.Succeeded
                    is ExecutionResult.Failed -> AckOutcome.failed(result.reason)
                }
                MappedOutcome(ack, executedSomething = true)
            }
        }
    }

    /** Rules the schema knows but this agent cannot parse into a plan are reported too. */
    private fun unsupportedOutcomes(parsed: ParsedRules): List<RuleOutcome> =
        parsed.unsupported.map { RuleOutcome(it.rule, RuleApplyState.UNSUPPORTED, it.reason) }

    private fun isRetryable(response: AgentResponse<*>): Boolean = response is AgentResponse.Retryable
}
