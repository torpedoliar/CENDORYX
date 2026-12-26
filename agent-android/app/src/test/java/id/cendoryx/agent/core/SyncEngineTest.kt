package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SyncEngineTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val heartbeatFacts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.2.0")
    private val deviceFacts = DeviceFacts("Zebra", "TC52", 30, "11", "0.2.0", serialNumber = "S123")
    private val sleeps = mutableListOf<Long>()

    private fun retrier(maxAttempts: Int = 2) = Retrier(
        BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = maxAttempts),
        random = { 1.0 },
        sleep = { sleeps += it },
    )

    private fun session(
        phase: AgentPhase = AgentPhase.ENROLLED,
        cred: AgentCredential? = credential,
        persist: (AgentState) -> Unit = {},
    ): AgentSession = AgentSession(AgentState(phase, cred), persist)

    private fun engine(
        api: FakeApi,
        executor: FakeExecutor = FakeExecutor(),
        session: AgentSession = session(),
        ledger: AckLedger = AckLedger(),
        nowMs: Long = 10_000L,
        maxAttempts: Int = 2,
    ): SyncEngine = SyncEngine(api, executor, ledger, session, retrier(maxAttempts), now = { nowMs })

    @Test fun unenrolledAgentMakesNoRequests() {
        val api = FakeApi()
        val report = engine(api, session = session(phase = AgentPhase.UNENROLLED, cred = null)).sync(heartbeatFacts)
        assertEquals(SyncOutcome.NOT_ENROLLED, report.outcome)
        assertTrue(api.calls.isEmpty())
    }

    @Test fun reenrollStateNeverTouchesTheNetworkAgain() {
        val api = FakeApi()
        val engine = engine(api, session = session(phase = AgentPhase.REENROLL_REQUIRED, cred = null))
        repeat(3) { assertEquals(SyncOutcome.REENROLL_REQUIRED, engine.sync(heartbeatFacts).outcome) }
        assertTrue("waiting for a new QR must not hammer the server", api.calls.isEmpty())
    }

    @Test fun heartbeat401ClearsTheCredentialAndStops() {
        val api = FakeApi()
        api.heartbeatResponses.add(AgentResponse.Unauthorized(401))
        val session = session()
        val report = engine(api, session = session).sync(heartbeatFacts)

        assertEquals(SyncOutcome.REENROLL_REQUIRED, report.outcome)
        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
        assertNull(session.state.credential)
        assertEquals(listOf("heartbeat"), api.calls)
    }

    @Test fun heartbeat404AlsoDemandsAReenroll() {
        val api = FakeApi()
        api.heartbeatResponses.add(AgentResponse.Unauthorized(404))
        val session = session()
        assertEquals(SyncOutcome.REENROLL_REQUIRED, engine(api, session = session).sync(heartbeatFacts).outcome)
        assertNull(session.state.credential)
    }

    @Test fun expiredCredentialNeverReachesTheNetwork() {
        val api = FakeApi()
        val expired = credential.copy(expiresAtEpochMs = 9_000L)
        val session = session(cred = expired)
        val report = engine(api, session = session, nowMs = 10_000L).sync(heartbeatFacts)
        assertEquals(SyncOutcome.REENROLL_REQUIRED, report.outcome)
        assertEquals("credential expired", report.detail)
        assertTrue(api.calls.isEmpty())
        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
    }

    @Test fun retryableHeartbeatStopsBeforeTheClaim() {
        val api = FakeApi()
        repeat(2) { api.heartbeatResponses.add(AgentResponse.Retryable(503, "HTTP 503")) }
        val report = engine(api, session = session()).sync(heartbeatFacts)

        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertEquals(listOf("heartbeat", "heartbeat"), api.calls)
        assertEquals(1, sleeps.size)
    }

    @Test fun messageIsExecutedAndAckedExactlyOnce() {
        val api = FakeApi()
        val command = AgentCommand("c-1", "message", mapOf("text" to "halo"), null)
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        val executor = FakeExecutor()
        val ledger = AckLedger()
        val engine = engine(api, executor, ledger = ledger)

        val report = engine.sync(heartbeatFacts)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, report.claimed)
        assertEquals(1, report.executed)
        assertEquals(1, report.acked)
        assertEquals(listOf<CommandAction>(CommandAction.ShowMessage("halo")), executor.actions)
        assertEquals("c-1", api.acks.single().first)
        assertEquals(AckOutcome.Succeeded, api.acks.single().second)
        assertTrue(ledger.contains("c-1"))

        // A replay of the same command must not run again. The loop re-acks with the
        // recorded outcome instead: if the first ack was lost, the server still holds the
        // command 'sent' and needs a result; if it was received, the 404 ends it.
        api.calls.clear()
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        val second = engine.sync(heartbeatFacts)
        assertEquals(0, second.executed)
        assertEquals(0, second.acked)
        assertEquals(1, second.skipped)
        assertEquals(1, executor.actions.size)
        assertEquals(2, api.acks.size)
        assertEquals("succeeded", api.acks.last().second.result)
    }

    @Test fun retryableAckThenRestartReplaysResultWithoutExecution() {
        val api = FakeApi()
        val command = AgentCommand("retry-message", "message", mapOf("text" to "Test notice"), null)
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        api.ackResponses.add(AgentResponse.Retryable(503, "offline"))
        val executor = FakeExecutor().apply { result = ExecutionResult.Failed("test failure") }
        val ledger = AckLedger()
        assertEquals(SyncOutcome.RETRY_LATER, engine(api, executor, ledger = ledger, maxAttempts = 1).sync(heartbeatFacts).outcome)
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        engine(api, executor, ledger = AckLedger(initial = ledger.snapshot())).sync(heartbeatFacts)
        assertEquals(1, executor.actions.size)
        assertEquals(AckOutcome.failed("test failure"), api.acks.last().second)
    }

    @Test fun ledgerWriteFailureDoesNotAckOrRepeatInSameEngine() {
        val api = FakeApi()
        val command = AgentCommand("write-failure", "message", mapOf("text" to "Test notice"), null)
        val executor = FakeExecutor()
        var writable = false
        val engine = SyncEngine(api, executor, AckLedger(), session(), retrier(), onLedgerChanged = { writable })
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        assertEquals(SyncOutcome.RETRY_LATER, engine.sync(heartbeatFacts).outcome)
        assertTrue(api.acks.isEmpty())
        writable = true
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        assertEquals(SyncOutcome.SYNCED, engine.sync(heartbeatFacts).outcome)
        assertEquals(1, executor.actions.size)
        assertEquals(AckOutcome.Succeeded, api.acks.single().second)
    }

    @Test fun executorFailureIsAckedWithItsReason() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null))))
        val executor = FakeExecutor().apply { result = ExecutionResult.Failed("device owner required") }
        engine(api, executor).sync(heartbeatFacts)

        assertEquals("failed", api.acks.single().second.result)
        assertEquals("device owner required", api.acks.single().second.reason)
    }

    @Test fun anExecutorExceptionIsAckedFailedInsteadOfAbortingThePass() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null), AgentCommand("c-2", "ring", emptyMap(), null))))
        val executor = FakeExecutor().apply { throwOnExecute = IllegalStateException("boom") }
        engine(api, executor).sync(heartbeatFacts)

        assertEquals(2, api.acks.size)
        assertEquals("failed", api.acks[0].second.result)
        assertEquals("execution failed: IllegalStateException", api.acks[0].second.reason)
    }

    @Test fun remoteWipeIsAckedFirstThenExecuted() {
        val api = FakeApi()
        val wipe = AgentCommand("w-1", "wipe", emptyMap(), null)
        val later = AgentCommand("c-2", "lock", emptyMap(), null)
        api.claimResponses.add(AgentResponse.Success(listOf(wipe, later)))
        val executor = FakeExecutor().apply { apiForOrdering = api }
        val report = engine(api, executor).sync(heartbeatFacts)

        // ADR 0053: no operator tap. The success ack must leave BEFORE wipeData erases the agent.
        assertEquals(listOf("w-1" to AckOutcome.Succeeded), api.acks)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        val ackIndex = api.calls.indexOf("ack:w-1")
        assertTrue("ack before wipe", ackIndex >= 0 && executor.wipeAfterCalls == ackIndex + 1)
        // Nothing runs after a wipe: the lock behind it is left for a device that no longer exists.
        assertEquals(1, report.executed)
        assertEquals("wipe started", report.detail)
    }

    @Test fun remoteWipeWithoutDeviceOwnerIsAckedFailedAndNotExecuted() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-1", "wipe", emptyMap(), null))))
        val executor = FakeExecutor().apply { wipeBlocked = "device owner required" }
        engine(api, executor).sync(heartbeatFacts)

        assertTrue(executor.actions.isEmpty())
        assertEquals("failed", api.acks.single().second.result)
        assertEquals("device owner required", api.acks.single().second.reason)
    }

    @Test fun remoteWipeWaitsWhenTheAckDoesNotLand() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-1", "wipe", emptyMap(), null))))
        repeat(5) { api.ackResponses.add(AgentResponse.Retryable(503, "offline")) }
        val executor = FakeExecutor()
        engine(api, executor).sync(heartbeatFacts)

        assertTrue("no wipe while the server has not heard the result", executor.actions.isEmpty())
    }

    @Test fun unknownCommandTypeIsAckedFailed() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "nuke", emptyMap(), null))))
        val executor = FakeExecutor()
        engine(api, executor).sync(heartbeatFacts)

        assertTrue(executor.actions.isEmpty())
        assertTrue(api.acks.single().second.reason!!.contains("unsupported command type"))
    }

    @Test fun expiredCommandIsNotExecuted() {
        val api = FakeApi()
        val stale = AgentCommand("c-1", "lock", emptyMap(), expiresAtEpochMs = 9_999L)
        api.claimResponses.add(AgentResponse.Success(listOf(stale)))
        val executor = FakeExecutor()
        val report = engine(api, executor, nowMs = 10_000L).sync(heartbeatFacts)

        assertTrue(executor.actions.isEmpty())
        assertEquals(1, report.skipped)
        assertEquals("command expired before execution", api.acks.single().second.reason)
    }

    @Test fun ackIsRetriedWithBackoffThenRemembered() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Retryable(503, "HTTP 503"))
        api.ackResponses.add(AgentResponse.Success(AckReceipt("c-1", credential.deviceId, "succeeded")))
        val ledger = AckLedger()
        val report = engine(api, ledger = ledger).sync(heartbeatFacts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(2, api.acks.size)
        assertEquals(1, sleeps.size)
        assertEquals(1, report.acked)
        assertTrue(ledger.contains("c-1"))
    }

    @Test fun anAlreadyGoneAckCountsAsDone() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Rejected(404, "HTTP 404"))
        val ledger = AckLedger()
        engine(api, ledger = ledger).sync(heartbeatFacts)

        assertEquals(1, api.acks.size)
        assertTrue("a 404 on ack must not be retried forever", ledger.contains("c-1"))
    }

    @Test fun rejectedAckIsRememberedToAvoidAHotLoop() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Rejected(400, "HTTP 400"))
        val ledger = AckLedger()
        val report = engine(api, ledger = ledger).sync(heartbeatFacts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, api.acks.size)
        assertTrue(ledger.contains("c-1"))
        assertTrue(report.detail!!.contains("ack rejected"))
    }

    @Test fun unauthorizedAckMidPassForcesAReenroll() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("c-1", "lock", emptyMap(), null))))
        api.ackResponses.add(AgentResponse.Unauthorized(401))
        val session = session()
        val report = engine(api, session = session).sync(heartbeatFacts)

        assertEquals(SyncOutcome.REENROLL_REQUIRED, report.outcome)
        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
        assertNull(session.state.credential)
    }

    @Test fun enrollSuccessStoresTheCredential() {
        val api = FakeApi()
        api.enrollResponses.add(AgentResponse.Success(EnrollmentGrant(credential, rotated = false)))
        val session = session(phase = AgentPhase.UNENROLLED, cred = null)
        val report = engine(api, session = session).enroll("tok-1", deviceFacts)

        assertEquals(EnrollOutcome.ENROLLED, report.outcome)
        assertEquals("dev-1", report.deviceId)
        assertTrue(session.canSync(0L))
        assertEquals(listOf("enroll"), api.calls)
    }

    @Test fun refusedEnrollmentIsNotRetried() {
        val api = FakeApi()
        api.enrollResponses.add(AgentResponse.Unauthorized(403))
        val session = session(phase = AgentPhase.UNENROLLED, cred = null)
        val report = engine(api, session = session).enroll("tok-1", deviceFacts)

        assertEquals(EnrollOutcome.REFUSED, report.outcome)
        assertEquals(1, api.enrollAttempts)
        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
    }

    @Test fun enrollWithoutTokenDoesNothing() {
        val api = FakeApi()
        val report = engine(api, session = session(phase = AgentPhase.UNENROLLED, cred = null)).enroll(null, deviceFacts)
        assertEquals(EnrollOutcome.NO_TOKEN, report.outcome)
        assertTrue(api.calls.isEmpty())
    }

    @Test fun retryableEnrollmentIsRetriedUpToThePolicy() {
        val api = FakeApi()
        repeat(3) { api.enrollResponses.add(AgentResponse.Retryable(503, "HTTP 503")) }
        val session = session(phase = AgentPhase.UNENROLLED, cred = null)
        val report = engine(api, session = session, maxAttempts = 3).enroll("tok-1", deviceFacts)

        assertEquals(EnrollOutcome.RETRY_LATER, report.outcome)
        assertEquals(3, api.enrollAttempts)
        assertEquals(2, sleeps.size)
    }

    @Test fun publishedPolicyIsRetainedAndReportedOnHeartbeat() {
        val api = FakeApi()
        val policy = PublishedAgentPolicy("p-1", 7, "2026-11-02T10:00:00Z", mapOf("kiosk" to true))
        api.policyResponses.add(AgentResponse.Success(policy))
        var retained: PublishedAgentPolicy? = null
        val engine = SyncEngine(api, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L }, retainPolicy = { retained = it; true })
        val report = engine.sync(heartbeatFacts)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(policy, retained)
        assertEquals(7L, api.lastHeartbeatFacts?.policyVersionSeen)
    }

    @Test fun policyIsNotClaimedWithoutAStorageCallback() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(PublishedAgentPolicy("p-1", 9, "2026-11-02T10:00:00Z", emptyMap())))
        val report = engine(api).sync(heartbeatFacts)
        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertNull(api.lastHeartbeatFacts)
    }

    @Test fun failedPolicyPersistenceDoesNotReportVersionOrHeartbeat() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(PublishedAgentPolicy("p-1", 8, "2026-11-02T10:00:00Z", emptyMap())))
        var heartbeatCalls = 0
        val wrapped = object : AgentApi by api {
            override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
                heartbeatCalls++
                return api.heartbeat(credential, facts)
            }
        }
        val engine = SyncEngine(wrapped, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L }, retainPolicy = { false })
        val report = engine.sync(heartbeatFacts)
        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertEquals(0, heartbeatCalls)
        assertNull(api.lastHeartbeatFacts)
    }

    @Test fun noPublishedPolicyKeepsPreviouslySeenVersion() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(null))
        val facts = heartbeatFacts.copy(policyVersionSeen = 4L)
        engine(api).sync(facts)
        assertEquals(4L, api.lastHeartbeatFacts?.policyVersionSeen)
    }

    @Test fun policyFetchFailureKeepsHeartbeatMovingAndReturnsSyncedWithRetryFlag() {
        val api = FakeApi()
        val failingPolicy = object : AgentApi by api {
            override fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?> =
                AgentResponse.Retryable(503, "down")
        }
        val report = SyncEngine(failingPolicy, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L })
            .sync(heartbeatFacts)
        assertTrue(report.heartbeat)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertTrue(report.policyFetchFailed)
    }

    @Test fun policyUnauthorizedClearsCredentialBeforeHeartbeat() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Unauthorized(401))
        val session = session()
        val report = engine(api, session = session).sync(heartbeatFacts)
        assertEquals(SyncOutcome.REENROLL_REQUIRED, report.outcome)
        assertNull(session.state.credential)
        assertTrue(api.calls.isEmpty())
        assertEquals(1, api.policyAttempts)
    }

    // ---- policy enforcement (ADR 0041) ---------------------------------------------------

    private class RecordingApplier : PolicyApplier {
        var plans: List<PolicyRule>? = null
        var outcome: RuleApplyState = RuleApplyState.APPLIED
        override fun applyAll(rules: List<PolicyRule>): List<RuleOutcome> {
            plans = rules
            return rules.map { RuleOutcome(it.name, outcome, if (outcome == RuleApplyState.APPLIED) null else "nope") }
        }
    }

    private val enforcedPolicy = PublishedAgentPolicy(
        "p-1", 7, "2026-11-02T10:00:00Z",
        mapOf(
            "camera" to mapOf<String, Any?>("disabled" to true),
            "kiosk" to mapOf<String, Any?>("allowlist" to listOf("com.example.kiosk")),
            "probe" to true,
        ),
    )

    private fun applyEngine(
        api: FakeApi,
        applier: RecordingApplier,
        ledger: AckLedger = AckLedger(),
        persisted: MutableList<PolicyApplyResult> = mutableListOf(),
        persistOk: Boolean = true,
    ): SyncEngine = SyncEngine(
        api, FakeExecutor(), ledger, session(), retrier(), now = { 10_000L },
        retainPolicy = { true },
        policyApplier = applier,
        persistApplyState = { if (persistOk) persisted.add(it); persistOk },
    )

    @Test fun policyRulesAreAppliedPerItemAndReportedOnHeartbeat() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(enforcedPolicy))
        val applier = RecordingApplier()
        val persisted = mutableListOf<PolicyApplyResult>()
        val report = applyEngine(api, applier, persisted = persisted).sync(heartbeatFacts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        // The unknown rule is reported unsupported, not executed.
        assertEquals(listOf<PolicyRule>(CameraRule(true), KioskRule(listOf("com.example.kiosk"))), applier.plans)
        assertEquals(7L, api.lastHeartbeatFacts?.appliedPolicyVersion)
        assertEquals("partial", api.lastHeartbeatFacts?.policyApplyState)
        val wire = api.lastHeartbeatFacts?.policyRuleStatus ?: emptyList()
        assertEquals(3, wire.size)
        assertTrue(wire.any { it["rule"] == "probe" && it["state"] == "unsupported" })
        assertTrue(wire.any { it["rule"] == "camera" && it["state"] == "applied" })
        assertEquals(1, persisted.size)
        assertEquals(7L, report.appliedPolicy?.version)
    }

    @Test fun appliedVersionIsOnlySentWhenEveryRuleIsTerminal() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(enforcedPolicy))
        val applier = RecordingApplier()
        applyEngine(api, applier).sync(heartbeatFacts)
        // All terminal (one unsupported): applied version IS sent despite the partial level.
        assertEquals(7L, api.lastHeartbeatFacts?.appliedPolicyVersion)
    }

    @Test fun aFailedApplyStillReportsTerminalOutcomes() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(enforcedPolicy))
        val applier = RecordingApplier().apply { outcome = RuleApplyState.FAILED }
        applyEngine(api, applier).sync(heartbeatFacts)
        // failed is a terminal state too: the version is applied-with-failures, not pending.
        assertEquals("partial", api.lastHeartbeatFacts?.policyApplyState)
        assertEquals(7L, api.lastHeartbeatFacts?.appliedPolicyVersion)
    }

    @Test fun failedApplyPersistenceStopsThePassBeforeTheHeartbeat() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(enforcedPolicy))
        var heartbeatCalls = 0
        val wrapped = object : AgentApi by api {
            override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
                heartbeatCalls++
                return api.heartbeat(credential, facts)
            }
        }
        val applier = RecordingApplier()
        val engine = SyncEngine(
            wrapped, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L },
            retainPolicy = { true }, policyApplier = applier, persistApplyState = { false },
        )
        val report = engine.sync(heartbeatFacts)
        assertEquals(SyncOutcome.RETRY_LATER, report.outcome)
        assertEquals(0, heartbeatCalls)
        assertNull(api.lastHeartbeatFacts)
    }

    @Test fun withoutAnApplierOnlyTheSeenVersionIsReported() {
        val api = FakeApi()
        api.policyResponses.add(AgentResponse.Success(enforcedPolicy))
        val engine = SyncEngine(api, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L }, retainPolicy = { true })
        engine.sync(heartbeatFacts)
        assertEquals(7L, api.lastHeartbeatFacts?.policyVersionSeen)
        assertNull(api.lastHeartbeatFacts?.appliedPolicyVersion)
        assertNull(api.lastHeartbeatFacts?.policyApplyState)
        assertTrue(api.lastHeartbeatFacts?.policyRuleStatus.isNullOrEmpty())
    }

    @Test fun theSamePolicyReappliesOnEveryPassSoRestrictionsReassert() {
        // The server answers the published policy on every fetch (agent_policy.go), so every
        // sync pass re-applies and re-reports the current version: OEM quirks that loosen a
        // restriction are corrected on the next pass without a new version being published.
        val api = FakeApi()
        val always = object : AgentApi by api {
            override fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?> =
                AgentResponse.Success(
                    PublishedAgentPolicy(
                        "p-1", 7, "2026-11-02T10:00:00Z",
                        mapOf("camera" to mapOf<String, Any?>("disabled" to true)),
                    ),
                )
        }
        var calls = 0
        val persisted = mutableListOf<PolicyApplyResult>()
        val engine = SyncEngine(
            always, FakeExecutor(), AckLedger(), session(), retrier(), now = { 10_000L },
            retainPolicy = { true },
            policyApplier = object : PolicyApplier {
                override fun applyAll(rules: List<PolicyRule>): List<RuleOutcome> {
                    calls++
                    return rules.map { RuleOutcome(it.name, RuleApplyState.APPLIED, null) }
                }
            },
            persistApplyState = { persisted.add(it); true },
        )
        engine.sync(heartbeatFacts)
        engine.sync(heartbeatFacts)
        assertEquals(2, calls)
        assertEquals(2, persisted.size)
        assertEquals(7L, api.lastHeartbeatFacts?.appliedPolicyVersion)
        assertEquals("applied", api.lastHeartbeatFacts?.policyApplyState)
    }

    @Test fun waitingKioskPrerequisiteKeepsAppliedVersionNullAndReportsPending() {
        val api = FakeApi()
        api.policyResponses.add(
            AgentResponse.Success(
                PublishedAgentPolicy(
                    policyId = "p-1",
                    version = 12L,
                    publishedAt = "2026-12-03T00:00:00Z",
                    rules = mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")))),
                ),
            ),
        )
        val applier = object : PolicyApplier {
            override fun applyAll(rules: List<PolicyRule>): List<RuleOutcome> =
                listOf(RuleOutcome("kiosk", RuleApplyState.WAITING, "waiting_prereq: com.sli.qc (attempt 1/3)"))
        }
        val engine = SyncEngine(
            api = api,
            executor = FakeExecutor(),
            ledger = AckLedger(),
            session = session(),
            retrier = retrier(),
            retainPolicy = { true },
            policyApplier = applier,
            persistApplyState = { true },
        )
        val report = engine.sync(heartbeatFacts)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(12L, api.lastHeartbeatFacts?.policyVersionSeen)
        assertNull(api.lastHeartbeatFacts?.appliedPolicyVersion)
        assertEquals("pending", api.lastHeartbeatFacts?.policyApplyState)
        val kioskStatus = api.lastHeartbeatFacts?.policyRuleStatus?.singleOrNull { it["rule"] == "kiosk" }
        assertEquals("waiting", kioskStatus?.get("state"))
        assertEquals("waiting_prereq: com.sli.qc (attempt 1/3)", kioskStatus?.get("reason"))
    }

    // ---- reboot idempotency (agent-v1 §6) ----------------------------------------------

    @Test fun rebootIsRecordedBeforeThePlatformCallSoRedeliveryCannotLoop() {
        val api = FakeApi()
        val command = AgentCommand("r-1", "reboot", emptyMap(), null)
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        val ledger = AckLedger()
        var ledgerSaved = 0
        val executor = FakeExecutor()
        val engine = SyncEngine(
            api, executor, ledger, session(), retrier(), now = { 10_000L },
            onLedgerChanged = { ledgerSaved++; true },
        )
        val report = engine.sync(heartbeatFacts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals("succeeded", ledger.outcomeOf("r-1"))
        // The id was persisted before executor.execute ran; the ack lands afterwards.
        assertTrue(ledgerSaved >= 2)

        // The process died before the ack reached the server: redelivery re-acks, never
        // executes a second reboot.
        api.calls.clear()
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        val second = engine.sync(heartbeatFacts)
        assertEquals(0, second.executed)
        assertEquals(1, second.skipped)
        assertEquals("succeeded", api.acks.last().second.result)
        assertEquals(1, executor.actions.size)
    }

    @Test fun aRejectedRebootIsRecordedFailedAndAckedFailed() {
        val api = FakeApi()
        api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("r-1", "reboot", emptyMap(), null))))
        val ledger = AckLedger()
        val executor = FakeExecutor().apply { result = ExecutionResult.Failed("reboot rejected by the device") }
        SyncEngine(api, executor, ledger, session(), retrier(), now = { 10_000L }, onLedgerChanged = { true }).sync(heartbeatFacts)

        assertEquals("failed", ledger.outcomeOf("r-1"))
        assertEquals("failed", api.acks.single().second.result)
    }

    @Test fun clearAppDataSequenceExecutesBeforeReboot() {
        val api = FakeApi()
        api.claimResponses.add(
            AgentResponse.Success(
                listOf(
                    AgentCommand("c-1", "clear_app_data", mapOf("package" to "com.symbol.datawedge"), null),
                    AgentCommand("c-2", "clear_app_data", mapOf("package" to "com.zebra.zvahelper"), null),
                    AgentCommand("c-3", "reboot", emptyMap(), null),
                ),
            ),
        )
        val ledger = AckLedger()
        val executor = FakeExecutor()
        val report = SyncEngine(api, executor, ledger, session(), retrier(), now = { 10_000L }, onLedgerChanged = { true }).sync(heartbeatFacts)

        assertEquals(3, report.executed)
        assertEquals(
            listOf(
                CommandAction.ClearAppData("com.symbol.datawedge"),
                CommandAction.ClearAppData("com.zebra.zvahelper"),
                CommandAction.Reboot,
            ),
            executor.actions,
        )
        assertEquals(listOf("c-1", "c-2", "c-3"), api.acks.map { it.first })
    }

    // ---- fakes -------------------------------------------------------------------------

    private class FakeApi : AgentApi {
        val calls = mutableListOf<String>()
        val acks = mutableListOf<Pair<String, AckOutcome>>()
        val enrollResponses = ArrayDeque<AgentResponse<EnrollmentGrant>>()
        val heartbeatResponses = ArrayDeque<AgentResponse<AgentWire.HeartbeatReply>>()
        val policyResponses = ArrayDeque<AgentResponse<PublishedAgentPolicy?>>()
        var policyAttempts = 0
        var lastHeartbeatFacts: HeartbeatFacts? = null
        val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
        val ackResponses = ArrayDeque<AgentResponse<AckReceipt>>()
        var enrollAttempts = 0

        override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> {
            calls += "enroll"
            enrollAttempts++
            return enrollResponses.removeFirstOrNull() ?: AgentResponse.Rejected(500, "unscripted enroll")
        }

        override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
            calls += "heartbeat"
            lastHeartbeatFacts = facts
            return heartbeatResponses.removeFirstOrNull() ?: AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
        }

        override fun fetchPolicy(credential: String): AgentResponse<PublishedAgentPolicy?> {
            policyAttempts++
            return policyResponses.removeFirstOrNull() ?: AgentResponse.Success(null)
        }

        override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> {
            calls += "claim"
            return claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
        }

        override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
            calls += "ack:" + commandId
            acks += commandId to ack
            return ackResponses.removeFirstOrNull()
                ?: AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
        }
    }

    private class FakeExecutor : CommandExecutor {
        val actions = mutableListOf<CommandAction>()
        var result: ExecutionResult = ExecutionResult.Succeeded
        var wipeBlocked: String? = null
        /** How many API calls had happened when the wipe executed (ordering proof). */
        var wipeAfterCalls = -1
        var apiForOrdering: FakeApi? = null

        var throwOnExecute: RuntimeException? = null

        override fun execute(action: CommandAction): ExecutionResult {
            if (action == CommandAction.Wipe) wipeAfterCalls = apiForOrdering?.calls?.size ?: -1
            actions += action
            throwOnExecute?.let { throw it }
            return result
        }

        override fun wipeBlockedReason(): String? = wipeBlocked
    }

    @Test fun resumeKioskCommandExecutesAndAcksSucceeded() {
        val api = FakeApi()
        val command = AgentCommand("c-rk", "resume_kiosk", emptyMap(), null)
        api.claimResponses.add(AgentResponse.Success(listOf(command)))
        val executor = FakeExecutor()
        val report = engine(api, executor).sync(heartbeatFacts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, report.executed)
        assertEquals(1, report.acked)
        assertEquals(listOf<CommandAction>(CommandAction.ResumeKiosk), executor.actions)
        assertEquals("c-rk" to AckOutcome.Succeeded, api.acks.single())
    }
}
