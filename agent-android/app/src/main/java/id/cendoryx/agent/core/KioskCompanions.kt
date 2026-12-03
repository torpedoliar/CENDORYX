package id.cendoryx.agent.core

/**
 * Curated, least-privilege companion allowlist for Lock Task mode (Kiosk Stage 2).
 *
 * Companion packages are ONLY added to `dpm.setLockTaskPackages(...)` so runtime
 * permission prompts or system pickers (e.g. MediaProvider / DocumentsUI) are not
 * blocked while pinned. They are NEVER rendered as tiles in KioskLauncherActivity.
 */
object KioskCompanions {
    const val MAX_COMPANIONS = 8

    val HARD_DENYLIST: Set<String> = setOf(
        "com.android.settings",
        "com.android.vending",
        "com.android.gms",
        "com.android.systemui",
    )

    private val BASE_COMPANIONS = listOf(
        "com.google.android.permissioncontroller",
        "com.android.permissioncontroller",
    )

    private val CATEGORY_COMPANIONS: Map<String, List<String>> = mapOf(
        KioskCategory.CAMERA to listOf(
            "com.google.android.providers.media.module",
            "com.android.providers.media.module",
        ),
        KioskCategory.GALLERY to listOf(
            "com.google.android.providers.media.module",
            "com.android.providers.media.module",
            "com.google.android.documentsui",
            "com.android.documentsui",
        ),
        KioskCategory.BROWSER to listOf(
            "com.google.android.documentsui",
            "com.android.documentsui",
            "com.google.android.providers.media.module",
            "com.android.providers.media.module",
            "com.android.providers.downloads.ui",
        ),
        KioskCategory.FILES to listOf(
            "com.google.android.documentsui",
            "com.android.documentsui",
        ),
    )

    fun forCategories(
        activeCategories: Set<String>,
        installedPackages: Set<String>,
        blockedPackages: Set<String>,
        excludePackages: Set<String> = emptySet(),
    ): List<String> {
        val candidates = LinkedHashSet<String>()
        candidates.addAll(BASE_COMPANIONS)
        for (cat in KioskCategory.ALL) {
            if (cat in activeCategories) {
                CATEGORY_COMPANIONS[cat]?.let { candidates.addAll(it) }
            }
        }
        val out = ArrayList<String>(minOf(candidates.size, MAX_COMPANIONS))
        for (pkg in candidates) {
            if (pkg in HARD_DENYLIST) continue
            if (pkg in blockedPackages) continue
            if (pkg in excludePackages) continue
            if (pkg !in installedPackages) continue
            out.add(pkg)
            if (out.size >= MAX_COMPANIONS) break
        }
        return out
    }
}
