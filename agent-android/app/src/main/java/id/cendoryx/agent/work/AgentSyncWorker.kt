package id.cendoryx.agent.work

import android.content.Context
import android.util.Log
import androidx.work.Worker
import androidx.work.WorkerParameters
import id.cendoryx.agent.sync.AgentSync

/**
 * One heartbeat + command pass. Returns `retry` only for one-shot work (enroll/sync-now);
 * periodic work retries on its own schedule, and a retry there would just shorten the period.
 * A rejected credential is never retried: [AgentSync] returns REENROLL_REQUIRED and the pass
 * ends without touching the network again (ADR 0035).
 */
class AgentSyncWorker(context: Context, params: WorkerParameters) : Worker(context, params) {
    override fun doWork(): Result {
        val run = try {
            AgentSync.runOnce(applicationContext)
        } catch (t: Throwable) {
            Log.w(TAG, "sync pass crashed: " + (t.message ?: t.javaClass.simpleName))
            return resultForFailure()
        }
        return if (run.kind == AgentSync.RunKind.RETRY_LATER) resultForFailure() else Result.success()
    }

    private fun resultForFailure(): Result =
        if (inputData.getBoolean(KEY_RETRY_ON_FAILURE, false)) Result.retry() else Result.success()

    companion object {
        const val KEY_RETRY_ON_FAILURE = "retry_on_failure"
        private const val TAG = "CendoryxSyncWorker"
    }
}
