package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * A wipe is accepted before it runs (ADR 0053: the reset erases the agent, so the ack must
 * leave first). The intent therefore has to be durable BEFORE the ack: otherwise a crash
 * between the ack and the reset leaves a device the server believes was wiped, with no
 * marker anywhere to try again.
 */
class SyncEngineWipeIntentTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.2.0")

    @Test fun wipeIntentIsPersistedBeforeTheAcceptanceAck() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-1", "wipe", emptyMap(), null))))
        val executor = WipeExecutor()
        var intentBeforeAck: String? = null
        api.beforeAck = { intentBeforeAck = pending }

        SyncEngine(
            api, executor, AckLedger(),
            AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            onWipeAccepted = { id -> pending = id; true },
        ).sync(facts)

        assertEquals("the intent must be durable before the ack leaves", "w-1", intentBeforeAck)
        assertEquals(1, executor.actions.size)
    }

    @Test fun aRefusedIntentMeansNoAckAndNoWipe() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-2", "wipe", emptyMap(), null))))
        val executor = WipeExecutor()

        val report = SyncEngine(
            api, executor, AckLedger(),
            AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            onWipeAccepted = { false },
        ).sync(facts)

        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertTrue("no acceptance may be claimed without a durable intent", api.acked.isEmpty())
        assertTrue("nothing may be erased", executor.actions.isEmpty())
    }

    private var pending: String? = null
}

private class WipeApi : AgentApi {
    val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
    val acked = mutableListOf<AckOutcome>()
    var beforeAck: () -> Unit = {}
    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts) = AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int) = claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckDisposition> {
        beforeAck()
        acked += ack
        return AgentResponse.Success(AckDisposition.RECORDED)
    }
}

private class WipeExecutor : CommandExecutor {
    val actions = mutableListOf<CommandAction>()
    override fun execute(action: CommandAction): ExecutionResult {
        actions += action
        return ExecutionResult.Succeeded
    }
    override fun wipeBlockedReason(): String? = null
}
