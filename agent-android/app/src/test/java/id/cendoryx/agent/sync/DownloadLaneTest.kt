package id.cendoryx.agent.sync

import android.app.Application
import android.os.PowerManager
import androidx.work.WorkManager
import androidx.work.testing.WorkManagerTestInitHelper
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler
import id.cendoryx.agent.work.AgentSyncWorker
import java.io.IOException
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertSame
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowPowerManager

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class DownloadLaneTest {
    private val app: Application get() = RuntimeEnvironment.getApplication()

    @Before fun initWorkManager() = WorkManagerTestInitHelper.initializeTestWorkManager(app)

    @Test fun laneHoldsAWakeLockForTheTaskAndReleasesItEvenWhenItThrows() {
        val pool = Executors.newSingleThreadExecutor()
        val lane = AgentSync.newBackgroundLane(app, pool)
        val locks = mutableListOf<PowerManager.WakeLock>()
        val heldInside = mutableListOf<Boolean>()
        val task = {
            val lock = ShadowPowerManager.getLatestWakeLock()
            locks += lock
            heldInside += lock.isHeld
        }
        try {
            lane.enqueue("c1") { task() }
            lane.submitMaintenance {
                task()
                throw IOException("boom")
            }
            pool.submit {}.get(5, TimeUnit.SECONDS)
        } finally {
            pool.shutdownNow()
        }
        assertEquals(listOf(true, true), heldInside)
        locks.forEach { assertFalse("wake lock must be released", it.isHeld) }
    }

    @Test fun syncNowKeepsTheScheduledFollowUps() {
        AgentScheduler.scheduleRetryAfter(app, 65_000L)
        AgentScheduler.syncNow(app)

        val waiting = WorkManager.getInstance(app)
            .getWorkInfosByTag(AgentSyncWorker::class.java.name).get()
            .filterNot { it.state.isFinished }
        assertEquals("the delayed pass and the immediate one must both exist", 2, waiting.size)
    }

    @Test fun everyPassSharesOneAckLedger() {
        assertSame(AgentSync.sharedLedger(AgentStore(app)), AgentSync.sharedLedger(AgentStore(app)))
    }
}
