package id.cendoryx.agent.work

import android.content.Context
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.Operation
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.workDataOf
import java.util.concurrent.TimeUnit

/**
 * WorkManager is the only scheduler the agent uses: it survives process death and reboot, it
 * is Doze-friendly (the platform batches it), and 15 minutes is its minimum period — which is
 * exactly the heartbeat cadence ADR 0031/0034 ask for (a foreground service would be killed or
 * throttled and would need a permanent notification).
 */
object AgentScheduler {
    const val PERIODIC_WORK = "cendoryx-agent-periodic"
    const val ONE_SHOT_WORK = "cendoryx-agent-one-shot"
    // Delayed follow-ups have their own names so syncNow's REPLACE cannot cancel them.
    const val RETRY_WORK = "cendoryx-agent-retry"
    const val WIPE_REPORT_WORK = "cendoryx-agent-wipe-report"
    const val PERIOD_MINUTES = 15L
    private const val RETRY_BACKOFF_SECONDS = 30L

    fun schedulePeriodic(context: Context) {
        val request = PeriodicWorkRequestBuilder<AgentSyncWorker>(PERIOD_MINUTES, TimeUnit.MINUTES)
            .setConstraints(networkOnly())
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, RETRY_BACKOFF_SECONDS, TimeUnit.SECONDS)
            .build()
        WorkManager.getInstance(context)
            .enqueueUniquePeriodicWork(PERIODIC_WORK, ExistingPeriodicWorkPolicy.KEEP, request)
    }

    /** One pass now: after provisioning, after boot, or when the operator taps "sync". */
    fun syncNow(context: Context, retryOnFailure: Boolean = true) {
        val request = OneTimeWorkRequestBuilder<AgentSyncWorker>()
            .setConstraints(networkOnly())
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, RETRY_BACKOFF_SECONDS, TimeUnit.SECONDS)
            .setInputData(workDataOf(AgentSyncWorker.KEY_RETRY_ON_FAILURE to retryOnFailure))
            .build()
        WorkManager.getInstance(context).enqueueUniqueWork(ONE_SHOT_WORK, ExistingWorkPolicy.REPLACE, request)
    }

    /** Schedules a retry sync pass after [delayMs] (used by Kiosk Stage 3 prerequisite backoff). */
    fun scheduleRetryAfter(context: Context, delayMs: Long, name: String = RETRY_WORK): Operation {
        val safeDelayMs = delayMs.coerceAtLeast(1_000L)
        val request = OneTimeWorkRequestBuilder<AgentSyncWorker>()
            .setInitialDelay(safeDelayMs, TimeUnit.MILLISECONDS)
            .setConstraints(networkOnly())
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, RETRY_BACKOFF_SECONDS, TimeUnit.SECONDS)
            .setInputData(workDataOf(AgentSyncWorker.KEY_RETRY_ON_FAILURE to true))
            .build()
        return WorkManager.getInstance(context).enqueueUniqueWork(name, ExistingWorkPolicy.REPLACE, request)
    }

    fun cancelAll(context: Context) {
        WorkManager.getInstance(context).cancelUniqueWork(PERIODIC_WORK)
        WorkManager.getInstance(context).cancelUniqueWork(ONE_SHOT_WORK)
        WorkManager.getInstance(context).cancelUniqueWork(RETRY_WORK)
        WorkManager.getInstance(context).cancelUniqueWork(WIPE_REPORT_WORK)
    }

    private fun networkOnly(): Constraints = Constraints.Builder()
        .setRequiredNetworkType(NetworkType.CONNECTED)
        .build()
}
