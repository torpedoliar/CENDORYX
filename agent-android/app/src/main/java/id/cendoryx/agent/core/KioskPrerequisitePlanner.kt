package id.cendoryx.agent.core

/**
 * Persisted retry and terminal-failure tracking per `(policyVersion, releaseId)` for Kiosk
 * Stage 3 prerequisites.
 */
data class PrereqAttemptRecord(
    val attempts: Int = 0,
    val lastAttemptEpochMs: Long = 0L,
    val permanentFailure: String? = null,
)

/**
 * Pure JVM planner for Kiosk Stage 3 prerequisites: maps unmet [KioskRule.items] against
 * `kiosk.prerequisites` and hydrated server [KioskPrerequisiteRelease] entries, distinguishing
 * eligible pending downloads (`WAITING`) from revoked, missing, or exhausted (`FAILED`).
 */
object KioskPrerequisitePlanner {
    const val MAX_ATTEMPTS = 3
    const val BACKOFF_AFTER_FIRST_MS = 5L * 60L * 1000L
    const val BACKOFF_AFTER_SECOND_MS = 15L * 60L * 1000L

    private val PROTECTED_PACKAGES = setOf("id.cendoryx.agent", "android", "com.android.systemui")

    sealed class Outcome {
        /** No unmet items exist; caller should rely on [KioskResolver.resolve]. */
        data object Satisfied : Outcome()

        /** Every unmet item has an eligible approved prerequisite release within the retry cap. */
        data class Waiting(
            val pending: List<KioskPrerequisiteRelease>,
            val reason: String,
        ) : Outcome()

        /** At least one unmet item is blocked, unmapped, revoked, or permanently failed. */
        data class Failed(
            val reason: String,
        ) : Outcome()
    }

    fun backoffMsForNextAttempt(attemptsSoFar: Int): Long = when (attemptsSoFar) {
        0 -> 0L
        1 -> BACKOFF_AFTER_FIRST_MS
        else -> BACKOFF_AFTER_SECOND_MS
    }

    fun isDueForRetry(record: PrereqAttemptRecord?, nowEpochMs: Long): Boolean {
        val current = record ?: return true
        if (current.permanentFailure != null) return false
        if (current.attempts >= MAX_ATTEMPTS) return false
        val requiredDelay = backoffMsForNextAttempt(current.attempts)
        if (requiredDelay <= 0L) return true
        return (nowEpochMs - current.lastAttemptEpochMs) >= requiredDelay
    }

    fun remainingBackoffMs(record: PrereqAttemptRecord?, nowEpochMs: Long): Long {
        val current = record ?: return 0L
        val requiredDelay = backoffMsForNextAttempt(current.attempts)
        if (requiredDelay <= 0L) return 0L
        val elapsed = nowEpochMs - current.lastAttemptEpochMs
        return (requiredDelay - elapsed).coerceAtLeast(0L)
    }

    fun plan(
        rule: KioskRule,
        blockedPackages: Set<String>,
        manufacturer: String,
        model: String,
        installedApps: List<InstalledApp>,
        agentPackage: String,
        hydratedPrerequisites: List<KioskPrerequisiteRelease>,
        attemptState: (releaseId: String) -> PrereqAttemptRecord?,
    ): Outcome {
        if (!rule.hasItems || rule.items.isEmpty()) {
            return Outcome.Satisfied
        }

        val appsByPkg = installedApps.associateBy { it.packageName }
        fun isSatisfiedApp(pkg: String): Boolean = appsByPkg[pkg]?.launchable == true

        val normMfr = manufacturer.trim().lowercase()
        val normModel = model.trim().lowercase()
        val overrides = HashMap<Triple<String, String, String>, String>(rule.modelOverrides.size)
        for (ov in rule.modelOverrides) {
            overrides[Triple(ov.manufacturer.trim().lowercase(), ov.model.trim().lowercase(), ov.category)] =
                ov.packageName
        }

        val hydratedByReleaseId = hydratedPrerequisites.associateBy { it.releaseId.lowercase() }
        val pendingReleases = LinkedHashMap<String, KioskPrerequisiteRelease>()

        for (item in rule.items) {
            when (item) {
                is KioskItem.Package -> {
                    val pkg = item.packageName
                    if (pkg == agentPackage) continue
                    if (pkg in blockedPackages) {
                        return Outcome.Failed("package $pkg is blocked")
                    }
                    if (isSatisfiedApp(pkg)) continue

                    val matched = findHydratedForPackage(rule, pkg, hydratedByReleaseId, hydratedPrerequisites)
                        ?: return Outcome.Failed("unresolved target $pkg")
                    when (val eval = checkCandidate(matched, blockedPackages, attemptState)) {
                        is CandidateCheck.Eligible -> pendingReleases[matched.releaseId] = matched
                        is CandidateCheck.Rejected -> return Outcome.Failed(eval.reason)
                    }
                }
                is KioskItem.Category -> {
                    val cat = item.category
                    val overridePkg = if (normMfr.isNotEmpty() && normModel.isNotEmpty()) {
                        overrides[Triple(normMfr, normModel, cat)]
                    } else null

                    if (overridePkg != null) {
                        if (overridePkg in blockedPackages) {
                            return Outcome.Failed("override $overridePkg for $cat is blocked")
                        }
                        if (isSatisfiedApp(overridePkg)) continue
                        val matched = findHydratedForOverride(rule, cat, overridePkg, hydratedByReleaseId, hydratedPrerequisites)
                            ?: return Outcome.Failed("unresolved override $overridePkg for $cat")
                        when (val eval = checkCandidate(matched, blockedPackages, attemptState)) {
                            is CandidateCheck.Eligible -> pendingReleases[matched.releaseId] = matched
                            is CandidateCheck.Rejected -> return Outcome.Failed(eval.reason)
                        }
                        continue
                    }

                    val hasDefault = installedApps.any { app ->
                        app.launchable &&
                            app.packageName != "android" &&
                            app.packageName != agentPackage &&
                            app.packageName !in blockedPackages &&
                            cat in app.defaultCategories
                    }
                    if (hasDefault) continue

                    val hasCategory = installedApps.any { app ->
                        app.launchable &&
                            app.packageName != "android" &&
                            app.packageName != agentPackage &&
                            app.packageName !in blockedPackages &&
                            cat in app.categories
                    }
                    if (hasCategory) continue

                    val blockedOnly = installedApps.any { app ->
                        app.launchable &&
                            app.packageName != "android" &&
                            app.packageName != agentPackage &&
                            app.packageName in blockedPackages &&
                            (cat in app.defaultCategories || cat in app.categories)
                    }
                    if (blockedOnly) {
                        return Outcome.Failed("category $cat is blocked by apps rule")
                    }

                    val matched = findHydratedForCategory(rule, cat, hydratedByReleaseId, hydratedPrerequisites)
                        ?: return Outcome.Failed("unresolved category: $cat")
                    when (val eval = checkCandidate(matched, blockedPackages, attemptState)) {
                        is CandidateCheck.Eligible -> pendingReleases[matched.releaseId] = matched
                        is CandidateCheck.Rejected -> return Outcome.Failed(eval.reason)
                    }
                }
            }
        }

        if (pendingReleases.isEmpty()) {
            return Outcome.Satisfied
        }
        val first = pendingReleases.values.first()
        val rec = attemptState(first.releaseId)
        val nextAttempt = ((rec?.attempts ?: 0) + 1).coerceAtMost(MAX_ATTEMPTS)
        val reason = "waiting_prereq: ${first.packageName} (attempt $nextAttempt/$MAX_ATTEMPTS)"
        return Outcome.Waiting(pendingReleases.values.toList(), reason)
    }

