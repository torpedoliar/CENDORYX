package id.cendoryx.agent.sync

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AgentResponse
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
}
