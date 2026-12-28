package id.cendoryx.agent.core

import java.io.IOException
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** The background lane against process death, a second sync, expiry and I/O errors. */
class CommandLaneRestartTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", expiresAtEpochMs = null)
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_000L, agentVersion = "0.5.0")
    private val executed = CopyOnWriteArrayList<String>()
    private val uncaught = CopyOnWriteArrayList<Throwable>()
    private val lives = mutableListOf<Life>()
    private var nowMs = 10_000L

    @After fun stop() = lives.forEach { it.die() }

    private data class Saved(
        val seen: Map<String, AckOutcome> = emptyMap(),
        val started: Set<String> = emptySet(),
        val pending: Set<String> = emptySet(),
        val selfUpdates: Map<String, Long> = emptyMap(),
    )

    /** What survives a process death: only what onLedgerChanged persisted. */
    @Volatile private var disk = Saved()

    private class FakeApi : AgentApi {
        val claims = ArrayDeque<List<AgentCommand>>()
        val acked = CopyOnWriteArrayList<Pair<String, String>>()
        override fun enroll(token: String, facts: DeviceFacts): AgentResponse<EnrollmentGrant> = AgentResponse.Rejected(500, "unused")
        override fun heartbeat(credential: String, facts: HeartbeatFacts) =
            AgentResponse.Success(AgentWire.HeartbeatReply(deviceMode = null))
        override fun fetchPolicy(credential: String) = AgentResponse.Success<PublishedAgentPolicy?>(null)
        override fun claimCommands(credential: String, limit: Int): AgentResponse<List<AgentCommand>> =
            AgentResponse.Success(claims.removeFirstOrNull() ?: emptyList())
        override fun ack(credential: String, commandId: String, ack: AckOutcome): AgentResponse<AckReceipt> {
            acked += commandId to ack.result
            return AgentResponse.Success(AckReceipt(commandId, "dev-1", ack.result))
        }
    }

    private inner class Life(run: (CommandAction) -> ExecutionResult) {
        @Volatile private var dead = false
        val api = FakeApi()
        private val pool = Executors.newSingleThreadExecutor { r ->
            Thread(r).apply { setUncaughtExceptionHandler { _, e -> uncaught += e } }
        }
        val lane = BackgroundCommandLane(executor = pool)
        private val ledger = AckLedger(256, disk.seen, disk.started, disk.pending, disk.selfUpdates)
        private val engine = SyncEngine(
            api = api,
            executor = object : CommandExecutor {
                override fun execute(action: CommandAction) = run(action)
                override fun wipeBlockedReason(): String? = null
            },
            ledger = ledger,
            session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), {}),
            retrier = Retrier(BackoffPolicy(baseMs = 10, maxMs = 100, maxAttempts = 1), random = { 1.0 }, sleep = {}),
            now = { nowMs },
            onLedgerChanged = {
                if (!dead) {
                    disk = Saved(ledger.snapshot(), ledger.startedSnapshot(), ledger.pendingAckIdsSnapshot(), ledger.pendingSelfUpdatesSnapshot())
                }
                true
            },
            selfPackageName = "id.cendoryx.agent",
            installedVersionCode = { 1L },
            commandLane = lane,
        )

        init { lives += this }

        fun sync(vararg claimed: AgentCommand) {
            api.claims.add(claimed.toList())
            assertEquals(SyncOutcome.SYNCED, engine.sync(facts).outcome)
        }

        fun drainLane() { pool.submit {}.get(5, TimeUnit.SECONDS) }

        fun die() {
            dead = true
            pool.shutdownNow()
        }
    }

    private fun name(action: CommandAction) = when (action) {
        is CommandAction.InstallApp -> "install"
        is CommandAction.ClearAppData -> "clear"
        CommandAction.Reboot -> "reboot"
        else -> "other"
    }

    private fun succeed(action: CommandAction): ExecutionResult {
        executed += name(action)
        return ExecutionResult.Succeeded
    }

    private fun install(id: String = "dl", pkg: String = "com.example.big") = AgentCommand(
        id, "install_app",
        mapOf(
            "release_id" to "11111111-1111-4111-8111-111111111111",
            "package" to pkg,
            "version_code" to 2L,
            "sha256" to "e".repeat(64),
            "size_bytes" to 10_000L,
            "url" to "/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk",
        ),
        null,
    )

    private fun clear(expiresAt: Long? = null) =
        AgentCommand("clr", "clear_app_data", mapOf("package" to "com.example.big"), expiresAt)

    private val reboot = AgentCommand("rb", "reboot", emptyMap(), null)

    @Test fun deathMidDownloadFailsTheInstallAndStillRunsTheQueuedReboot() {
        val started = CountDownLatch(1)
        val first = Life { action ->
            executed += name(action)
            started.countDown()
            CountDownLatch(1).await()
            ExecutionResult.Succeeded
        }
        first.sync(install(), reboot)
        assertTrue(started.await(2, TimeUnit.SECONDS))
        first.die()

        val second = Life(::succeed)
        second.sync(install(), reboot)
        second.drainLane()

        assertEquals("install must not be repeated; the never-started reboot runs once", listOf("install", "reboot"), executed.toList())
        assertTrue(second.api.acked.toString(), ("dl" to AckOutcome.FAILED) in second.api.acked)
        assertTrue(second.api.acked.toString(), ("rb" to AckOutcome.SUCCEEDED) in second.api.acked)
    }

    @Test fun clearAppDataFinishedButNotAckedIsNotRepeatedAfterDeath() {
        val first = Life(::succeed)
        first.sync(install(), clear())
        first.drainLane()
        first.die()

        val second = Life(::succeed)
        second.sync(install(), clear())
        second.drainLane()

        assertEquals(listOf("install", "clear"), executed.toList())
        assertEquals(listOf("dl" to AckOutcome.SUCCEEDED, "clr" to AckOutcome.SUCCEEDED), second.api.acked.distinct())
    }

    @Test fun rebootBehindADownloadHappensOnce() {
        var first: Life? = null
        val rebooted = CountDownLatch(1)
        first = Life { action ->
            executed += name(action)
            if (action == CommandAction.Reboot) {
                first!!.die() // the device goes down inside the platform call
                rebooted.countDown()
            }
            ExecutionResult.Succeeded
        }
        first.sync(install(), reboot)
        assertTrue(rebooted.await(2, TimeUnit.SECONDS))

        val second = Life(::succeed)
        second.sync(install(), reboot)
        second.drainLane()

        assertEquals(listOf("install", "reboot"), executed.toList())
        assertEquals(setOf("dl" to AckOutcome.SUCCEEDED, "rb" to AckOutcome.SUCCEEDED), second.api.acked.toSet())
    }

    @Test fun secondSyncDoesNotAckASelfUpdateStillDownloading() {
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val life = Life {
            started.countDown()
            release.await(5, TimeUnit.SECONDS)
            ExecutionResult.Succeeded
        }
        val update = install("self", pkg = "id.cendoryx.agent")
        life.sync(update)
        assertTrue(started.await(2, TimeUnit.SECONDS))

        life.sync()
        life.sync(update)
        assertEquals(emptyList<Pair<String, String>>(), life.api.acked.toList())

        release.countDown()
        life.drainLane()
        life.sync()
        assertEquals(listOf("self" to AckOutcome.SUCCEEDED), life.api.acked.toList())
    }

    @Test fun expiryIsCheckedAgainWhenTheQueuedCommandReachesItsTurn() {
        val release = CountDownLatch(1)
        val life = Life { action ->
            if (action is CommandAction.InstallApp) release.await(5, TimeUnit.SECONDS)
            succeed(action)
        }
        life.sync(install(), clear(expiresAt = 20_000L))
        nowMs = 30_000L
        release.countDown()
        life.drainLane()

        assertEquals(listOf("install"), executed.toList())
    }

    @Test fun ioExceptionOnTheLaneIsAFailedAckNotACrash() {
        val life = Life { throw IOException("disk full") }
        life.sync(install())
        life.drainLane()
        life.lane.submitMaintenance { throw IOException("outbox write failed") }
        life.drainLane()
        life.sync()

        assertEquals(emptyList<Throwable>(), uncaught.toList())
        assertEquals(listOf("dl" to AckOutcome.FAILED), life.api.acked.toList())
    }
}