    private sealed class CandidateCheck {
        data object Eligible : CandidateCheck()
        data class Rejected(val reason: String) : CandidateCheck()
    }

    private fun checkCandidate(
        rel: KioskPrerequisiteRelease,
        blockedPackages: Set<String>,
        attemptState: (releaseId: String) -> PrereqAttemptRecord?,
    ): CandidateCheck {
        if (!rel.approved) {
            return CandidateCheck.Rejected("prereq_release_revoked: ${rel.packageName}")
        }
        if (rel.packageName in PROTECTED_PACKAGES || rel.packageName in blockedPackages) {
            return CandidateCheck.Rejected("prereq_install_failed: blocked package ${rel.packageName}")
        }
        val rec = attemptState(rel.releaseId)
        if (rec?.permanentFailure != null) {
            return CandidateCheck.Rejected("prereq_install_failed: ${rec.permanentFailure}")
        }
        if ((rec?.attempts ?: 0) >= MAX_ATTEMPTS) {
            return CandidateCheck.Rejected("prereq_install_failed: max attempts exceeded for ${rel.packageName}")
        }
        return CandidateCheck.Eligible
    }

    private fun findHydratedForPackage(
        rule: KioskRule,
        pkg: String,
        byId: Map<String, KioskPrerequisiteRelease>,
        all: List<KioskPrerequisiteRelease>,
    ): KioskPrerequisiteRelease? {
        val declared = rule.prerequisites.firstOrNull { it.forType == "package" && it.packageName == pkg }
        if (declared != null) {
            return byId[declared.releaseId.lowercase()]
        }
        return all.firstOrNull { it.forType == "package" && it.packageName == pkg }
    }

    private fun findHydratedForOverride(
        rule: KioskRule,
        cat: String,
        overridePkg: String,
        byId: Map<String, KioskPrerequisiteRelease>,
        all: List<KioskPrerequisiteRelease>,
    ): KioskPrerequisiteRelease? {
        val pkgDeclared = rule.prerequisites.firstOrNull { it.forType == "package" && it.packageName == overridePkg }
        if (pkgDeclared != null) {
            val hit = byId[pkgDeclared.releaseId.lowercase()]
            if (hit != null && hit.packageName == overridePkg) return hit
        }
        val catDeclared = rule.prerequisites.firstOrNull { it.forType == "category" && it.category == cat }
        if (catDeclared != null) {
            val hit = byId[catDeclared.releaseId.lowercase()]
            if (hit != null && hit.packageName == overridePkg) return hit
        }
        return all.firstOrNull { it.packageName == overridePkg }
    }

    private fun findHydratedForCategory(
        rule: KioskRule,
        cat: String,
        byId: Map<String, KioskPrerequisiteRelease>,
        all: List<KioskPrerequisiteRelease>,
    ): KioskPrerequisiteRelease? {
        val declared = rule.prerequisites.firstOrNull { it.forType == "category" && it.category == cat }
        if (declared != null) {
            return byId[declared.releaseId.lowercase()]
        }
        return all.firstOrNull { it.forType == "category" && it.category == cat }
    }
}
