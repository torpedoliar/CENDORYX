package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * A process can die between a platform effect and the ledger write. Delivery is
 * at-least-once (the server redelivers a `sent` command after its lease), so the agent must
 * persist "started" before executing anything it must not run twice, and must never report
 * success for work whose outcome it cannot verify (agent-v1 §6 rule 1).
 */
class SyncEngineRecoveryTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.2.0")

    private fun engine(
        api: FakeAgentApi,
        executor: StubExecutor,
        ledger: AckLedger,
        onLedgerChanged: () -> Boolean = { true },
    ): SyncEngine = SyncEngine(
        api, executor, ledger,
        AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
        Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
        now = { 10_000L },
        onLedgerChanged = onLedgerChanged,
    )

    @Test fun startedIsPersistedBeforeThePlatformCallAndNeverAcked() {
        val api = FakeAgentApi()
        val cmd = AgentCommand("c-1", "clear_app_data", mapOf("package" to "com.example.app"), null)
        api.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        val executor = StubExecutor()
        val ledger = AckLedger()
        var startedAtExecute = false
        executor.beforeExecute = { startedAtExecute = ledger.isStartedUnresolved("c-1") }

        val report = engine(api, executor, ledger).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertTrue("the id must be marked started before the executor runs", startedAtExecute)
        // The wire ack is the final outcome, never the local marker.
        assertTrue(api.ackedOutcomes.all { it.result == AckOutcome.SUCCEEDED })
        assertEquals(AckOutcome.SUCCEEDED, ledger.ackOf("c-1")?.result)
    }

    @Test fun aFailedPersistSkipsTheExecutor() {
        val api = FakeAgentApi()
        val cmd = AgentCommand("c-2", "clear_app_data", mapOf("package" to "com.example.app"), null)
        api.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        val executor = StubExecutor()

        val report = engine(api, executor, AckLedger(), onLedgerChanged = { false }).sync(facts)

        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertTrue("no platform effect may happen when the marker was not persisted", executor.actions.isEmpty())
    }

    @Test fun unknownOutcomeAfterRestartIsReportedFailedNotSucceeded() {
        // A previous process died after executing; it left the local marker behind.
        val ledger = AckLedger(startedIds = setOf("c-3"))
        val api = FakeAgentApi()
        val cmd = AgentCommand("c-3", "clear_app_data", mapOf("package" to "com.example.app"), null)
        api.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        val executor = StubExecutor()

        engine(api, executor, ledger).sync(facts)

        assertTrue("an unknown outcome must not re-run the effect", executor.actions.isEmpty())
        val acked = api.ackedOutcomes.single()
        assertFalse("an unverified effect must not be reported as success", acked.result == AckOutcome.SUCCEEDED)
        assertEquals(AckOutcome.FAILED, acked.result)
    }
}

/** Records the acked outcome for each command; the rest defer to the package test fake. */
private class FakeAgentApi : AgentApi {
    val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
    val ackedOutcomes = mutableListOf<AckOutcome>()

    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> =
        AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts) =
        AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
        claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
        ackedOutcomes += ack
        return AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
    }
}

private class StubExecutor : CommandExecutor {
    val actions = mutableListOf<CommandAction>()
    var beforeExecute: () -> Unit = {}
    override fun execute(action: CommandAction): ExecutionResult {
        beforeExecute()
        actions += action
        return ExecutionResult.Succeeded
    }
    override fun wipeBlockedReason(): String? = null
}

/**
 * The marker must survive an ack that never reached the server. Regression guard for the
 * window where the outcome was computed (clearing the marker) before the server had it.
 */
class StartedMarkerSurvivesALostAckTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 50, storageFreeBytes = 1_000L, agentVersion = "0.2.0")

    @Test fun aLostAckKeepsTheMarkerSoNoSecondExecutionHappens() {
        val ledger = AckLedger(startedIds = setOf("c-9"))
        val api = LostAckApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-9", "clear_app_data", mapOf("package" to "com.example.app"), null))))
        val executor = StubExecutor()
        val engine = SyncEngine(
            api, executor, ledger,
            AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
        )

        engine.sync(facts) // the ack attempt fails at the transport
        assertTrue("nothing may run for an unknown outcome", executor.actions.isEmpty())
        assertTrue("the marker must still be unresolved after a lost ack", ledger.isStartedUnresolved("c-9"))

        api.failNext = false
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-9", "clear_app_data", mapOf("package" to "com.example.app"), null))))
        engine.sync(facts) // the ack lands now
        assertTrue("still nothing may run", executor.actions.isEmpty())
        assertTrue("the outcome is recorded once the server has it", ledger.ackOf("c-9") != null)
    }
}

/** Fails every ack while [failNext] is true. */
private class LostAckApi : AgentApi {
    val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
    var failNext = true
    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts) = AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int) = claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> =
        if (failNext) AgentResponse.Retryable(503, "transport") else AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
}
