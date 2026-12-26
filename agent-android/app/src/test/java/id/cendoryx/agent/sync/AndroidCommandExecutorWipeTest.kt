package id.cendoryx.agent.sync

import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.store.AgentStore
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

    @Test fun wipeReturningWithoutResetReportsFailed() {
        val app = appAsDeviceOwner()
        var sleptMs = -1L
        var resetCalled = false
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { resetCalled = true },
            wipeReturnWaitMs = 5_000L,
            sleep = { sleptMs = it },
        )

        val result = executor.execute(CommandAction.Wipe)

        assertTrue("factoryReset must be invoked", resetCalled)
        assertEquals(5_000L, sleptMs)
        assertTrue("returning without reset must report Failed, got $result", result is ExecutionResult.Failed)
        assertEquals("wipe did not reset the device", (result as ExecutionResult.Failed).reason)
    }

    @Test fun wipeThrowingExceptionReportsFailed() {
        val app = appAsDeviceOwner()
        val executor = AndroidCommandExecutor(
            context = app,
            store = AgentStore(app),
            resetRunner = { throw SecurityException("denied") },
            wipeReturnWaitMs = 5_000L,
            sleep = {},
        )

        val result = executor.execute(CommandAction.Wipe)

        assertEquals(ExecutionResult.Failed("wipe rejected by the device: SecurityException"), result)
    }
}
