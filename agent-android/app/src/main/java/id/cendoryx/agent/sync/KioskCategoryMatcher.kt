package id.cendoryx.agent.sync

import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.AlarmClock
import android.provider.MediaStore
import id.cendoryx.agent.core.InstalledApp
import id.cendoryx.agent.core.KioskCategory

/**
 * Single source of truth for Android 7-category intent detection, default handler
 * resolution, and launchability checks shared across inventory reporting and kiosk apply/UI.
 */
object KioskCategoryMatcher {
    const val MAX_PACKAGES = 500
    private const val MAX_LABEL_LEN = 200

    private data class CategorySpec(
        val queryIntents: List<Intent>,
        val defaultIntents: List<Intent>,
    )

    fun collect(context: Context, maxPackages: Int = MAX_PACKAGES): List<InstalledApp> {
        val pm = context.packageManager
        val packages = try {
            @Suppress("DEPRECATION")
            pm.getInstalledPackages(0)
        } catch (_: Exception) {
            return emptyList()
        }
        if (maxPackages <= 0 || packages.isEmpty()) return emptyList()

        // Sort deterministically (launchable apps first, then packageName) BEFORE capping at
        // maxPackages so inventory upload and on-device KioskResolver see the exact same slice.
        val selected = packages
            .map { info -> info to isLaunchable(pm, info.packageName) }
            .sortedWith(
                compareByDescending<Pair<android.content.pm.PackageInfo, Boolean>> { it.second }
                    .thenBy { it.first.packageName },
            )
            .take(maxPackages)
            .sortedBy { it.first.packageName }

        val selfPackage = context.packageName
        val specs = categorySpecs()
        val candidatesByCat = LinkedHashMap<String, Set<String>>(specs.size)
        val defaultsByCat = LinkedHashMap<String, String?>(specs.size)
        for ((cat, spec) in specs) {
            candidatesByCat[cat] = queryPackages(pm, spec.queryIntents, selfPackage)
            defaultsByCat[cat] = resolveDefault(pm, spec.defaultIntents, selfPackage)
        }

        val out = ArrayList<InstalledApp>(selected.size)
        for ((info, launchable) in selected) {
            val versionCode = @Suppress("DEPRECATION") info.versionCode.toLong()
            val label = try {
                info.applicationInfo?.loadLabel(pm)?.toString()?.trim()?.take(MAX_LABEL_LEN) ?: ""
            } catch (_: Exception) {
                ""
            }
            val cats = if (launchable) {
                KioskCategory.ALL.filter { cat ->
                    candidatesByCat[cat]?.contains(info.packageName) == true ||
                        defaultsByCat[cat] == info.packageName
                }
            } else {
                emptyList()
            }
            val defCats = if (launchable) {
                KioskCategory.ALL.filter { cat -> defaultsByCat[cat] == info.packageName }
            } else {
                emptyList()
            }
            out.add(
                InstalledApp(
                    packageName = info.packageName,
                    versionName = info.versionName ?: "",
                    versionCode = versionCode,
                    system = (info.applicationInfo?.flags ?: 0) and ApplicationInfo.FLAG_SYSTEM != 0,
                    label = label,
                    launchable = launchable,
                    categories = cats,
                    defaultCategories = defCats,
                ),
            )
        }
        return out
    }

    fun isLaunchable(pm: PackageManager, packageName: String): Boolean = try {
        pm.getLaunchIntentForPackage(packageName) != null
    } catch (_: Exception) {
        false
    }

    private fun categorySpecs(): Map<String, CategorySpec> = linkedMapOf(
        KioskCategory.CAMERA to CategorySpec(
            queryIntents = listOf(
                Intent(MediaStore.ACTION_IMAGE_CAPTURE),
                Intent(MediaStore.INTENT_ACTION_STILL_IMAGE_CAMERA),
            ),
            defaultIntents = listOf(
                Intent(MediaStore.ACTION_IMAGE_CAPTURE),
                Intent(MediaStore.INTENT_ACTION_STILL_IMAGE_CAMERA),
            ),
        ),
        KioskCategory.GALLERY to CategorySpec(
            queryIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_APP_GALLERY),
                Intent(Intent.ACTION_VIEW).setType("image/*"),
            ),
            defaultIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_APP_GALLERY),
                Intent(Intent.ACTION_VIEW).setType("image/*"),
            ),
        ),
        KioskCategory.NOTES to CategorySpec(
            queryIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_NOTES"),
                Intent("android.intent.action.CREATE_NOTE"),
                Intent("com.google.android.gms.actions.CREATE_NOTE"),
            ),
            defaultIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_NOTES"),
                Intent("android.intent.action.CREATE_NOTE"),
                Intent("com.google.android.gms.actions.CREATE_NOTE"),
            ),
        ),
        KioskCategory.CALCULATOR to CategorySpec(
            queryIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_APP_CALCULATOR),
            ),
            defaultIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_APP_CALCULATOR),
            ),
        ),
        KioskCategory.CLOCK to CategorySpec(
            queryIntents = listOf(
                Intent(AlarmClock.ACTION_SHOW_ALARMS),
                Intent(AlarmClock.ACTION_SET_ALARM),
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_CLOCK"),
            ),
            defaultIntents = listOf(
                Intent(AlarmClock.ACTION_SHOW_ALARMS),
                Intent(AlarmClock.ACTION_SET_ALARM),
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_CLOCK"),
            ),
        ),
        KioskCategory.BROWSER to CategorySpec(
            queryIntents = listOf(
                Intent(Intent.ACTION_VIEW, Uri.parse("https://example.com")).addCategory(Intent.CATEGORY_BROWSABLE),
                Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_APP_BROWSER),
            ),
            defaultIntents = listOf(
                Intent(Intent.ACTION_VIEW, Uri.parse("https://example.com")).addCategory(Intent.CATEGORY_BROWSABLE),
            ),
        ),
        KioskCategory.FILES to CategorySpec(
            queryIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_FILES"),
                Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"),
                Intent("android.intent.action.VIEW_DOWNLOADS"),
            ),
            defaultIntents = listOf(
                Intent(Intent.ACTION_MAIN).addCategory("android.intent.category.APP_FILES"),
                Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"),
                Intent("android.intent.action.VIEW_DOWNLOADS"),
            ),
        ),
    )

    private fun queryPackages(pm: PackageManager, intents: List<Intent>, selfPackage: String): Set<String> {
        val pkgs = LinkedHashSet<String>()
        for (intent in intents) {
            val resolved = try {
                @Suppress("DEPRECATION")
                pm.queryIntentActivities(intent, 0)
            } catch (_: Exception) {
                emptyList()
            }
            for (info in resolved) {
                val pkg = info.activityInfo?.packageName ?: continue
                if (pkg != "android" && pkg != selfPackage) {
                    pkgs.add(pkg)
                }
            }
        }
        return pkgs
    }

    private fun resolveDefault(pm: PackageManager, intents: List<Intent>, selfPackage: String): String? {
        for (intent in intents) {
            val info = try {
                @Suppress("DEPRECATION")
                pm.resolveActivity(intent, PackageManager.MATCH_DEFAULT_ONLY)
            } catch (_: Exception) {
                null
            } ?: continue
            val pkg = info.activityInfo?.packageName ?: continue
            if (pkg != "android" && pkg != selfPackage) {
                return pkg
            }
        }
        return null
    }
}
