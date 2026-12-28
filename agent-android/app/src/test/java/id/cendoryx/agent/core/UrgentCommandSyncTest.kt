package id.cendoryx.agent.core

import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class UrgentCommandSyncTest {
    @get:Rule val tmp = TemporaryFolder()

    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.5.0")
    private val sha = "e".repeat(64)

    private class FakeApi : AgentApi {
        val claimResponses = ArrayDeque<AgentResponse<List<AgentCommand>>>()
        val acked = mutableListOf<Pair<String, AckOutcome>>()
        var heartbeatCalls = 0
        override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
        override fun heartbeat(credential: String, facts: HeartbeatFacts): AgentResponse<AgentWire.HeartbeatReply> {
            heartbeatCalls++
            return AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
        }
        override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
        override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
            claimResponses.removeFirstOrNull() ?: AgentResponse.Success(emptyList())
        override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
            acked += commandId to ack
            return AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
        }
    }

    private fun installCmd(id: String) = AgentCommand(
        id = id,
        type = "install_app",
        payload = mapOf(
            "release_id" to "11111111-1111-4111-8111-111111111111",
            "package" to "com.example.big",
            "version_code" to 2L,
            "sha256" to sha,
            "size_bytes" to 10_000L,
            "url" to "/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk",
        ),
        expiresAtEpochMs = null,
    )

    @Test fun urgentCommandsRunWhileDownloadIsInFlightAndDownloadReportsOnce() {
        val pool = Executors.newSingleThreadExecutor()
        val lane = BackgroundCommandLane(executor = pool)
        val downloadStarted = CountDownLatch(1)
        val releaseDownload = CountDownLatch(1)
        val executed = mutableListOf<String>()
        val api = FakeApi()
        val executor = object : CommandExecutor {
            override fun execute(action: CommandAction): ExecutionResult = when (action) {
                is CommandAction.InstallApp -> {
                    synchronized(executed) { executed += "install" }
                    downloadStarted.countDown()
                    releaseDownload.await(5, TimeUnit.SECONDS)
                    ExecutionResult.Succeeded
                }
                CommandAction.Lock -> {
                    synchronized(executed) { executed += "lock" }
                    ExecutionResult.Succeeded
                }
                is CommandAction.ResetPassword -> {
                    synchronized(executed) { executed += "reset_password" }
                    ExecutionResult.Succeeded
                }
                else -> ExecutionResult.Succeeded
            }
            override fun wipeBlockedReason(): String? = null
        }
        val engine = SyncEngine(
            api = api,
            executor = executor,
            ledger = AckLedger(),
            session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            retrier = Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            commandLane = lane,
        )

        try {
            api.claimResponses.add(AgentResponse.Success(listOf(installCmd("dl-1"))))
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
            assertTrue("download must have started on background lane", downloadStarted.await(2, TimeUnit.SECONDS))
            assertTrue("download must still be running", api.acked.none { it.first == "dl-1" })

            api.claimResponses.add(
                AgentResponse.Success(
                    listOf(
                        installCmd("dl-1"),
                        AgentCommand("lock-1", "lock", emptyMap(), null),
                        AgentCommand("rp-1", "reset_password", mapOf("password" to "123456"), null),
                    ),
                ),
            )
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
            assertEquals(listOf("lock-1" to AckOutcome.Succeeded, "rp-1" to AckOutcome.Succeeded), api.acked)
            assertEquals(1, executed.count { it == "install" })

            releaseDownload.countDown()
            val deadline = System.currentTimeMillis() + 2_000L
            while (lane.pendingCompletedCount() == 0 && System.currentTimeMillis() < deadline) Thread.sleep(10)
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
            assertEquals(1, api.acked.count { it.first == "dl-1" })
            assertEquals(1, executed.count { it == "install" })
        } finally {
            releaseDownload.countDown()
            pool.shutdownNow()
        }
    }

    @Test fun normalCommandsWaitBehindActiveDownloadInOrder() {
        val pool = Executors.newSingleThreadExecutor()
        val lane = BackgroundCommandLane(executor = pool)
        val downloadStarted = CountDownLatch(1)
        val releaseDownload = CountDownLatch(1)
        val order = mutableListOf<String>()
        val api = FakeApi()
        val executor = object : CommandExecutor {
            override fun execute(action: CommandAction): ExecutionResult = when (action) {
                is CommandAction.InstallApp -> {
                    downloadStarted.countDown()
                    releaseDownload.await(5, TimeUnit.SECONDS)
                    synchronized(order) { order += "install" }
                    ExecutionResult.Succeeded
                }
                is CommandAction.ClearAppData -> {
                    synchronized(order) { order += "clear" }
                    ExecutionResult.Succeeded
                }
                else -> ExecutionResult.Succeeded
            }
            override fun wipeBlockedReason(): String? = null
        }
        val engine = SyncEngine(
            api = api,
            executor = executor,
            ledger = AckLedger(),
            session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            retrier = Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            commandLane = lane,
        )

        try {
            api.claimResponses.add(
                AgentResponse.Success(
                    listOf(
                        installCmd("dl-1"),
                        AgentCommand("clr-1", "clear_app_data", mapOf("package" to "com.example.big"), null),
                    ),
                ),
            )
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
            assertTrue(downloadStarted.await(2, TimeUnit.SECONDS))
            releaseDownload.countDown()
            val deadline = System.currentTimeMillis() + 2_000L
            while (lane.pendingCompletedCount() < 2 && System.currentTimeMillis() < deadline) Thread.sleep(10)
            assertEquals(listOf("install", "clear"), order)
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
            assertEquals(listOf("dl-1", "clr-1"), api.acked.map { it.first })
        } finally {
            releaseDownload.countDown()
            pool.shutdownNow()
        }
    }

    @Test fun urgentCommandsRunBeforeDownloadsInSameBatch() {
        val order = mutableListOf<String>()
        val api = FakeApi().apply {
            claimResponses.add(
                AgentResponse.Success(
                    listOf(
                        installCmd("dl-0"),
                        AgentCommand("lock-0", "lock", emptyMap(), null),
                    ),
                ),
            )
        }
        val executor = object : CommandExecutor {
            override fun execute(action: CommandAction): ExecutionResult {
                order += when (action) {
                    is CommandAction.InstallApp -> "install"
                    CommandAction.Lock -> "lock"
                    else -> "other"
                }
                return ExecutionResult.Succeeded
            }
            override fun wipeBlockedReason(): String? = null
        }
        val engine = SyncEngine(
            api = api,
            executor = executor,
            ledger = AckLedger(),
            session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            retrier = Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
        )
        assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
        assertEquals(listOf("lock", "install"), order)
    }

    @Test fun tenSecondNetworkDropResumesAndSucceedsWithinOneCommand() {
        var fakeNow = 0L
        var attempts = 0
        val res = ResumableDownloads.downloadWithRetry(
            progressBytes = { 14_000_000L },
            sleep = { ms -> fakeNow += ms },
            nowMs = { fakeNow },
        ) {
            attempts++
            if (fakeNow < 10_000L) {
                AgentResponse.Retryable(0, "download I/O: Failed to connect")
            } else {
                AgentResponse.Success(Unit)
            }
        }
        assertTrue("10s outage must succeed inside one command, got $res (elapsed=${fakeNow}ms, attempts=$attempts)", res is AgentResponse.Success)
    }

    @Test fun prolongedOutageStopsAtTwoMinuteDeadlineAndKeepsPartial() {
        var fakeNow = 0L
        var attempts = 0
        val res = ResumableDownloads.downloadWithRetry(
            progressBytes = { 14_000_000L },
            sleep = { ms -> fakeNow += ms },
            nowMs = { fakeNow },
        ) {
            attempts++
            AgentResponse.Retryable(0, "download I/O: Failed to connect")
        }
        assertTrue("expected Retryable failure, got $res", res is AgentResponse.Retryable)
        assertTrue("deadline should be ~2 minutes (was ${fakeNow}ms)", fakeNow in 90_000L..120_000L)
        assertTrue("reason should state deadline stop: ${(res as AgentResponse.Retryable).reason}", res.reason.contains("deadline"))
    }

    @Test fun rejectedWipeSendsImmediateHeartbeatAndFlagsFollowUp() {
        val api = FakeApi().apply {
            claimResponses.add(AgentResponse.Success(listOf(AgentCommand("w-rej", "wipe", emptyMap(), null))))
        }
        val executor = object : CommandExecutor {
            override fun execute(action: CommandAction): ExecutionResult = ExecutionResult.Failed("wipe rejected by the device: SecurityException")
            override fun wipeBlockedReason(): String? = null
        }
        val engine = SyncEngine(
            api = api,
            executor = executor,
            ledger = AckLedger(),
            session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            retrier = Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { 10_000L },
            wipeIntentStore = object : WipeIntentStore {
                var current: WipeIntent? = null
                override fun load(): WipeIntent? = current
                override fun save(intent: WipeIntent): Boolean { current = intent; return true }
                override fun clear(): Boolean { current = null; return true }
            },
        )
        val report = engine.sync(facts)
        assertEquals(SyncOutcome.SYNCED, report.outcome)
        assertEquals(2, api.heartbeatCalls)
        assertTrue("must flag follow-up heartbeat past server wipeContactMargin", report.wipeRejectedAfterAck)
    }

    @Test fun fileHashMismatchSaysFileNotApk() {
        val transport = object : HttpTransport {
            override fun execute(request: HttpRequest): HttpResponse = HttpResponse(200, "")
            override fun download(request: HttpRequest, dest: File, maxBytes: Long): Long {
                dest.writeBytes("bad-bytes".toByteArray())
                return 9L
            }
        }
        val api = HttpAgentApi(transport, "https://mdm.example", "1.0")
        val dest = File(tmp.root, "harga.txt")
        val res = api.downloadApk("tok", "/v1/agent/files/$sha", dest, sha, 9L)
        assertTrue(res is AgentResponse.Rejected)
        val reason = (res as AgentResponse.Rejected).reason
        assertEquals("file hash mismatch", reason)
        assertFalse(reason.contains("apk", ignoreCase = true))
    }
}
