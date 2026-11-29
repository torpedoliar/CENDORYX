package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * A wipe is accepted before it runs (ADR 0053: the reset erases the agent, so the ack must
 * leave first). The intent transitions PENDING_ACK -> ACK_ATTEMPTED -> ACK_CONFIRMED so a
 * failed or interrupted ack never triggers an unconfirmed wipe on a later pass.
 */
class SyncEngineWipeIntentTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.2.0")

    private fun engine(
        api: WipeApi,
        executor: WipeExecutor,
        store: WipeIntentStore,
        session: AgentSession = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
        maxAttempts: Int = 1,
        nowMs: Long = 10_000L,
    ): SyncEngine = SyncEngine(
        api,
        executor,
        AckLedger(),
        session,
        Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = maxAttempts), random = { 1.0 }, sleep = {}),
        now = { nowMs },
        wipeIntentStore = store,
    )

    @Test fun wipeIntentTransitionsPendingToAttemptedBeforeAckAndConfirmedBeforeWipe() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-1", "wipe", emptyMap(), null))))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()
        var stateAtAck: WipeIntentState? = null
        var stateAtWipe: WipeIntentState? = null
        api.beforeAck = { stateAtAck = store.load()?.state }
        executor.beforeExecute = { stateAtWipe = store.load()?.state }

        val report = engine(api, executor, store).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(WipeIntentState.ACK_ATTEMPTED, stateAtAck)
        assertEquals(WipeIntentState.ACK_CONFIRMED, stateAtWipe)
        assertEquals(
            listOf(WipeIntentState.PENDING_ACK, WipeIntentState.ACK_ATTEMPTED, WipeIntentState.ACK_CONFIRMED),
            store.savedStates,
        )
        assertEquals(1, executor.actions.size)
        assertNull("confirmed wipe clears the intent after execution succeeds", store.load())
    }

    @Test fun aRefusedIntentMeansNoAckAndNoWipe() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-2", "wipe", emptyMap(), null))))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply { refuseSave = true }

        val report = engine(api, executor, store).sync(facts)

        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertTrue("no acceptance may be claimed without a durable intent", api.acked.isEmpty())
        assertTrue("nothing may be erased", executor.actions.isEmpty())
    }

    @Test fun refusedAckConfirmedWritePreventsImmediateWipe() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-2b", "wipe", emptyMap(), null))))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply { refuseState = WipeIntentState.ACK_CONFIRMED }

        val report = engine(api, executor, store).sync(facts)

        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertEquals(WipeIntentState.ACK_ATTEMPTED, store.load()?.state)
        assertTrue("wipe must not run if ACK_CONFIRMED could not be committed", executor.actions.isEmpty())
    }

    @Test fun retryableAckKeepsUnconfirmedAndDoesNotWipeAcrossPassesUntilConfirmed() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-3", "wipe", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Retryable(503, "offline-1"))
        api.ackResponses.add(AgentResponse.Retryable(503, "offline-2"))
        api.ackResponses.add(AgentResponse.Success(AckDisposition.RECORDED))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()

        val pass1 = engine(api, executor, store).sync(facts)
        assertEquals(SyncOutcome.RETRY_LATER, pass1.outcome)
        assertEquals(WipeIntentState.ACK_ATTEMPTED, store.load()?.state)
        assertTrue("pass 1 must not wipe after retryable ack", executor.actions.isEmpty())

        val pass2 = engine(api, executor, store).sync(facts)
        assertEquals(SyncOutcome.RETRY_LATER, pass2.outcome)
        assertEquals(WipeIntentState.ACK_ATTEMPTED, store.load()?.state)
        assertTrue("pass 2 must not wipe while ack still fails", executor.actions.isEmpty())
        assertEquals(1, api.claimCalls) // recovery runs before claimCommands (only pass 1 claimed)

        val pass3 = engine(api, executor, store).sync(facts)
        assertEquals(SyncOutcome.SYNCED, pass3.outcome)
        assertEquals(1, api.claimCalls)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        assertNull(store.load())
    }

    @Test fun unauthorizedAckClearsIntentAndDoesNotWipeAcrossPasses() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-4", "wipe", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Unauthorized(401))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()
        val session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {})

        val pass1 = engine(api, executor, store, session = session).sync(facts)
        assertEquals(SyncOutcome.REENROLL_REQUIRED, pass1.outcome)
        assertNull("unauthorized ack must clear pending wipe", store.load())
        assertTrue(executor.actions.isEmpty())

        val pass2 = engine(api, executor, store, session = session).sync(facts)
        assertEquals(SyncOutcome.REENROLL_REQUIRED, pass2.outcome)
        assertTrue(executor.actions.isEmpty())
    }

    @Test fun rejectedAckClearsIntentAndDoesNotWipeAcrossPasses() {
        val api = WipeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-5", "wipe", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Rejected(400, "bad state"))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()

        val pass1 = engine(api, executor, store).sync(facts)
        assertEquals(SyncOutcome.SYNCED, pass1.outcome)
        assertNull("rejected ack must clear pending wipe", store.load())
        assertTrue(executor.actions.isEmpty())

        val pass2 = engine(api, executor, store).sync(facts)
        assertEquals(SyncOutcome.SYNCED, pass2.outcome)
        assertTrue(executor.actions.isEmpty())
    }

    @Test fun pendingAckRecoveryContactsServerFirstAndDoesNotWipeOn404() {
        val api = WipeApi()
        api.ackResponses.add(AgentResponse.Success(AckDisposition.ALREADY_RECORDED))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-6", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
        }

        val report = engine(api, executor, store, nowMs = 10_000L).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, api.acked.size)
        assertEquals(1, api.claimCalls) // continued to normal sync after clearing stale intent
        assertNull("404 on unattempted PENDING_ACK must clear without wiping", store.load())
        assertTrue(executor.actions.isEmpty())
    }

    @Test fun pendingAckRecoveryWipesAfterServerConfirmsRecorded() {
        val api = WipeApi()
        api.ackResponses.add(AgentResponse.Success(AckDisposition.RECORDED))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-7", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
        }

        val report = engine(api, executor, store, nowMs = 10_000L).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, api.acked.size)
        assertEquals(0, api.claimCalls)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        assertNull(store.load())
    }

    @Test fun ackAttemptedRecoveryTreats404AndRecordedAsConfirmedAndWipesOnce() {
        val store404 = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-8a", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_ATTEMPTED))
        }
        val api404 = WipeApi().apply { ackResponses.add(AgentResponse.Success(AckDisposition.ALREADY_RECORDED)) }
        val exec404 = WipeExecutor()

        val report404 = engine(api404, exec404, store404, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, report404.outcome)
        assertEquals(1, api404.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), exec404.actions)
        assertNull(store404.load())

        val store200 = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-8b", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_ATTEMPTED))
        }
        val api200 = WipeApi().apply { ackResponses.add(AgentResponse.Success(AckDisposition.RECORDED)) }
        val exec200 = WipeExecutor()

        val report200 = engine(api200, exec200, store200, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, report200.outcome)
        assertEquals(1, api200.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), exec200.actions)
        assertNull(store200.load())
    }

    @Test fun pendingAckRetryInsideSamePassAccepts404OnSecondAttemptAfterDrop() {
        val api = WipeApi()
        api.ackResponses.add(AgentResponse.Retryable(503, "dropped after server commit"))
        api.ackResponses.add(AgentResponse.Success(AckDisposition.ALREADY_RECORDED))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-9", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
        }

        val report = engine(api, executor, store, maxAttempts = 2, nowMs = 10_000L).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(2, api.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        assertNull(store.load())
    }

    @Test fun ackConfirmedResumesWipeWithoutSecondAckAndRespectsGuards() {
        // 1. Valid ACK_CONFIRMED executes immediately without calling api.ack.
        val validStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-10", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val validApi = WipeApi()
        val validExec = WipeExecutor()
        val validReport = engine(validApi, validExec, validStore, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, validReport.outcome)
        assertTrue("no second ack needed once ACK_CONFIRMED", validApi.acked.isEmpty())
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), validExec.actions)
        assertNull(validStore.load())

        // 2. Failed wipe execution keeps ACK_CONFIRMED so next pass within max delay retries.
        val failedStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-11", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val failedExec = WipeExecutor().apply { result = ExecutionResult.Failed("dpm busy") }
        engine(WipeApi(), failedExec, failedStore, nowMs = 10_000L).sync(facts)
        assertEquals(WipeIntentState.ACK_CONFIRMED, failedStore.load()?.state)

        // 3. Blocked wipe keeps ACK_CONFIRMED and skips execute.
        val blockedStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-12", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val blockedExec = WipeExecutor().apply { blocked = "device owner required" }
        engine(WipeApi(), blockedExec, blockedStore, nowMs = 10_000L).sync(facts)
        assertEquals(WipeIntentState.ACK_CONFIRMED, blockedStore.load()?.state)
        assertTrue(blockedExec.actions.isEmpty())

        // 4. Different deviceId discards intent without wiping.
        val wrongDevStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-13", "other-dev", acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val wrongDevExec = WipeExecutor()
        engine(WipeApi(), wrongDevExec, wrongDevStore, nowMs = 10_000L).sync(facts)
        assertNull(wrongDevStore.load())
        assertTrue(wrongDevExec.actions.isEmpty())

        // 5. Expired past max delay discards intent without wiping.
        val expiredStore = RecordingWipeIntentStore().apply {
            save(
                WipeIntent(
                    "w-14",
                    credential.deviceId,
                    acceptedAt = 1_000L,
                    expiresAt = 1_000L + SyncEngine.WIPE_INTENT_TTL_MS,
                    state = WipeIntentState.ACK_CONFIRMED,
                ),
            )
        }
        val expiredExec = WipeExecutor()
        engine(WipeApi(), expiredExec, expiredStore, nowMs = 1_000L + SyncEngine.WIPE_INTENT_MAX_DELAY_MS + 1L).sync(facts)
        assertNull(expiredStore.load())
        assertTrue(expiredExec.actions.isEmpty())

        // 6. Non-ENROLLED session does not wipe.
        val unEnrolledStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-15", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val unEnrolledExec = WipeExecutor()
        val unEnrolledReport = engine(
            WipeApi(),
            unEnrolledExec,
            unEnrolledStore,
            session = AgentSession(AgentState(AgentPhase.REENROLL_REQUIRED, credential), {}),
            nowMs = 10_000L,
        ).sync(facts)
        assertEquals(SyncOutcome.REENROLL_REQUIRED, unEnrolledReport.outcome)
        assertTrue(unEnrolledExec.actions.isEmpty())
    }

    @Test fun missingOrUnknownStoredWipeStateDefaultsToPendingAck() {
        assertEquals(WipeIntentState.PENDING_ACK, WipeIntentState.fromStored(null))
        assertEquals(WipeIntentState.PENDING_ACK, WipeIntentState.fromStored(""))
        assertEquals(WipeIntentState.PENDING_ACK, WipeIntentState.fromStored("LEGACY_UNKNOWN"))
        assertEquals(WipeIntentState.ACK_ATTEMPTED, WipeIntentState.fromStored("ACK_ATTEMPTED"))
        assertEquals(WipeIntentState.ACK_CONFIRMED, WipeIntentState.fromStored("ACK_CONFIRMED"))
    }
}

