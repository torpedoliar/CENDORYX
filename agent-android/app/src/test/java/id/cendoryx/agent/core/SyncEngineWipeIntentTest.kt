package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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
        nowProvider: () -> Long = { nowMs },
    ): SyncEngine = SyncEngine(
        api,
        executor,
        AckLedger(),
        session,
        Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = maxAttempts), random = { 1.0 }, sleep = {}),
        now = nowProvider,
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
        api.ackResponses.add(AgentResponse.Success(AckReceipt("w-3", credential.deviceId, "succeeded")))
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

    @Test fun pendingAckRecoveryContactsServerFirstAndDoesNotWipeOn404Or409() {
        for (status in listOf(404, 409)) {
            val api = WipeApi()
            api.ackResponses.add(AgentResponse.Rejected(status, "HTTP $status"))
            val executor = WipeExecutor()
            val store = RecordingWipeIntentStore().apply {
                save(WipeIntent("w-6-$status", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
            }

            val report = engine(api, executor, store, nowMs = 10_000L).sync(facts)

            assertEquals(SyncOutcome.SYNCED, report.outcome)
            assertEquals(1, api.acked.size)
            assertEquals(1, api.claimCalls) // continued to normal sync after clearing stale intent
            assertNull("$status on unattempted PENDING_ACK must clear without wiping", store.load())
            assertTrue(executor.actions.isEmpty())
        }
    }

    @Test fun pendingAckRecoveryWipesAfterServerConfirmsSucceeded() {
        val api = WipeApi()
        api.ackResponses.add(AgentResponse.Success(AckReceipt("w-7", credential.deviceId, "succeeded")))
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

    @Test fun ackAttemptedRecoveryWipesOnceWhenServerConfirmsSucceededAfterLostResponse() {
        val store = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-8a", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_ATTEMPTED))
        }
        val api = WipeApi().apply {
            ackResponses.add(AgentResponse.Success(AckReceipt("w-8a", credential.deviceId, "succeeded")))
        }
        val exec = WipeExecutor()

        val report = engine(api, exec, store, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, api.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), exec.actions)
        assertNull(store.load())
    }

    @Test fun ackAttemptedRecoveryClearsIntentAndDoesNotWipeOn404Or409AfterLostRequest() {
        for (status in listOf(404, 409)) {
            val store = RecordingWipeIntentStore().apply {
                save(WipeIntent("w-8b-$status", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_ATTEMPTED))
            }
            val api = WipeApi().apply { ackResponses.add(AgentResponse.Rejected(status, "HTTP $status")) }
            val exec = WipeExecutor()

            val report = engine(api, exec, store, nowMs = 10_000L).sync(facts)
            assertEquals(SyncOutcome.SYNCED, report.outcome)
            assertEquals(1, api.acked.size)
            assertEquals(1, api.claimCalls)
            assertTrue("$status on ACK_ATTEMPTED must not wipe", exec.actions.isEmpty())
            assertNull(store.load())
        }
    }

    @Test fun pendingAckRetryInsideSamePassWipesWhenRetryConfirmsSucceededAfterServerCommit() {
        val api = WipeApi()
        api.ackResponses.add(AgentResponse.Retryable(503, "dropped after server commit"))
        api.ackResponses.add(AgentResponse.Success(AckReceipt("w-9a", credential.deviceId, "succeeded")))
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-9a", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
        }

        val report = engine(api, executor, store, maxAttempts = 2, nowMs = 10_000L).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(2, api.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        assertNull(store.load())
    }

    @Test fun pendingAckRetryInsideSamePassClearsAndDoesNotWipeOn404Or409BeforeServerCommit() {
        for (status in listOf(404, 409)) {
            val api = WipeApi()
            api.ackResponses.add(AgentResponse.Retryable(503, "dropped before server commit"))
            api.ackResponses.add(AgentResponse.Rejected(status, "HTTP $status"))
            val executor = WipeExecutor()
            val store = RecordingWipeIntentStore().apply {
                save(WipeIntent("w-9b-$status", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.PENDING_ACK))
            }

            val report = engine(api, executor, store, maxAttempts = 2, nowMs = 10_000L).sync(facts)

            assertEquals(SyncOutcome.SYNCED, report.outcome)
            assertEquals(2, api.acked.size)
            assertTrue("$status on retry must not wipe", executor.actions.isEmpty())
            assertNull(store.load())
        }
    }

    @Test fun unproven200AckClearsIntentAndDoesNotWipe() {
        val unproven = listOf(
            AckReceipt("other-cmd", credential.deviceId, "succeeded"),
            AckReceipt("w-unproven", "other-dev", "succeeded"),
            AckReceipt("w-unproven", credential.deviceId, "failed"),
            AckReceipt("w-unproven", credential.deviceId, "expired"),
            AckReceipt(null, null, null),
        )
        for (receipt in unproven) {
            val api = WipeApi().apply { ackResponses.add(AgentResponse.Success(receipt)) }
            val executor = WipeExecutor()
            val store = RecordingWipeIntentStore().apply {
                save(WipeIntent("w-unproven", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_ATTEMPTED))
            }

            val report = engine(api, executor, store, nowMs = 10_000L).sync(facts)

            assertEquals(SyncOutcome.SYNCED, report.outcome)
            assertTrue("unproven receipt $receipt must not wipe", executor.actions.isEmpty())
            assertNull(store.load())
        }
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

        // 2. Failed wipe execution reports failure, clears intent, and does not loop retrying wipe.
        val failedStore = RecordingWipeIntentStore().apply {
            save(WipeIntent("w-11", credential.deviceId, acceptedAt = 5_000L, expiresAt = 100_000L, state = WipeIntentState.ACK_CONFIRMED))
        }
        val failedApi = WipeApi()
        val failedExec = WipeExecutor().apply { result = ExecutionResult.Failed("dpm busy") }
        val failedReport = engine(failedApi, failedExec, failedStore, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, failedReport.outcome)
        assertNull(failedStore.load())
        assertEquals(listOf(AckOutcome.failed("dpm busy")), failedApi.acked)
        assertTrue(failedReport.detail?.contains("dpm busy") == true)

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
        assertEquals(WipeIntentState.REPORT_FAILED, WipeIntentState.fromStored("REPORT_FAILED"))
    }

    @Test fun recoveryPastCommandExpiresAtWhileWithinLocalDelayCancelsWipe() {
        for (recoveryOffset in listOf(0L, 5_000L)) {
            var currentNow = 10_000L
            val deadline = currentNow + 10_000L // 20_000L, far shorter than 30-min local delay
            val api = WipeApi().apply {
                claimResponses.add(
                    AgentResponse.Success(
                        listOf(AgentCommand("w-exp-rec-$recoveryOffset", "wipe", emptyMap(), expiresAtEpochMs = deadline)),
                    ),
                )
                ackResponses.add(AgentResponse.Success(AckReceipt("w-exp-rec-$recoveryOffset", credential.deviceId, "succeeded")))
            }
            val executor = WipeExecutor()
            // Unblocked when claiming/creating intent, blocked right after ACK_CONFIRMED so process stops before wipeData.
            api.beforeAck = { executor.blocked = "defer before wipe" }
            val store = RecordingWipeIntentStore()

            val pass1 = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)
            assertEquals(SyncOutcome.SYNCED, pass1.outcome)
            assertEquals(WipeIntentState.ACK_CONFIRMED, store.load()?.state)
            assertTrue("pass 1 deferred wipe before execution", executor.actions.isEmpty())

            // Recovery runs at or after command.expiresAtEpochMs, still well within 30-min WIPE_INTENT_MAX_DELAY_MS.
            executor.blocked = null
            currentNow = deadline + recoveryOffset
            val pass2 = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

            assertEquals(SyncOutcome.SYNCED, pass2.outcome)
            assertNull("expired ACK_CONFIRMED intent must be cleared on recovery", store.load())
            assertTrue("expired wipe must record 0 executions on recovery", executor.actions.isEmpty())
            assertEquals(2, api.claimCalls)
        }
    }

    @Test fun ackConfirmedRecoveryBeforeBoundedDeadlineExecutesWipeOnce() {
        var currentNow = 10_000L
        val deadline = currentNow + 10_000L
        val api = WipeApi().apply {
            claimResponses.add(
                AgentResponse.Success(
                    listOf(AgentCommand("w-valid-rec", "wipe", emptyMap(), expiresAtEpochMs = deadline)),
                ),
            )
            ackResponses.add(AgentResponse.Success(AckReceipt("w-valid-rec", credential.deviceId, "succeeded")))
        }
        val executor = WipeExecutor()
        api.beforeAck = { executor.blocked = "defer before wipe" }
        val store = RecordingWipeIntentStore()

        engine(api, executor, store, nowProvider = { currentNow }).sync(facts)
        assertEquals(WipeIntentState.ACK_CONFIRMED, store.load()?.state)
        assertTrue(executor.actions.isEmpty())

        // Recover 1 ms before command.expiresAtEpochMs (and within local TTL).
        executor.blocked = null
        currentNow = deadline - 1L
        val pass2 = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

        assertEquals(SyncOutcome.SYNCED, pass2.outcome)
        assertEquals(1, api.acked.size)
        assertEquals(listOf<CommandAction>(CommandAction.Wipe), executor.actions)
        assertNull(store.load())
    }

    @Test fun directPathReChecksExpiryRightBeforeWipeWhenClockAdvancesDuringAck() {
        var currentNow = 10_000L
        val deadline = currentNow + 5_000L
        val api = WipeApi().apply {
            claimResponses.add(
                AgentResponse.Success(
                    listOf(AgentCommand("w-direct-exp", "wipe", emptyMap(), expiresAtEpochMs = deadline)),
                ),
            )
            ackResponses.add(AgentResponse.Success(AckReceipt("w-direct-exp", credential.deviceId, "succeeded")))
            beforeAck = { currentNow = deadline }
        }
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()

        val report = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(0, report.executed)
        assertNull("expired wipe intent must be cleared", store.load())
        assertTrue("direct path must cancel wipe when expired before execution", executor.actions.isEmpty())
    }

    @Test fun directPathReChecksExpiryRightBeforeExecuteAfterBlockedCheck() {
        var currentNow = 10_000L
        val deadline = currentNow + 5_000L
        val api = WipeApi().apply {
            claimResponses.add(
                AgentResponse.Success(
                    listOf(AgentCommand("w-direct-exec-exp", "wipe", emptyMap(), expiresAtEpochMs = deadline)),
                ),
            )
            ackResponses.add(AgentResponse.Success(AckReceipt("w-direct-exec-exp", credential.deviceId, "succeeded")))
        }
        var blockedChecks = 0
        val executor = WipeExecutor().apply {
            onBlockedCheck = {
                blockedChecks++
                // Second check happens right before executeConfirmedWipe: advance past deadline.
                if (blockedChecks >= 2) currentNow = deadline
            }
        }
        val store = RecordingWipeIntentStore()

        val report = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(0, report.executed)
        assertNull("expired wipe intent must be cleared right before execution", store.load())
        assertTrue("executor must record 0 wipe executions when expired right before execute", executor.actions.isEmpty())
    }

    @Test fun alreadyExpiredWipeCommandIsNotPersistedAsIntent() {
        val currentNow = 20_000L
        val api = WipeApi().apply {
            claimResponses.add(
                AgentResponse.Success(
                    listOf(AgentCommand("w-stale", "wipe", emptyMap(), expiresAtEpochMs = currentNow)),
                ),
            )
        }
        val executor = WipeExecutor()
        val store = RecordingWipeIntentStore()

        val report = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(1, report.skipped)
        assertNull(store.load())
        assertTrue(executor.actions.isEmpty())
        assertEquals(AckOutcome.FAILED, api.acked.single().result)
    }

    @Test fun ackConfirmedRecoveryReChecksExpiryRightBeforeExecute() {
        var currentNow = 10_000L
        val deadline = 20_000L
        val store = RecordingWipeIntentStore().apply {
            save(
                WipeIntent(
                    commandId = "w-rec-exec-exp",
                    deviceId = credential.deviceId,
                    acceptedAt = 10_000L,
                    expiresAt = deadline,
                    state = WipeIntentState.ACK_CONFIRMED,
                ),
            )
        }
        val api = WipeApi()
        val executor = WipeExecutor().apply {
            onBlockedCheck = { currentNow = deadline }
        }

        val report = engine(api, executor, store, nowProvider = { currentNow }).sync(facts)

        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertNull("expired ACK_CONFIRMED intent must be cleared right before execution", store.load())
        assertTrue("recovery must record 0 wipe executions if expired right before execute", executor.actions.isEmpty())
        assertEquals(1, api.claimCalls)
    }

    @Test fun wipeIntentExpiryHelperRespectsAtOrPastDeadlineBoundary() {
        val intent = WipeIntent(
            commandId = "w-bound",
            deviceId = credential.deviceId,
            acceptedAt = 10_000L,
            expiresAt = 20_000L,
            state = WipeIntentState.ACK_CONFIRMED,
        )
        assertFalse(SyncEngine.isWipeIntentExpired(intent, 19_999L))
        assertTrue(SyncEngine.isWipeIntentExpired(intent, 20_000L))
        assertTrue(SyncEngine.isWipeIntentExpired(intent, 20_001L))
    }

    @Test fun wipeWithoutExceptionClearsIntentAndAllowsNextHeartbeat() {
        val api = WipeApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-alive", "wipe", emptyMap(), null))))
            ackResponses.add(AgentResponse.Success(AckReceipt("w-alive", credential.deviceId, "succeeded")))
        }
        val exec = WipeExecutor().apply { result = ExecutionResult.Succeeded }
        val store = RecordingWipeIntentStore()
        val eng = SyncEngine(
            api,
            exec,
            AckLedger(),
            AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            wipeIntentStore = store,
        )

        val first = eng.sync(facts)
        assertEquals(SyncOutcome.SYNCED, first.outcome)
        assertEquals(1, exec.actions.size)
        assertNull("wipe intent must be cleared so subsequent heartbeats run normally", store.load())

        // Device survived without resetting: next sync sends a normal heartbeat (for server K2 detection).
        val heartbeatsBefore = api.heartbeatCalls
        val second = eng.sync(facts)
        assertEquals(SyncOutcome.SYNCED, second.outcome)
        assertTrue(second.heartbeat)
        assertEquals(heartbeatsBefore + 1, api.heartbeatCalls)
    }

    @Test fun failedWipeAfterAckReportsFailedOn200And409AndAllowsRedelivery() {
        for (response in listOf(
            AgentResponse.Success(AckReceipt("w-fail", credential.deviceId, "failed")),
            AgentResponse.Rejected(409, "already succeeded"),
        )) {
            val api = WipeApi().apply {
                claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-fail", "wipe", emptyMap(), null))))
                ackResponses.add(AgentResponse.Success(AckReceipt("w-fail", credential.deviceId, "succeeded")))
                ackResponses.add(response)
            }
            val exec = WipeExecutor().apply { result = ExecutionResult.Failed("wipe rejected by the device: SecurityException") }
            val store = RecordingWipeIntentStore()
            val ledger = AckLedger()
            val eng = SyncEngine(
                api,
                exec,
                ledger,
                AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
                Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
                now = { 10_000L },
                wipeIntentStore = store,
            )

            val first = eng.sync(facts)
            assertEquals(SyncOutcome.SYNCED, first.outcome)
            assertEquals(
                listOf(AckOutcome.Succeeded, AckOutcome.failed("wipe rejected by the device: SecurityException")),
                api.acked,
            )
            assertNull("failed wipe intent must be cleared so it does not loop", store.load())
            assertFalse("failed wipe must not be recorded in ledger so redelivery runs", ledger.contains("w-fail"))

            // Admin requests wipe again (same command id re-queued by server): agent pulls & executes it.
            api.claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-fail", "wipe", emptyMap(), null))))
            api.ackResponses.add(AgentResponse.Success(AckReceipt("w-fail", credential.deviceId, "succeeded")))
            exec.result = ExecutionResult.Succeeded
            val second = eng.sync(facts)
            assertEquals(SyncOutcome.SYNCED, second.outcome)
            assertEquals(2, exec.actions.size)
            assertNull(store.load())
        }
    }

    @Test fun failedWipeOfflineRetriesFailureReportOnlyWithoutRepeatingWipe() {
        val api = WipeApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-retry", "wipe", emptyMap(), null))))
            ackResponses.add(AgentResponse.Success(AckReceipt("w-retry", credential.deviceId, "succeeded")))
            ackResponses.add(AgentResponse.Retryable(503, "offline"))
            ackResponses.add(AgentResponse.Success(AckReceipt("w-retry", credential.deviceId, "failed")))
        }
        val exec = WipeExecutor().apply { result = ExecutionResult.Failed("wipe rejected by the device: SecurityException") }
        val store = RecordingWipeIntentStore()

        val pass1 = engine(api, exec, store, nowMs = 10_000L).sync(facts)
        assertEquals(SyncOutcome.RETRY_LATER, pass1.outcome)
        assertEquals(1, exec.actions.size)
        assertEquals(WipeIntentState.REPORT_FAILED, store.load()?.state)
        assertEquals("wipe rejected by the device: SecurityException", store.load()?.failureReason)

        val pass2 = engine(api, exec, store, nowMs = 11_000L).sync(facts)
        assertEquals(SyncOutcome.SYNCED, pass2.outcome)
        assertEquals("must not call wipeData again while retrying failure report", 1, exec.actions.size)
        assertEquals(AckOutcome.failed("wipe rejected by the device: SecurityException"), api.acked.last())
        assertNull(store.load())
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
    val ackResponses = ArrayDeque<AgentResponse<AckReceipt>>()
    val acked = mutableListOf<AckOutcome>()
    var claimCalls = 0
    var heartbeatCalls = 0
    var beforeAck: () -> Unit = {}
    override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
    override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
        heartbeatCalls++
        return AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
    }
    override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
    override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> {
        claimCalls++
        return claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
    }
    override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
        beforeAck()
        acked += ack
        return ackResponses.removeFirstOrNull() ?: AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
    }
}

private class WipeExecutor : CommandExecutor {
    val actions = mutableListOf<CommandAction>()
    var result: ExecutionResult = ExecutionResult.Succeeded
    var blocked: String? = null
    var beforeExecute: () -> Unit = {}
    var onBlockedCheck: () -> Unit = {}
    override fun execute(action: CommandAction): ExecutionResult {
        beforeExecute()
        actions += action
        return result
    }
    override fun wipeBlockedReason(): String? {
        onBlockedCheck()
        return blocked
    }
}
