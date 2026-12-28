package id.cendoryx.agent.core

/** The device-facing calls the sync loop needs. Implemented by [HttpAgentApi]; faked in tests. */
interface AgentApi {
    fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant>
    fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply>
    fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?>
    fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>>
    fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt>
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
    val policyFetchFailed: Boolean = false,
    val wipeRejectedAfterAck: Boolean = false,
)

/**
 * Single-threaded background lane for slow download commands (and any normal commands
 * queued behind an active download) so urgent commands (lock, wipe, reset_password)
 * never wait behind a network transfer.
 */
interface CommandLane {
    fun drainCompleted(): List<Pair<String, AckOutcome>>
    fun acknowledgeDrained(commandIds: Collection<String>)
    fun contains(commandId: String): Boolean
    fun isBusy(): Boolean
    fun enqueue(commandId: String, run: () -> AckOutcome): Boolean
}

class BackgroundCommandLane(
    private val executor: java.util.concurrent.ExecutorService = java.util.concurrent.Executors.newSingleThreadExecutor { r ->
        Thread(r, "cendoryx-download").apply { isDaemon = true }
    },
    private val onCompleted: () -> Unit = {},
) : CommandLane {
    private val lock = Any()
    private val inFlightIds = LinkedHashSet<String>()
    private val completed = ArrayList<Pair<String, AckOutcome>>()
    private var activeOrQueuedCount = 0

    override fun drainCompleted(): List<Pair<String, AckOutcome>> = synchronized(lock) {
        completed.toList()
    }

    override fun acknowledgeDrained(commandIds: Collection<String>) {
        if (commandIds.isEmpty()) return
        val idSet = commandIds.toSet()
        synchronized(lock) {
            completed.removeAll { it.first in idSet }
            inFlightIds.removeAll(idSet)
        }
    }

    override fun contains(commandId: String): Boolean = synchronized(lock) {
        inFlightIds.contains(commandId)
    }

    override fun isBusy(): Boolean = synchronized(lock) {
        activeOrQueuedCount > 0
    }

    fun pendingCompletedCount(): Int = synchronized(lock) {
        completed.size
    }

    override fun enqueue(commandId: String, run: () -> AckOutcome): Boolean {
        synchronized(lock) {
            if (inFlightIds.contains(commandId)) return false
            inFlightIds += commandId
            activeOrQueuedCount++
        }
        return try {
            executor.execute {
                val outcome = try {
                    run()
                } catch (e: RuntimeException) {
                    AckOutcome.failed("execution failed: " + e.javaClass.simpleName)
                }
                synchronized(lock) {
                    completed.removeAll { it.first == commandId }
                    completed += commandId to outcome
                    activeOrQueuedCount--
                }
                onCompleted()
            }
            true
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            synchronized(lock) {
                inFlightIds.remove(commandId)
                activeOrQueuedCount--
            }
            false
        }
    }

    fun submitMaintenance(task: () -> Unit): Boolean = try {
        executor.execute(task)
        true
    } catch (_: java.util.concurrent.RejectedExecutionException) {
        false
    }
}

enum class EnrollOutcome { ENROLLED, NO_TOKEN, REFUSED, RETRY_LATER, PERMANENT_FAILURE }

data class EnrollReport(
    val outcome: EnrollOutcome,
    val detail: String? = null,
    val deviceId: String? = null,
    val clientCertificate: String? = null,
    val certificateExpiresAtEpochMs: Long? = null,
)

/**
 * Durable phase of a remote wipe intent (ADR 0053). Only [ACK_CONFIRMED] may trigger
 * [CommandAction.Wipe] without first confirming acceptance with the server.
 */
enum class WipeIntentState {
    PENDING_ACK,
    ACK_ATTEMPTED,
    ACK_CONFIRMED,
    REPORT_FAILED;

    companion object {
        fun fromStored(raw: String?): WipeIntentState = when (raw) {
            REPORT_FAILED.name -> REPORT_FAILED
            ACK_CONFIRMED.name -> ACK_CONFIRMED
            ACK_ATTEMPTED.name -> ACK_ATTEMPTED
            // Legacy records without a persisted state default conservatively to PENDING_ACK.
            else -> PENDING_ACK
        }
    }
}

