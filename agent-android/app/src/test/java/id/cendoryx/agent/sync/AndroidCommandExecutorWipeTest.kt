package id.cendoryx.agent.sync

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import androidx.work.WorkInfo
import androidx.work.WorkManager
import androidx.work.testing.WorkManagerTestInitHelper
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler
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
class AndroidCommandExecutorWipeTest {
    private fun appAsDeviceOwner(): Application {
        val app = RuntimeEnvironment.getApplication()
        val dpm = app.getSystemService(DevicePolicyManager::class.java)
        shadowOf(dpm).setDeviceOwner(ComponentName(app, CendoryxAdminReceiver::class.java))
        return app
    }

    @Test fun wipeReturningWithoutExceptionReportsSucceededWithoutWaiting() {
        val app = appAsDeviceOwner()
        var resetCalled = false
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { resetCalled = true },
        )

        val t0 = System.nanoTime()
        val result = executor.execute(CommandAction.Wipe)
        val elapsedMs = java.util.concurrent.TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0)

        assertTrue("factoryReset must be invoked", resetCalled)
        assertEquals(ExecutionResult.Succeeded, result)
        assertTrue("wipe must not sleep waiting for reset (took ${elapsedMs}ms)", elapsedMs < 1_000L)
    }

    // 7-40: wipeData can return normally and still be refused inside system_server.
    @Test fun aLaterSyncIsStoredBeforeTheResetIsAsked() {
        val app = appAsDeviceOwner()
        WorkManagerTestInitHelper.initializeTestWorkManager(app)
        fun followUps() = WorkManager.getInstance(app).getWorkInfosForUniqueWork(AgentScheduler.WIPE_REPORT_WORK).get()
        var atReset = emptyList<WorkInfo>()
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { atReset = followUps() },
        )

        assertEquals(ExecutionResult.Succeeded, executor.execute(CommandAction.Wipe))

        assertEquals(listOf(WorkInfo.State.ENQUEUED), atReset.map { it.state })
        assertEquals(90_000L, atReset.single().initialDelayMillis)
        assertEquals(listOf(WorkInfo.State.ENQUEUED), followUps().map { it.state })
    }

    @Test fun wipeInterruptedExceptionIsNotReportedAsFailed() {
        val app = appAsDeviceOwner()
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { throw InterruptedException("process dying") },
        )

        val result = executor.execute(CommandAction.Wipe)

        assertEquals(ExecutionResult.Succeeded, result)
        assertTrue("interrupt flag must be restored", Thread.interrupted())
    }

    @Test fun wipeThrowingRuntimeExceptionReportsFailed() {
        val app = appAsDeviceOwner()
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { throw SecurityException("denied") },
        )

        val result = executor.execute(CommandAction.Wipe)

        assertEquals(ExecutionResult.Failed("wipe rejected by the device: SecurityException"), result)
    }
}
