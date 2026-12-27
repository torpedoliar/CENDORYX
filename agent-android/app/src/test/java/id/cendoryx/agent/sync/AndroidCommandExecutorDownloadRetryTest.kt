package id.cendoryx.agent.sync

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.AgentWire
import id.cendoryx.agent.core.ApkDownloader
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.ResumableDownloads
import id.cendoryx.agent.store.AgentStore
import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class AndroidCommandExecutorDownloadRetryTest {
    private val sha = "d".repeat(64)

    private fun appAsDeviceOwner(): Application {
        val app = RuntimeEnvironment.getApplication()
        val dpm = app.getSystemService(DevicePolicyManager::class.java)
        shadowOf(dpm).setDeviceOwner(ComponentName(app, CendoryxAdminReceiver::class.java))
        return app
    }

    private fun pushAction() = CommandAction.PushFile(
        name = "manual.pdf",
        sha256 = sha,
        sizeBytes = 100L,
        url = "/v1/agent/files/$sha",
    )

    private fun installAction() = CommandAction.InstallApp(
        releaseId = "rel-1",
        packageName = "com.example.missing",
        versionCode = 2L,
        sha256 = sha,
        sizeBytes = 100L,
        url = "/v1/agent/apps/rel-1/apk",
    )

    @Test fun retriesInterruptedDownloadTwiceAndSucceedsInOneCommand() {
        val app = appAsDeviceOwner()
        var attempts = 0
        var partialBytes = 0L
        val sleeps = mutableListOf<Long>()
        val downloader = ApkDownloader { _, dest ->
            attempts++
            when (attempts) {
                1 -> {
                    partialBytes = 30L
                    AgentResponse.Retryable(0, "download I/O: incomplete download (30/100)")
                }
                2 -> {
                    partialBytes = 75L
                    AgentResponse.Retryable(0, "download I/O: incomplete download (75/100)")
                }
                else -> {
                    dest.writeBytes(ByteArray(100))
                    partialBytes = 100L
                    AgentResponse.Success(Unit)
                }
            }
        }
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            apkDownloader = downloader,
            downloadProgressBytes = { partialBytes },
            downloadSleep = { sleeps += it },
        )

        val result = executor.execute(pushAction())
        assertEquals(3, attempts)
        assertEquals(2, sleeps.size)
        // Download passed all 3 attempts; only platform placement (or missing session) runs after.
        assertTrue(
            "expected download retry to succeed past download error, got $result",
            result !is ExecutionResult.Failed || !result.reason.startsWith("file download failed"),
        )
    }

    @Test fun stalledDownloadStopsAfterRetriesWithClearReason() {
        val app = appAsDeviceOwner()
        var attempts = 0
        val sleeps = mutableListOf<Long>()
        val downloader = ApkDownloader { _, _ ->
            attempts++
            AgentResponse.Retryable(0, "download I/O: connection reset")
        }
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            apkDownloader = downloader,
            downloadProgressBytes = { 10L },
            downloadSleep = { sleeps += it },
        )

        val result = executor.execute(pushAction())
        assertTrue("expected Failed, got $result", result is ExecutionResult.Failed)
        val reason = (result as ExecutionResult.Failed).reason
        assertTrue("reason should explain retry/no-progress stop: $reason", reason.contains("no progress"))
        assertEquals(1 + ResumableDownloads.DOWNLOAD_MAX_STALL_RETRIES, attempts)
        assertTrue("backoff must increase when stalled: $sleeps", sleeps.zipWithNext().all { (a, b) -> b >= a })
        assertTrue("total wait must stay bounded: $sleeps", sleeps.sum() <= ResumableDownloads.DOWNLOAD_MAX_TOTAL_WAIT_MS)
    }

    @Test fun permanentErrorsFailImmediatelyWithoutRetry() {
        val app = appAsDeviceOwner()
        val cases = listOf(
            AgentResponse.Unauthorized(401),
            AgentResponse.Rejected(403, "forbidden"),
            AgentResponse.Rejected(404, "not found"),
            AgentResponse.Rejected(0, "apk hash mismatch"),
            AgentResponse.Retryable(0, "download I/O: HTTP 404"),
            AgentResponse.Retryable(0, "download I/O: HTTP 403"),
            AgentResponse.Retryable(0, "download I/O: download exceeds the size bound"),
        )
        for (response in cases) {
            var attempts = 0
            val sleeps = mutableListOf<Long>()
            val executor = AndroidCommandExecutor(
                context = app,
                store = AgentStore(app),
                apkDownloader = ApkDownloader { _, _ ->
                    attempts++
                    response
                },
                downloadProgressBytes = { 0L },
                downloadSleep = { sleeps += it },
            )
            val result = executor.execute(installAction())
            assertTrue("expected Failed for $response, got $result", result is ExecutionResult.Failed)
            assertEquals("must not retry $response", 1, attempts)
            assertTrue("must not sleep for $response", sleeps.isEmpty())
        }
    }

    @Test fun downloadRequestUses30SecondReadTimeoutWithoutChangingDoorbell() {
        val dl = AgentWire.downloadApk("https://mdm.example", "tok", "/v1/agent/apps/1/apk", "CendoryxAgent/1.0")
        assertEquals(30_000, dl.readTimeoutOverrideMs)
        val signal = AgentWire.signal("https://mdm.example", "tok", null, holdSeconds = 270, userAgent = "CendoryxAgent/1.0")
        assertEquals(300_000, signal.readTimeoutOverrideMs)
    }

    @Test fun silentConnectionStopsAt45SecondDeadlineAndKeepsPartial() {
        val app = appAsDeviceOwner()
        val partialDir = File(app.filesDir, "download-partials").apply { mkdirs() }
        val partial = File(partialDir, "$sha.part").apply { writeBytes(ByteArray(12)) }
        var fakeNow = 0L
        var attempts = 0
        val sleeps = mutableListOf<Long>()
        val downloader = ApkDownloader { _, _ ->
            attempts++
            // Each stalled attempt hangs connect (15s) + read (30s) = 45s.
            fakeNow += 45_000L
            AgentResponse.Retryable(0, "download I/O: read timed out")
        }
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            apkDownloader = downloader,
            downloadProgressBytes = { partial.length() },
            downloadSleep = { ms ->
                sleeps += ms
                fakeNow += ms
            },
            downloadNowMs = { fakeNow },
        )

        val result = executor.execute(pushAction())
        assertTrue("expected Failed, got $result", result is ExecutionResult.Failed)
        // Attempt 1 fails at t=45s (sets deadline=90s); attempt 2 sleeps 1s (t=46s) and fails at t=91s >= 90s -> stop!
        assertEquals(2, attempts)
        assertTrue("total elapsed must stay <= 135s (was ${fakeNow}ms)", fakeNow <= 135_000L)
        assertTrue("partial must survive deadline stop for next delivery", partial.exists() && partial.length() == 12L)
    }

    @Test fun trickleDropsStopAt45SecondDeadlineSinceFirstFailureAndKeepPartial() {
        val app = appAsDeviceOwner()
        val partialDir = File(app.filesDir, "download-partials").apply { mkdirs() }
        val partial = File(partialDir, "$sha.part").apply { writeBytes(ByteArray(0)) }
        var fakeNow = 0L
        var attempts = 0
        val sleeps = mutableListOf<Long>()
        val downloader = ApkDownloader { _, _ ->
            attempts++
            // Advances 5 bytes every drop (resets stall counter!), stalling 20s each time.
            partial.appendBytes(ByteArray(5))
            fakeNow += 20_000L
            AgentResponse.Retryable(0, "download I/O: incomplete download")
        }
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            apkDownloader = downloader,
            downloadProgressBytes = { partial.length() },
            downloadSleep = { ms ->
                sleeps += ms
                fakeNow += ms
            },
            downloadNowMs = { fakeNow },
        )

        val result = executor.execute(pushAction())
        assertTrue("expected Failed, got $result", result is ExecutionResult.Failed)
        // Attempt 1 fails at t=20s (firstFailure=20s, deadline=65s)
        // Attempt 2: sleep 1s (21s), fails at t=41s
        // Attempt 3: sleep 1s (42s), fails at t=62s
        // Attempt 4: sleep 1s (63s < 65s), fails at t=83s >= 65s -> stop!
        assertEquals(4, attempts)
        assertTrue("expected retry deadline stop, got $result", (result as ExecutionResult.Failed).reason.contains("deadline"))
        assertTrue("total elapsed must stay <= 135s (was ${fakeNow}ms)", fakeNow <= 135_000L)
        assertTrue("partial must survive for next delivery", partial.exists() && partial.length() == 20L)
    }
}
