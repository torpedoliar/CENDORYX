package id.cendoryx.agent.sync

import android.content.Context
import id.cendoryx.agent.core.InstalledApp

/**
 * Reads the installed packages for the inventory report. Reads only package metadata —
 * names, versions, system flag, label, launchability, and category intent handlers — never app data.
 */
object InstalledApps {
    private const val MAX = 500

    fun collect(context: Context): List<InstalledApp> =
        KioskCategoryMatcher.collect(context, MAX)
}