data class WipeIntent(
    val commandId: String,
    val deviceId: String,
    val acceptedAt: Long,
    val expiresAt: Long,
    val state: WipeIntentState = WipeIntentState.PENDING_ACK,
    val failureReason: String? = null,
)

/** Synchronous persistence seam for [WipeIntent] so recovery stays JVM-testable. */
interface WipeIntentStore {
    fun load(): WipeIntent?
    fun save(intent: WipeIntent): Boolean
    fun clear(): Boolean
}

class InMemoryWipeIntentStore : WipeIntentStore {
    private var current: WipeIntent? = null
    override fun load(): WipeIntent? = current
    override fun save(intent: WipeIntent): Boolean {
        current = intent
        return true
    }
    override fun clear(): Boolean {
        current = null
        return true
    }
}

/**
 * One heartbeat + claim + execute + ack pass (ADR 0034). Pure Kotlin: no Android, no HTTP
 * stack, no wall clock — everything is injected, so the loop's behaviour is asserted on the JVM.
 *
 * Guarantees:
 *  - Only an ENROLLED agent with a live credential touches the network; a rejected credential
 *    clears it and every later [sync] returns [SyncOutcome.REENROLL_REQUIRED] without a request.
 *  - A command id is executed at most once per [AckLedger] memory; a re-delivered command is
 *    re-acked with its recorded outcome instead of being run again, and a command the server
 *    rejects as gone/conflicting (404/409) is remembered rather than retried forever.
 *  - `wipe` persists `PENDING_ACK`, transitions to `ACK_ATTEMPTED` before sending the ack, and
 *    only records `ACK_CONFIRMED` (and runs `CommandAction.Wipe`) once the server confirms it.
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
    // Durable wipe intent store (PENDING_ACK -> ACK_ATTEMPTED -> ACK_CONFIRMED).
    private val wipeIntentStore: WipeIntentStore = InMemoryWipeIntentStore(),
    private val wipeIntentTtlMs: Long = WIPE_INTENT_TTL_MS,
    private val wipeIntentMaxDelayMs: Long = WIPE_INTENT_MAX_DELAY_MS,
    // Package name and running versionCode used to confirm self-update install_app after restart (ADR 0015).
    private val selfPackageName: String? = null,
    private val installedVersionCode: () -> Long? = { null },
    // Optional background lane keeping slow downloads off the urgent-command path.
    private val commandLane: CommandLane? = null,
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

        recoverPendingWipe(credential, facts)?.let { return it }

        // Fetch the latest published policy, retain it durably, then apply its rules one by
        // one (ADR 0041). The version is "seen" as soon as the snapshot is retained; it is
        // only "applied" after every rule outcome is terminal and that report survived a
        // synchronous commit.
        var seenVersion = facts.policyVersionSeen
        var applyResult: PolicyApplyResult? = null
        var policyFetchFailed = false
        var policyFetchDetail: String? = null
        when (val policy = retrier.run({ api.fetchPolicy(credential.secret) }, ::isRetryable)) {
            is AgentResponse.Success -> policy.value?.let { fetched ->
                if (retainPolicy(fetched)) {
                    seenVersion = fetched.version
                    val applier = policyApplier
                    if (applier != null) {
                        val parsed = PolicyRules.parse(fetched.rules)
                        val result = PolicyApplyResult(fetched.version, applier.applyAll(fetched, parsed) + unsupportedOutcomes(parsed))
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
            is AgentResponse.Retryable -> {
                policyFetchFailed = true
                policyFetchDetail = policy.reason
            }
            is AgentResponse.Rejected -> {
                policyFetchFailed = true
                policyFetchDetail = policy.reason
            }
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

        val drained = commandLane?.drainCompleted().orEmpty()
        if (drained.isNotEmpty()) {
            for ((cmdId, outcome) in drained) {
                ledger.record(cmdId, outcome)
                ledger.markAckPending(cmdId)
            }
            if (!onLedgerChanged()) return ledgerWriteFailure(0, 0, 0, 0)
            commandLane?.acknowledgeDrained(drained.map { it.first })
        }

        val (flushedAcked, flushFailure) = flushPendingAcks(credential, applyResult)
        if (flushFailure != null) return flushFailure

        val claim = retrier.run({ api.claimCommands(credential.secret, commandLimit) }, ::isRetryable)
        val commands = when (claim) {
            is AgentResponse.Success -> claim.value
            is AgentResponse.Unauthorized -> {
                session.onUnauthorized("command claim refused (HTTP " + claim.status + ")")
                return SyncReport(SyncOutcome.REENROLL_REQUIRED, heartbeat = true, acked = flushedAcked, detail = "credential rejected")
            }
            is AgentResponse.Retryable -> return SyncReport(SyncOutcome.RETRY_LATER, heartbeat = true, acked = flushedAcked, detail = claim.reason)
            is AgentResponse.Rejected -> return SyncReport(SyncOutcome.PERMANENT_FAILURE, heartbeat = true, acked = flushedAcked, detail = claim.reason)
        }

        var executed = 0
        var acked = flushedAcked
        var skipped = 0
        var detail: String? = null

        val lane = commandLane
        val mappedActions = commands.map { it to CommandMapping.actionFor(it) }
        val ordered = mappedActions.filter { isUrgentCommand(it.second) } + mappedActions.filterNot { isUrgentCommand(it.second) }
        var enqueueRemainingNormal = lane?.isBusy() == true

        for ((command, action) in ordered) {
            if (lane != null && lane.contains(command.id)) {
                // Already running, queued, or awaiting drain on the background lane.
                // Never execute a second time or report a fake failure on redelivery.
                skipped++
                continue
            }
            if (ledger.contains(command.id)) {
                // Already executed in an earlier pass whose ack may not have landed (a
                // reboot, a crash). Re-ack with the recorded outcome; never execute again.
                // A started-without-outcome entry means the previous process began the
                // effect and died before it could record the result. Self-updates verify
                // the running versionCode; other effects become a visible failure.
                val unresolved = ledger.isStartedUnresolved(command.id)
                val prior = if (unresolved) {
                    resolveUnresolvedOutcome(command.id, command)
                } else {
                    requireNotNull(ledger.ackOf(command.id))
                }
                if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                when (val ack = retrier.run({ api.ack(credential.secret, command.id, prior) }, ::isRetryable)) {
                    is AgentResponse.Unauthorized -> {
                        session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                        return SyncReport(
                            SyncOutcome.REENROLL_REQUIRED,
                            heartbeat = true, claimed = commands.size, acked = acked, skipped = skipped + 1,
                            detail = "credential rejected",
                        )
                    }
                    is AgentResponse.Retryable -> return SyncReport(
                        SyncOutcome.RETRY_LATER,
                        heartbeat = true, claimed = commands.size, acked = acked, skipped = skipped,
                        detail = ack.reason,
                    )
                    else -> Unit // 200 (recorded/idempotent) or 404/409 (gone/conflict): done either way
                }
                // Only NOW is the started marker resolved: the server holds a result. Clearing
                // it earlier (when the outcome was merely computed) would let a lost acks'
                // next pass find neither a marker nor an outcome and execute the effect again.
                if (unresolved) {
                    ledger.record(command.id, prior)
                }
                ledger.clearAckPending(command.id)
                if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                skipped++
                continue
            }
            if (lane != null && !isUrgentCommand(action)) {
                if (isDownloadCommand(action)) enqueueRemainingNormal = true
                if (enqueueRemainingNormal) {
                    val expiresAt = command.expiresAtEpochMs
                    if (expiresAt != null && expiresAt <= now()) {
                        skipped++
                        continue
                    }
                    if (action is CommandAction.Unsupported) {
                        val ackOutcome = AckOutcome.failed(action.reason)
                        ledger.record(command.id, ackOutcome)
                        if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                        when (val ack = retrier.run({ api.ack(credential.secret, command.id, ackOutcome) }, ::isRetryable)) {
                            is AgentResponse.Success -> acked++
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
                            is AgentResponse.Rejected -> detail = "ack rejected: " + ack.reason
                        }
                        continue
                    }
                    val currentVersion = if (isSelfUpdate(action)) installedVersionCode() else null
                    val trackSelfUpdate = action is CommandAction.InstallApp &&
                        isSelfUpdate(action) &&
                        currentVersion != null &&
                        action.versionCode > currentVersion
                    if (action is CommandAction.InstallApp && trackSelfUpdate) {
                        ledger.markSelfUpdateStarted(command.id, action.versionCode)
                        if (!onLedgerChanged()) {
                            ledger.clearStarted(command.id)
                            return ledgerWriteFailure(commands.size, executed, acked, skipped)
                        }
                    }
                    lane.enqueue(command.id) {
                        when (val result = safeExecute(action)) {
                            is ExecutionResult.Succeeded -> AckOutcome.Succeeded
                            is ExecutionResult.Failed -> AckOutcome.failed(result.reason)
                        }
                    }
                    continue
                }
            }
            val outcome = executeAndMap(command, credential.deviceId, now())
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
            val wipeIntent = outcome?.wipeIntent
            if (wipeIntent != null) {
                confirmAndExecuteWipe(
                    intent = wipeIntent,
                    credential = credential,
                    heartbeat = true,
                    claimed = commands.size,
                    executed = executed,
                    acked = acked,
                    skipped = skipped,
                    appliedPolicy = applyResult,
                    heartbeatFacts = heartbeatFacts,
                    onRejected = { reason -> detail = "ack rejected: " + reason },
                )?.let { return it }
                continue
            }
            val ackOutcome = outcome?.ack ?: AckOutcome.failed("command expired before execution")
            ledger.record(command.id, ackOutcome)
            if (outcome?.trackPendingAck == true) ledger.markAckPending(command.id)
            if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
            when (val ack = retrier.run({ api.ack(credential.secret, command.id, ackOutcome) }, ::isRetryable)) {
                is AgentResponse.Success -> {
                    if (outcome?.trackPendingAck == true) {
                        ledger.clearAckPending(command.id)
                        if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                    }
                    acked++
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
                    if (outcome?.trackPendingAck == true) {
                        ledger.clearAckPending(command.id)
                        if (!onLedgerChanged()) return ledgerWriteFailure(commands.size, executed, acked, skipped)
                    }
                    detail = "ack rejected: " + ack.reason
                }
            }
        }

        return SyncReport(
            SyncOutcome.SYNCED,
            heartbeat = true, claimed = commands.size, executed = executed,
            acked = acked, skipped = skipped, appliedPolicy = applyResult,
            detail = policyFetchDetail ?: detail,
            policyFetchFailed = policyFetchFailed,
        )
    }

    private fun recoverPendingWipe(credential: AgentCredential, facts: HeartbeatFacts? = null): SyncReport? {
        val intent = wipeIntentStore.load() ?: return null
        if (intent.deviceId != credential.deviceId || isWipeIntentExpired(intent, now())) {
            wipeIntentStore.clear()
            return null
        }
        if (intent.state == WipeIntentState.REPORT_FAILED) {
            return reportFailedWipe(
                intent = intent,
                credential = credential,
                heartbeat = false,
                claimed = 0,
                executed = 0,
                acked = 0,
                skipped = 0,
                appliedPolicy = null,
                heartbeatFacts = facts,
            )
        }
        if (intent.state == WipeIntentState.ACK_CONFIRMED) {
            if (executor.wipeBlockedReason() != null) return null
            return executeConfirmedWipe(
                intent = intent,
                credential = credential,
                heartbeat = false,
                claimed = 0,
                executed = 0,
                acked = 0,
                skipped = 0,
                appliedPolicy = null,
                heartbeatFacts = facts,
                continueWhenExpired = true,
            )
        }
        return confirmAndExecuteWipe(
            intent = intent,
            credential = credential,
            heartbeat = false,
            claimed = 0,
            executed = 0,
            acked = 0,
            skipped = 0,
            appliedPolicy = null,
            heartbeatFacts = facts,
            continueWhenBlockedAfterAck = true,
            onRejected = {},
        )
    }

    private fun confirmAndExecuteWipe(
        intent: WipeIntent,
        credential: AgentCredential,
        heartbeat: Boolean,
        claimed: Int,
        executed: Int,
        acked: Int,
        skipped: Int,
        appliedPolicy: PolicyApplyResult?,
        heartbeatFacts: HeartbeatFacts? = null,
        continueWhenBlockedAfterAck: Boolean = false,
        onRejected: (String) -> Unit,
    ): SyncReport? {
        if (isWipeIntentExpired(intent, now())) {
            wipeIntentStore.clear()
            return expiredWipeReport(
                continueWhenExpired = continueWhenBlockedAfterAck,
                heartbeat = heartbeat, claimed = claimed, executed = executed,
                acked = acked, skipped = skipped, appliedPolicy = appliedPolicy,
            )
        }
        val attemptedIntent = if (intent.state == WipeIntentState.PENDING_ACK) {
            val next = intent.copy(state = WipeIntentState.ACK_ATTEMPTED)
            if (!wipeIntentStore.save(next)) {
                return ledgerWriteFailure(claimed, executed, acked, skipped, heartbeat)
            }
            next
        } else {
            intent
        }

        val ack = retrier.run(
            { api.ack(credential.secret, attemptedIntent.commandId, AckOutcome.Succeeded) },
            ::isRetryable,
        )

        return when (ack) {
            is AgentResponse.Success -> {
                if (!ack.value.confirmsSucceeded(attemptedIntent.commandId, credential.deviceId)) {
                    wipeIntentStore.clear()
                    onRejected("ack response did not confirm succeeded for this command and device")
                    return null
                }
                val newAcked = acked + 1
                if (isWipeIntentExpired(attemptedIntent, now())) {
                    wipeIntentStore.clear()
                    return expiredWipeReport(
                        continueWhenExpired = continueWhenBlockedAfterAck,
                        heartbeat = heartbeat, claimed = claimed, executed = executed,
                        acked = newAcked, skipped = skipped, appliedPolicy = appliedPolicy,
                    )
                }
                if (!wipeIntentStore.save(attemptedIntent.copy(state = WipeIntentState.ACK_CONFIRMED))) {
                    return ledgerWriteFailure(claimed, executed, acked, skipped, heartbeat)
                }
                val blocked = executor.wipeBlockedReason()
                if (blocked != null) {
                    if (continueWhenBlockedAfterAck) null
                    else SyncReport(
                        SyncOutcome.SYNCED,
                        heartbeat = heartbeat, claimed = claimed, executed = executed,
                        acked = newAcked, skipped = skipped, appliedPolicy = appliedPolicy,
                        detail = "wipe blocked after ack: " + blocked,
                    )
                } else {
                    executeConfirmedWipe(
                        intent = attemptedIntent,
                        credential = credential,
                        heartbeat = heartbeat,
                        claimed = claimed,
                        executed = executed,
                        acked = newAcked,
                        skipped = skipped,
                        appliedPolicy = appliedPolicy,
                        heartbeatFacts = heartbeatFacts,
                        continueWhenExpired = continueWhenBlockedAfterAck,
                    )
                }
            }
            is AgentResponse.Unauthorized -> {
                wipeIntentStore.clear()
                session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                SyncReport(
                    SyncOutcome.REENROLL_REQUIRED,
                    heartbeat = heartbeat, claimed = claimed, executed = executed,
                    acked = acked, skipped = skipped,
                    detail = "credential rejected",
                )
            }
            is AgentResponse.Retryable -> SyncReport(
                SyncOutcome.RETRY_LATER,
                heartbeat = heartbeat, claimed = claimed, executed = executed,
                acked = acked, skipped = skipped,
                detail = ack.reason,
            )
            is AgentResponse.Rejected -> {
                wipeIntentStore.clear()
                onRejected(ack.reason)
                null
            }
        }
    }

    private fun executeConfirmedWipe(
        intent: WipeIntent,
        credential: AgentCredential,
        heartbeat: Boolean,
        claimed: Int,
        executed: Int,
        acked: Int,
        skipped: Int,
        appliedPolicy: PolicyApplyResult?,
        heartbeatFacts: HeartbeatFacts? = null,
        continueWhenExpired: Boolean = false,
    ): SyncReport? {
        if (isWipeIntentExpired(intent, now())) {
            wipeIntentStore.clear()
            return expiredWipeReport(
                continueWhenExpired = continueWhenExpired,
                heartbeat = heartbeat, claimed = claimed, executed = executed,
                acked = acked, skipped = skipped, appliedPolicy = appliedPolicy,
            )
        }
        // The server now holds the result; erase the device. Nothing after
        // this line is expected to run when the platform accepts the wipe.
        val result = safeExecute(CommandAction.Wipe)
        if (result is ExecutionResult.Succeeded) {
            wipeIntentStore.clear()
            return SyncReport(
                SyncOutcome.SYNCED,
                heartbeat = heartbeat, claimed = claimed, executed = executed + 1,
                acked = acked, skipped = skipped, appliedPolicy = appliedPolicy,
                detail = "wipe started",
            )
        }
        val failed = result as ExecutionResult.Failed
        val failedIntent = intent.copy(state = WipeIntentState.REPORT_FAILED, failureReason = failed.reason)
        wipeIntentStore.save(failedIntent)
        return reportFailedWipe(
            intent = failedIntent,
            credential = credential,
            heartbeat = heartbeat,
            claimed = claimed,
            executed = executed + 1,
            acked = acked,
            skipped = skipped,
            appliedPolicy = appliedPolicy,
            heartbeatFacts = heartbeatFacts,
        )
    }

    private fun reportFailedWipe(
        intent: WipeIntent,
        credential: AgentCredential,
        heartbeat: Boolean,
        claimed: Int,
        executed: Int,
        acked: Int,
        skipped: Int,
        appliedPolicy: PolicyApplyResult?,
        heartbeatFacts: HeartbeatFacts? = null,
    ): SyncReport {
        val reason = intent.failureReason?.takeIf { it.isNotBlank() } ?: "wipe failed"
        val ack = retrier.run(
            { api.ack(credential.secret, intent.commandId, AckOutcome.failed(reason)) },
            ::isRetryable,
        )
        if (ack !is AgentResponse.Unauthorized && heartbeatFacts != null) {
            // Ping server right away so last_seen_at advances; the caller also schedules one
            // follow-up past the server's 1-minute wipeContactMargin (7-40).
            runCatching { api.heartbeat(credential.secret, heartbeatFacts) }
        }
        return when (ack) {
            is AgentResponse.Success -> {
                wipeIntentStore.clear()
                SyncReport(
                    SyncOutcome.SYNCED,
                    heartbeat = heartbeat, claimed = claimed, executed = executed,
                    acked = acked + 1, skipped = skipped, appliedPolicy = appliedPolicy,
                    detail = "wipe failed after ack: $reason",
                    wipeRejectedAfterAck = true,
                )
            }
            is AgentResponse.Rejected -> {
                // Servers that lock succeeded wipe commands answer 409; clear the local intent
                // anyway so the device neither loops wipeData nor blocks a later re-request.
                wipeIntentStore.clear()
                SyncReport(
                    SyncOutcome.SYNCED,
                    heartbeat = heartbeat, claimed = claimed, executed = executed,
                    acked = acked, skipped = skipped, appliedPolicy = appliedPolicy,
                    detail = "wipe failed after ack: $reason",
                    wipeRejectedAfterAck = true,
                )
            }
            is AgentResponse.Unauthorized -> {
                wipeIntentStore.clear()
                session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                SyncReport(
                    SyncOutcome.REENROLL_REQUIRED,
                    heartbeat = heartbeat, claimed = claimed, executed = executed,
                    acked = acked, skipped = skipped,
                    detail = "credential rejected",
                )
            }
            is AgentResponse.Retryable -> SyncReport(
                SyncOutcome.RETRY_LATER,
                heartbeat = heartbeat, claimed = claimed, executed = executed,
                acked = acked, skipped = skipped,
                detail = ack.reason,
                wipeRejectedAfterAck = true,
            )
        }
    }

    private fun expiredWipeReport(
        continueWhenExpired: Boolean,
        heartbeat: Boolean,
        claimed: Int,
        executed: Int,
        acked: Int,
        skipped: Int,
        appliedPolicy: PolicyApplyResult?,
    ): SyncReport? = if (continueWhenExpired) {
        null
    } else {
        SyncReport(
            SyncOutcome.SYNCED,
            heartbeat = heartbeat, claimed = claimed, executed = executed,
            acked = acked, skipped = skipped, appliedPolicy = appliedPolicy,
            detail = "wipe expired before execution",
        )
    }

    private fun isWipeIntentExpired(intent: WipeIntent, nowMs: Long): Boolean =
        Companion.isWipeIntentExpired(intent, nowMs, wipeIntentTtlMs, wipeIntentMaxDelayMs)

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

    private fun ledgerWriteFailure(claimed: Int, executed: Int, acked: Int, skipped: Int, heartbeat: Boolean = true) = SyncReport(
        SyncOutcome.RETRY_LATER, heartbeat = heartbeat, claimed = claimed, executed = executed,
        acked = acked, skipped = skipped, detail = "could not persist command result",
    )

    private class MappedOutcome(
        val ack: AckOutcome?,
        val executedSomething: Boolean,
        val wipeIntent: WipeIntent? = null,
        // The local marker could not be persisted, so nothing ran and nothing may be
        // recorded: the pass ends as a storage failure and the command is retried later.
        val storageFailed: Boolean = false,
        // Retain the ack as pending until the server confirms it so reboot/self-update
        // outcomes flush on restart without waiting for ClaimLease redelivery.
        val trackPendingAck: Boolean = false,
    )

    private fun isSelfUpdate(action: CommandAction): Boolean =
        action is CommandAction.InstallApp && selfPackageName != null && action.packageName == selfPackageName

    private fun resolveUnresolvedOutcome(commandId: String, command: AgentCommand? = null): AckOutcome {
        val recordedTarget = ledger.pendingSelfUpdateVersionOf(commandId)
        val targetVersion = if (recordedTarget != null) {
            recordedTarget
        } else {
            val action = command?.let(CommandMapping::actionFor)
            if (action != null && isSelfUpdate(action)) {
                (action as CommandAction.InstallApp).versionCode
            } else {
                return AckOutcome.failed("outcome unknown after a restart; not repeated")
            }
        }
        val installed = installedVersionCode()
        val reached = if (recordedTarget != null) {
            installed != null && installed >= targetVersion
        } else {
            // Legacy started markers (0.3.0/0.4.0) have no recorded pre-install version:
            // require an exact match so a crashed downgrade is never reported succeeded.
            installed != null && installed == targetVersion
        }
        return if (reached) {
            AckOutcome.Succeeded
        } else {
            AckOutcome.failed(
                "self-update did not reach version $targetVersion (installed ${installed ?: "unknown"})",
            )
        }
    }

    private fun flushPendingAcks(credential: AgentCredential, applyResult: PolicyApplyResult?): Pair<Int, SyncReport?> {
        val pendingIds = (ledger.pendingAckIdsSnapshot() + ledger.pendingSelfUpdatesSnapshot().keys).toList()
        var acked = 0
        for (id in pendingIds) {
            val isUnresolvedSelfUpdate = ledger.pendingSelfUpdateVersionOf(id) != null
            val outcome = if (isUnresolvedSelfUpdate) {
                resolveUnresolvedOutcome(id)
            } else {
                ledger.ackOf(id) ?: continue
            }
            when (val ack = retrier.run({ api.ack(credential.secret, id, outcome) }, ::isRetryable)) {
                is AgentResponse.Unauthorized -> {
                    session.onUnauthorized("ack refused (HTTP " + ack.status + ")")
                    return acked to SyncReport(
                        SyncOutcome.REENROLL_REQUIRED,
                        heartbeat = true, acked = acked, appliedPolicy = applyResult,
                        detail = "credential rejected",
                    )
                }
                is AgentResponse.Retryable -> {
                    return acked to SyncReport(
                        SyncOutcome.RETRY_LATER,
                        heartbeat = true, acked = acked, appliedPolicy = applyResult,
                        detail = ack.reason,
                    )
                }
                is AgentResponse.Success -> {
                    if (isUnresolvedSelfUpdate) ledger.record(id, outcome)
                    ledger.clearAckPending(id)
                    if (!onLedgerChanged()) return acked to ledgerWriteFailure(0, 0, acked, 0)
                    acked++
                }
                is AgentResponse.Rejected -> {
                    if (isUnresolvedSelfUpdate) ledger.record(id, outcome)
                    ledger.clearAckPending(id)
                    if (!onLedgerChanged()) return acked to ledgerWriteFailure(0, 0, acked, 0)
                }
            }
        }
        return acked to null
    }

    private fun executeAndMap(
        command: AgentCommand,
        deviceId: String,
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
                    else -> {
                        val currentNowMs = now()
                        val localExpiresAt = currentNowMs + wipeIntentTtlMs
                        val boundedExpiresAt = if (expiresAt != null) minOf(localExpiresAt, expiresAt) else localExpiresAt
                        if (boundedExpiresAt <= currentNowMs) return null
                        val intent = WipeIntent(
                            commandId = command.id,
                            deviceId = deviceId,
                            acceptedAt = currentNowMs,
                            expiresAt = boundedExpiresAt,
                            state = WipeIntentState.PENDING_ACK,
                        )
                        // Durable intent first: persist PENDING_ACK before any ack attempt.
                        if (!wipeIntentStore.save(intent)) {
                            MappedOutcome(null, executedSomething = false, storageFailed = true)
                        } else {
                            MappedOutcome(AckOutcome.Succeeded, executedSomething = false, wipeIntent = intent)
                        }
                    }
                }
            }
            is CommandAction.Reboot -> {
                // agent-v1 §6: record the id as executed BEFORE the platform call. If the
                // process dies mid-reboot, post-boot sync flushes SUCCEEDED without waiting
                // for ClaimLease, and redelivery re-acks instead of rebooting again.
                ledger.record(command.id, AckOutcome.SUCCEEDED)
                ledger.markAckPending(command.id)
                if (!onLedgerChanged()) {
                    ledger.clearAckPending(command.id)
                    return MappedOutcome(AckOutcome.failed("reboot not attempted: could not persist command result"), executedSomething = false)
                }
                val result = safeExecute(action)
                val ack = if (result is ExecutionResult.Failed) {
                    val failed = AckOutcome.failed(result.reason)
                    ledger.record(command.id, failed)
                    onLedgerChanged()
                    failed
                } else {
                    AckOutcome.Succeeded
                }
                MappedOutcome(ack, executedSomething = true, trackPendingAck = true)
            }
            is CommandAction.Unsupported -> MappedOutcome(AckOutcome.failed(action.reason), executedSomething = false)
            is CommandAction.ShowMessage, is CommandAction.Lock, is CommandAction.Ring, is CommandAction.ResetPassword,
            is CommandAction.InstallApp, is CommandAction.UninstallApp, is CommandAction.ClearAppData, is CommandAction.PushFile,
            is CommandAction.RemoteSession, is CommandAction.ResumeKiosk -> {
                // Write the local marker before the platform call: if the process dies
                // between the effect and the final record, redelivery must not repeat it
                // (agent-v1 §6 rule 1). Self-update install_app records its target version
                // so the new process confirms succeeded/failed immediately (ADR 0015).
                val currentVersion = if (isSelfUpdate(action)) installedVersionCode() else null
                val trackSelfUpdate = action is CommandAction.InstallApp &&
                    isSelfUpdate(action) &&
                    currentVersion != null &&
                    action.versionCode > currentVersion
                if (action is CommandAction.InstallApp && trackSelfUpdate) {
                    ledger.markSelfUpdateStarted(command.id, action.versionCode)
                } else {
                    ledger.markStarted(command.id)
                }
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
                MappedOutcome(ack, executedSomething = true, trackPendingAck = trackSelfUpdate)
            }
        }
    }

    /** Rules the schema knows but this agent cannot parse into a plan are reported too. */
    private fun unsupportedOutcomes(parsed: ParsedRules): List<RuleOutcome> =
        parsed.unsupported.map { RuleOutcome(it.rule, RuleApplyState.UNSUPPORTED, it.reason) }

    private fun isRetryable(response: AgentResponse<*>): Boolean = response is AgentResponse.Retryable

    companion object {
        // An intent older than this is discarded outright (a new enrollment or a different day).
        const val WIPE_INTENT_TTL_MS = 24 * 60 * 60_000L
        // A reset the device could not run within this window is not attempted silently later.
        const val WIPE_INTENT_MAX_DELAY_MS = 30 * 60_000L

        fun isUrgentCommand(action: CommandAction): Boolean = when (action) {
            CommandAction.Lock, CommandAction.Wipe, is CommandAction.ResetPassword -> true
            else -> false
        }

        fun isDownloadCommand(action: CommandAction): Boolean = when (action) {
            is CommandAction.InstallApp, is CommandAction.PushFile -> true
            else -> false
        }

        /** agent-v1 §6: expired at or past deadline (`now >= expiresAt`), or past local recovery bounds. */
        fun isWipeIntentExpired(
            intent: WipeIntent,
            nowMs: Long,
            ttlMs: Long = WIPE_INTENT_TTL_MS,
            maxDelayMs: Long = WIPE_INTENT_MAX_DELAY_MS,
        ): Boolean {
            val age = nowMs - intent.acceptedAt
            return age > ttlMs || nowMs >= intent.expiresAt || age > maxDelayMs
        }
    }
}