private class RecordingWipeIntentStore : WipeIntentStore {
    private var current: WipeIntent? = null
    val savedStates = mutableListOf<WipeIntentState>()
    var refuseSave = false
    var refuseState: WipeIntentState? = null

    override fun load(): WipeIntent? = current

    override fun save(intent: WipeIntent): Boolean {
        if (refuseSave || refuseState == intent.state) return false
        current = intent
        savedStates += intent.state
        return true
    }

    override fun clear(): Boolean {
        current = null
        return true
    }
}

private class WipeApi : AgentApi {
    val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
    val ackResponses = ArrayDeque<AgentResponse<AckDisposition>>()
    val acked = mutableListOf<AckOutcome>()
    var claimCalls = 0
    var beforeAck: () -> Unit = {}
    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts) = AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> {
        claimCalls++
        return claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    }
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckDisposition> {
        beforeAck()
        acked += ack
        return ackResponses.removeFirstOrNull() ?: AgentResponse.Success(AckDisposition.RECORDED)
    }
}

private class WipeExecutor : CommandExecutor {
    val actions = mutableListOf<CommandAction>()
    var result: ExecutionResult = ExecutionResult.Succeeded
    var blocked: String? = null
    var beforeExecute: () -> Unit = {}
    override fun execute(action: CommandAction): ExecutionResult {
        beforeExecute()
        actions += action
        return result
    }
    override fun wipeBlockedReason(): String? = blocked
}
