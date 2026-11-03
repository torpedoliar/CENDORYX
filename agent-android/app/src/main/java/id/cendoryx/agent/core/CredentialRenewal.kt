package id.cendoryx.agent.core

/**
 * When to replace the client certificate (ADR 0032 §3: renew at 2/3 of life). A 30-day
 * certificate therefore renews around day 20, which leaves ten days of slack for devices
 * that are offline for long stretches. Pure so the boundary is asserted on the JVM.
 */
object CredentialRenewal {
    /** Renew once fewer than this many milliseconds remain. */
    const val RENEW_WINDOW_MS = 10L * 24 * 60 * 60 * 1000

    fun needsRenewal(expiresAtEpochMs: Long?, nowEpochMs: Long): Boolean {
        if (expiresAtEpochMs == null || expiresAtEpochMs <= 0L) return false
        return expiresAtEpochMs - nowEpochMs <= RENEW_WINDOW_MS
    }
}