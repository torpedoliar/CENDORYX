package id.cendoryx.agent.core

/**
 * Deterministic kiosk resolution for universal categories, model overrides, manual packages,
 * and legacy allowlists (Kiosk Stage 2). Mirrors server `kiosk_preflight.go` 1:1.
 */
data class ResolvedKioskPlan(
    val decision: KioskDecision,
    val tilePackages: List<String> = emptyList(),
    val companionPackages: List<String> = emptyList(),
    val lockTaskPackages: List<String> = emptyList(),
    val isAgentSelfPin: Boolean = false,
    val autoLaunchPackage: String? = null,
)

/**
 * Persisted last-known-safe kiosk state used when a newer policy fails resolution so the
 * device stays safely locked in the prior known-good kiosk instead of dropping its hold.
 */
data class LastSafeKioskPlan(
    val mode: KioskMode,
    val tilePackages: List<String>,
    val companionPackages: List<String>,
    val lockTaskPackages: List<String>,
    val isAgentSelfPin: Boolean,
    val layout: KioskLayout? = null,
    val exitPin: KioskExitPin? = null,
    val autoLaunchPackage: String? = null,
) {
    fun toJson(): String {
        val obj = linkedMapOf<String, Any?>(
            "mode" to mode.name,
            "tile_packages" to tilePackages,
            "companion_packages" to companionPackages,
            "lock_task_packages" to lockTaskPackages,
            "is_agent_self_pin" to isAgentSelfPin,
            "auto_launch_package" to autoLaunchPackage,
        )
        layout?.let { lay ->
            obj["layout"] = linkedMapOf<String, Any?>(
                "mode" to lay.mode,
                "columns" to lay.columns,
                "tile" to lay.tile,
                "wallpaper" to lay.wallpaper,
                "header_title" to lay.headerTitle,
                "show_logo" to lay.showLogo,
                "strip" to linkedMapOf<String, Any?>(
                    "operator" to lay.strip.operator,
                    "battery" to lay.strip.battery,
                    "wifi" to lay.strip.wifi,
                    "clock" to lay.strip.clock,
                    "end_shift" to lay.strip.endShift,
                ),
            )
        }
        exitPin?.let { pin ->
            val enc = java.util.Base64.getEncoder()
            obj["exit_pin"] = linkedMapOf<String, Any?>(
                "salt" to enc.encodeToString(pin.salt),
                "hash" to enc.encodeToString(pin.hash),
                "iterations" to pin.iterations,
            )
        }
        return Json.encode(obj)
    }

    companion object {
        fun from(plan: ResolvedKioskPlan, rule: KioskRule): LastSafeKioskPlan = LastSafeKioskPlan(
            mode = plan.decision.mode,
            tilePackages = plan.tilePackages,
            companionPackages = plan.companionPackages,
            lockTaskPackages = plan.lockTaskPackages,
            isAgentSelfPin = plan.isAgentSelfPin,
            layout = rule.layout,
            exitPin = rule.exitPin,
            autoLaunchPackage = plan.autoLaunchPackage,
        )

        fun fromJson(raw: String?): LastSafeKioskPlan? {
            if (raw.isNullOrBlank()) return null
            return try {
                val obj = Json.parseObject(raw)
                val modeStr = obj["mode"] as? String ?: return null
                val mode = when (modeStr) {
                    KioskMode.LAUNCHER.name -> KioskMode.LAUNCHER
                    KioskMode.SELF_PIN.name -> KioskMode.SELF_PIN
                    else -> return null
                }
                val tiles = (obj["tile_packages"] as? List<*>)?.mapNotNull { it as? String } ?: emptyList()
                val companions = (obj["companion_packages"] as? List<*>)?.mapNotNull { it as? String } ?: emptyList()
                val lockTasks = (obj["lock_task_packages"] as? List<*>)?.mapNotNull { it as? String } ?: emptyList()
                val selfPin = obj["is_agent_self_pin"] as? Boolean ?: false
                val layout = parseLayout(obj["layout"])
                val exitPin = obj["exit_pin"]?.let { KioskExitPin.parse(it) }
                val autoLaunch = obj["auto_launch_package"] as? String
                LastSafeKioskPlan(mode, tiles, companions, lockTasks, selfPin, layout, exitPin, autoLaunch)
            } catch (_: Exception) {
                null
            }
        }

        private fun parseLayout(raw: Any?): KioskLayout? {
            val obj = raw as? Map<*, *> ?: return null
            val stripMap = obj["strip"] as? Map<*, *>
            val strip = if (stripMap != null) {
                KioskStripConfig(
                    operator = stripMap["operator"] as? Boolean ?: true,
                    battery = stripMap["battery"] as? Boolean ?: true,
                    wifi = stripMap["wifi"] as? Boolean ?: true,
                    clock = stripMap["clock"] as? Boolean ?: true,
                    endShift = stripMap["end_shift"] as? Boolean ?: true,
                )
            } else {
                KioskStripConfig()
            }
            val cols = (obj["columns"] as? Long)?.toInt() ?: (obj["columns"] as? Int)
            return KioskLayout(
                mode = (obj["mode"] as? String) ?: "multi",
                columns = cols,
                tile = obj["tile"] as? String,
                wallpaper = (obj["wallpaper"] as? String) ?: "paper",
                headerTitle = obj["header_title"] as? String,
                showLogo = obj["show_logo"] as? Boolean ?: true,
                strip = strip,
            )
        }
    }
}

