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
        selfPackageName: String? = "id.cendoryx.agent",
        installedVersionCode: () -> Long? = { 23L },
    ): SyncEngine = SyncEngine(
        api, executor, ledger,
        AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
        Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
        now = { 10_000L },
        onLedgerChanged = onLedgerChanged,
        selfPackageName = selfPackageName,
        installedVersionCode = installedVersionCode,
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

    private fun restore(ledger: AckLedger): AckLedger = AckLedger(
        initial = ledger.snapshot(),
        startedIds = ledger.startedSnapshot(),
        pendingAckIds = ledger.pendingAckIdsSnapshot(),
        pendingSelfUpdates = ledger.pendingSelfUpdatesSnapshot(),
    )

    private fun selfUpdateCommand(id: String = "u-1", versionCode: Long = 23L) = AgentCommand(
        id,
        "install_app",
        mapOf(
            "release_id" to "11111111-1111-1111-1111-111111111123",
            "package" to "id.cendoryx.agent",
            "version_code" to versionCode,
            "sha256" to "a".repeat(64),
            "size_bytes" to 1024L,
            "url" to "/v1/agent/apps/11111111-1111-1111-1111-111111111123/apk",
        ),
        null,
    )

    @Test fun rebootSucceededAckFlushesAfterRestartWithoutWaitingForRedelivery() {
        val ledger = AckLedger()
        val cmd = AgentCommand("r-1", "reboot", emptyMap(), null)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger).sync(facts)
        } catch (_: ProcessDiedError) {
        }
        assertEquals(1, firstExecutor.actions.size)
        assertTrue(firstApi.ackedOutcomes.isEmpty())

        // After reboot, claimCommands returns empty because the 5-minute ClaimLease has not expired.
        val restored = restore(ledger)
        val secondApi = FakeAgentApi()
        val secondExecutor = StubExecutor()
        engine(secondApi, secondExecutor, restored).sync(facts)

        assertTrue("reboot must not run a second time", secondExecutor.actions.isEmpty())
        assertEquals(listOf(AckOutcome.Succeeded), secondApi.ackedOutcomes)
        assertTrue("pending reboot ack must clear after server confirms", restored.pendingAckIdsSnapshot().isEmpty())

        // Redelivery after confirmation still re-acks SUCCEEDED without rebooting again.
        secondApi.ackedOutcomes.clear()
        secondApi.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        engine(secondApi, secondExecutor, restored).sync(facts)
        assertTrue(secondExecutor.actions.isEmpty())
        assertEquals(listOf(AckOutcome.Succeeded), secondApi.ackedOutcomes)
    }

    @Test fun rebootLostAckRetriesAndStillRebootsOnlyOnce() {
        val ledger = AckLedger()
        val cmd = AgentCommand("r-2", "reboot", emptyMap(), null)
        val api = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
            failNextAck = true
        }
        val executor = StubExecutor()

        val first = engine(api, executor, ledger).sync(facts)
        assertEquals(SyncOutcome.RETRY_LATER, first.outcome)
        assertEquals(1, executor.actions.size)

        api.failNextAck = false
        val restored = restore(ledger)
        val second = engine(api, executor, restored).sync(facts)
        assertEquals(SyncOutcome.SYNCED, second.outcome)
        assertEquals(1, executor.actions.size)
        assertEquals(listOf(AckOutcome.Succeeded), api.ackedOutcomes)
    }

    @Test fun rejectedRebootPreservesFailureReasonOnRedelivery() {
        val ledger = AckLedger()
        val cmd = AgentCommand("r-3", "reboot", emptyMap(), null)
        val api = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val executor = StubExecutor().apply {
            result = ExecutionResult.Failed("reboot rejected by the device")
        }

        engine(api, executor, ledger).sync(facts)
        api.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        engine(api, executor, restore(ledger)).sync(facts)

        assertEquals(1, executor.actions.size)
        assertEquals(
            listOf(
                AckOutcome.failed("reboot rejected by the device"),
                AckOutcome.failed("reboot rejected by the device"),
            ),
            api.ackedOutcomes,
        )
    }

    @Test fun selfUpdateFlushesSucceededAfterRestartWithoutWaitingForRedelivery() {
        val ledger = AckLedger()
        val cmd = selfUpdateCommand("u-0", 23L)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }
        assertTrue(firstApi.ackedOutcomes.isEmpty())

        // New process starts at target version 23 before ClaimLease expires.
        val restored = restore(ledger)
        val secondApi = FakeAgentApi()
        val secondExecutor = StubExecutor()
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 23L }).sync(facts)

        assertTrue("self-update must not run a second time", secondExecutor.actions.isEmpty())
        assertEquals(listOf(AckOutcome.Succeeded), secondApi.ackedOutcomes)
        assertEquals(AckOutcome.Succeeded, restored.ackOf("u-0"))
        assertTrue(restored.pendingSelfUpdatesSnapshot().isEmpty())
    }

    @Test fun selfUpdateRedeliveryAfterRestartReportsSucceededNotUnknownFailure() {
        val ledger = AckLedger()
        val cmd = selfUpdateCommand("u-1", 23L)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }
        assertTrue(firstApi.ackedOutcomes.isEmpty())

        val restored = restore(ledger)
        val secondApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val secondExecutor = StubExecutor()
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 23L }).sync(facts)

        assertTrue("self-update must not run a second time", secondExecutor.actions.isEmpty())
        assertTrue(
            "expected only Succeeded acks (flush + forced redelivery replay): ${secondApi.ackedOutcomes}",
            secondApi.ackedOutcomes.isNotEmpty() && secondApi.ackedOutcomes.all { it == AckOutcome.Succeeded },
        )
    }

    @Test fun selfUpdateVersionUnchangedReportsClearFailureWithoutReinstalling() {
        val ledger = AckLedger()
        val cmd = selfUpdateCommand("u-2", 23L)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }

        val restored = restore(ledger)
        val secondApi = FakeAgentApi()
        val secondExecutor = StubExecutor()
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 22L }).sync(facts)

        assertTrue("unchanged self-update must not reinstall", secondExecutor.actions.isEmpty())
        val acked = secondApi.ackedOutcomes.single()
        assertEquals(AckOutcome.FAILED, acked.result)
        assertTrue("reason must name target and installed versions: ${acked.reason}", acked.reason?.contains("23") == true && acked.reason?.contains("22") == true)

        // Redelivery replays the exact failure without reinstalling.
        secondApi.ackedOutcomes.clear()
        secondApi.claimResponses.add(AgentResponse.Success(listOf(cmd)))
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 22L }).sync(facts)
        assertTrue(secondExecutor.actions.isEmpty())
        assertEquals(listOf(acked), secondApi.ackedOutcomes)
    }

    @Test fun selfUpdateLostAckRetriesWithoutReinstallingOrFalseFail() {
        val ledger = AckLedger()
        val cmd = selfUpdateCommand("u-3", 23L)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }

        val restored = restore(ledger)
        val secondApi = FakeAgentApi().apply { failNextAck = true }
        val secondExecutor = StubExecutor()
        val firstTry = engine(secondApi, secondExecutor, restored, installedVersionCode = { 23L }).sync(facts)
        assertEquals(SyncOutcome.RETRY_LATER, firstTry.outcome)
        assertTrue(restored.pendingSelfUpdatesSnapshot().containsKey("u-3"))

        secondApi.failNextAck = false
        val secondTry = engine(secondApi, secondExecutor, restore(restored), installedVersionCode = { 23L }).sync(facts)
        assertEquals(SyncOutcome.SYNCED, secondTry.outcome)
        assertTrue(secondExecutor.actions.isEmpty())
        assertEquals(listOf(AckOutcome.Succeeded), secondApi.ackedOutcomes)
    }

    @Test fun selfUpdateDowngradeAndSameVersionDoNotTrackPendingSelfUpdate() {
        val ledger = AckLedger()
        val downgrade = selfUpdateCommand("d-1", 21L)
        val firstApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(downgrade)))
        }
        val firstExecutor = StubExecutor().apply { dieDuringExecute = true }
        try {
            engine(firstApi, firstExecutor, ledger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }
        assertTrue("downgrade must not record pendingSelfUpdates", ledger.pendingSelfUpdatesSnapshot().isEmpty())

        // Restart without redelivery must not flush a fake succeeded ack.
        val restored = restore(ledger)
        val secondApi = FakeAgentApi()
        val secondExecutor = StubExecutor()
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 22L }).sync(facts)
        assertTrue("downgrade must not flush succeeded", secondApi.ackedOutcomes.isEmpty())

        // Redelivery must fail clearly rather than report succeeded.
        secondApi.claimResponses.add(AgentResponse.Success(listOf(downgrade)))
        engine(secondApi, secondExecutor, restored, installedVersionCode = { 22L }).sync(facts)
        assertTrue(secondExecutor.actions.isEmpty())
        val acked = secondApi.ackedOutcomes.single()
        assertEquals(AckOutcome.FAILED, acked.result)
        assertTrue("reason must name 21 and 22: ${acked.reason}", acked.reason?.contains("21") == true && acked.reason?.contains("22") == true)

        // Same-version install_app must not record pendingSelfUpdates either.
        val sameVersionLedger = AckLedger()
        val sameVersion = selfUpdateCommand("s-1", 22L)
        val sameApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(sameVersion)))
        }
        try {
            engine(sameApi, StubExecutor().apply { dieDuringExecute = true }, sameVersionLedger, installedVersionCode = { 22L }).sync(facts)
        } catch (_: ProcessDiedError) {
        }
        assertTrue("same-version must not record pendingSelfUpdates", sameVersionLedger.pendingSelfUpdatesSnapshot().isEmpty())
    }

    @Test fun legacyStartedSelfUpdateResolvesAgainstPayloadVersion() {
        val cmd = selfUpdateCommand("legacy-1", 23L)

        // Upgraded from legacy 0.3.0/0.4.0: only startedIds persisted, no pendingSelfUpdates.
        val reachedLedger = AckLedger(startedIds = setOf("legacy-1"))
        val reachedApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        val reachedExecutor = StubExecutor()
        engine(reachedApi, reachedExecutor, reachedLedger, installedVersionCode = { 23L }).sync(facts)
        assertTrue(reachedExecutor.actions.isEmpty())
        assertEquals(listOf(AckOutcome.Succeeded), reachedApi.ackedOutcomes)
        assertEquals(AckOutcome.Succeeded, reachedLedger.ackOf("legacy-1"))

        // Still on old version: reports clear version failure instead of "outcome unknown".
        val unchangedLedger = AckLedger(startedIds = setOf("legacy-1"))
        val unchangedApi = FakeAgentApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(cmd)))
        }
        engine(unchangedApi, StubExecutor(), unchangedLedger, installedVersionCode = { 22L }).sync(facts)
        val failed = unchangedApi.ackedOutcomes.single()
        assertEquals(AckOutcome.FAILED, failed.result)
        assertTrue("reason must name 23 and 22: ${failed.reason}", failed.reason?.contains("23") == true && failed.reason?.contains("22") == true)
    }
}

private class ProcessDiedError : Error("simulated process death")

/** Records the acked outcome for each command; the rest defer to the package test fake. */
private class FakeAgentApi : AgentApi {
    val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
    val ackedOutcomes = mutableListOf<AckOutcome>()
    var failNextAck = false

    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> =
        AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts) =
        AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
        claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
        if (failNextAck) return AgentResponse.Retryable(503, "transport")
        ackedOutcomes += ack
        return AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
    }
}

private class StubExecutor : CommandExecutor {
    val actions = mutableListOf<CommandAction>()
    var beforeExecute: () -> Unit = {}
    var dieDuringExecute: Boolean = false
    var result: ExecutionResult = ExecutionResult.Succeeded
    override fun execute(action: CommandAction): ExecutionResult {
        beforeExecute()
        actions += action
        if (dieDuringExecute) throw ProcessDiedError()
        return result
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
