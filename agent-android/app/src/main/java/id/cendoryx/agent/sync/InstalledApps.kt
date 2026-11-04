package id.cendoryx.agent.sync

import android.content.Context
import id.cendoryx.agent.core.InstalledApp

/**
 * Reads the installed packages for the inventory report. Reads only package metadata —
 * names, versions, system flag — never app data.
 */
object InstalledApps {
    private const val MAX = 500

    fun collect(context: Context): List<InstalledApp> {
        val pm = context.packageManager
        val packages = try {
            @Suppress("DEPRECATION")
            pm.getInstalledPackages(0)
        } catch (e: Exception) {
            return emptyList()
        }
        val out = ArrayList<InstalledApp>(minOf(packages.size, MAX))
        for (info in packages) {
            val versionCode = @Suppress("DEPRECATION") info.versionCode.toLong()
            out.add(
                InstalledApp(
                    packageName = info.packageName,
                    versionName = info.versionName ?: "",
                    versionCode = versionCode,
                    system = (info.applicationInfo?.flags ?: 0) and android.content.pm.ApplicationInfo.FLAG_SYSTEM != 0,
                ),
            )
            if (out.size >= MAX) break
        }
        return out.sortedBy { it.packageName }
    }
}