object KioskResolver {
    private data class OverrideKey(val manufacturer: String, val model: String, val category: String)

    fun resolve(
        rule: KioskRule,
        blockedPackages: Set<String>,
        manufacturer: String,
        model: String,
        installedApps: List<InstalledApp>,
        agentPackage: String,
        installedPackages: Set<String> = installedApps.mapTo(HashSet()) { it.packageName },
    ): ResolvedKioskPlan {
        val appsByPkg = installedApps.associateBy { it.packageName }
        fun isLaunchable(pkg: String): Boolean = appsByPkg[pkg]?.launchable == true
        fun isInstalled(pkg: String): Boolean = pkg in installedPackages || pkg in appsByPkg

        if (!rule.hasItems) {
            return resolveLegacyAllowlist(rule.allowlist, blockedPackages, agentPackage, installedPackages, ::isLaunchable)
        }

        if (rule.items.isEmpty()) {
            return ResolvedKioskPlan(KioskDecision(KioskMode.NONE))
        }
        if (rule.layout?.mode == "single" && rule.items.size > 1) {
            return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "single mode allows at most 1 item"))
        }

        val overrides = HashMap<OverrideKey, String>(rule.modelOverrides.size)
        for (ov in rule.modelOverrides) {
            val key = OverrideKey(
                ov.manufacturer.trim().lowercase(),
                ov.model.trim().lowercase(),
                ov.category,
            )
            overrides[key] = ov.packageName
        }

        val normMfr = manufacturer.trim().lowercase()
        val normModel = model.trim().lowercase()
        val tileSet = LinkedHashSet<String>()
        val activeCategories = LinkedHashSet<String>()
        var hasAgentSelfPinItem = false

        for (item in rule.items) {
            when (item) {
                is KioskItem.Package -> {
                    val pkg = item.packageName
                    if (pkg == agentPackage) {
                        if (rule.items.size == 1) {
                            hasAgentSelfPinItem = true
                        }
                        continue
                    }
                    if (pkg in blockedPackages) {
                        return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "package $pkg is blocked"))
                    }
                    if (!isInstalled(pkg)) {
                        return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "target $pkg is not installed"))
                    }
                    if (!isLaunchable(pkg)) {
                        return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "target $pkg is not launchable"))
                    }
                    tileSet.add(pkg)
                }
                is KioskItem.Category -> {
                    val cat = item.category
                    activeCategories.add(cat)
                    val overridePkg = if (normMfr.isNotEmpty() && normModel.isNotEmpty()) {
                        overrides[OverrideKey(normMfr, normModel, cat)]
                    } else null

                    if (overridePkg != null) {
                        if (overridePkg in blockedPackages) {
                            return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "override $overridePkg for $cat is blocked"))
                        }
                        if (!isInstalled(overridePkg)) {
                            return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "override $overridePkg for $cat is not installed"))
                        }
                        if (!isLaunchable(overridePkg)) {
                            return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, "override $overridePkg for $cat is not launchable"))
                        }
                        tileSet.add(overridePkg)
                        continue
                    }

                    val defaultMatch = installedApps
                        .filter { app ->
                            app.launchable &&
                                app.packageName != "android" &&
                                app.packageName != agentPackage &&
                                app.packageName !in blockedPackages &&
                                cat in app.defaultCategories
                        }
                        .minByOrNull { it.packageName }

                    if (defaultMatch != null) {
                        tileSet.add(defaultMatch.packageName)
                        continue
                    }

                    val categoryMatch = installedApps
                        .filter { app ->
                            app.launchable &&
                                app.packageName != "android" &&
                                app.packageName != agentPackage &&
                                app.packageName !in blockedPackages &&
                                cat in app.categories
                        }
                        .sortedWith(compareByDescending<InstalledApp> { it.system }.thenBy { it.packageName })
                        .firstOrNull()

                    if (categoryMatch != null) {
                        tileSet.add(categoryMatch.packageName)
                        continue
                    }

                    val blockedOnly = installedApps.any { app ->
                        app.launchable &&
                            app.packageName != "android" &&
                            app.packageName != agentPackage &&
                            app.packageName in blockedPackages &&
                            (cat in app.defaultCategories || cat in app.categories)
                    }
                    val reason = if (blockedOnly) {
                        "category $cat is blocked by apps rule"
                    } else {
                        "unresolved category: $cat"
                    }
                    return ResolvedKioskPlan(KioskDecision(KioskMode.FAILED, reason))
                }
            }
        }

        val tiles = tileSet.toList()
        if (hasAgentSelfPinItem && tiles.isEmpty()) {
            val companions = KioskCompanions.forCategories(emptySet(), installedPackages, blockedPackages, setOf(agentPackage))
            return ResolvedKioskPlan(
                decision = KioskDecision(KioskMode.SELF_PIN),
                tilePackages = emptyList(),
                companionPackages = companions,
                lockTaskPackages = listOf(agentPackage) + companions,
                isAgentSelfPin = true,
            )
        }
        if (tiles.isEmpty()) {
            return ResolvedKioskPlan(KioskDecision(KioskMode.NONE))
        }

        val singleMode = rule.layout?.mode == "single" && tiles.size == 1
        val companions = KioskCompanions.forCategories(
            activeCategories = activeCategories,
            installedPackages = installedPackages,
            blockedPackages = blockedPackages,
            excludePackages = tileSet + agentPackage,
        )
        return if (singleMode) {
            ResolvedKioskPlan(
                decision = KioskDecision(KioskMode.LAUNCHER),
                tilePackages = tiles,
                companionPackages = companions,
                lockTaskPackages = listOf(agentPackage) + tiles + companions,
                isAgentSelfPin = false,
                autoLaunchPackage = tiles.first(),
            )
        } else {
            ResolvedKioskPlan(
                decision = KioskDecision(KioskMode.LAUNCHER),
                tilePackages = tiles,
                companionPackages = companions,
                lockTaskPackages = listOf(agentPackage) + tiles + companions,
                isAgentSelfPin = false,
            )
        }
    }

    private fun resolveLegacyAllowlist(
        allowlist: List<String>,
        blockedPackages: Set<String>,
        agentPackage: String,
        installedPackages: Set<String>,
        isLaunchable: (String) -> Boolean,
    ): ResolvedKioskPlan {
        val distinct = allowlist.distinct()
        val decision = KioskPlan.forAllowlist(distinct, agentPackage, isLaunchable)
        if (decision.mode == KioskMode.NONE || decision.mode == KioskMode.FAILED) {
            return ResolvedKioskPlan(decision)
        }
        val selfPinAgent = decision.mode == KioskMode.SELF_PIN && distinct.singleOrNull() == agentPackage
        val tiles = if (selfPinAgent) emptyList() else distinct.filter { it != agentPackage }
        val companions = KioskCompanions.forCategories(
            activeCategories = emptySet(),
            installedPackages = installedPackages,
            blockedPackages = blockedPackages,
            excludePackages = distinct.toSet() + agentPackage,
        )
        val lockTask = if (decision.mode == KioskMode.LAUNCHER) {
            listOf(agentPackage) + tiles + companions
        } else {
            distinct + companions
        }
        val autoLaunch = if (decision.mode == KioskMode.LAUNCHER && distinct.size == 1) tiles.singleOrNull() else null
        return ResolvedKioskPlan(
            decision = decision,
            tilePackages = tiles,
            companionPackages = companions,
            lockTaskPackages = lockTask,
            isAgentSelfPin = selfPinAgent,
            autoLaunchPackage = autoLaunch,
        )
    }
}
