package id.cendoryx.agent.core

/**
 * The policy rules this agent can actually enforce as Device Owner (ADR 0041). Parsing is
 * pure Kotlin so every shape decision is asserted on the JVM; the Android layer only turns
 * a parsed [PolicyRule] into a DevicePolicyManager call.
 *
 * A rule the schema knows but whose payload is wrong, or a rule the schema does not know
 * at all, becomes [ParsedRules.Unsupported]: it is reported to the server as `unsupported`
 * instead of being executed half-way or crashing the sync pass (agent-v1 §11).
 */
object PolicyRuleNames {
    const val APPS = "apps"
    const val AUTO_TIME = "auto_time"
    const val BLUETOOTH = "bluetooth"
    const val CAMERA = "camera"
    const val DEVELOPER_OPTIONS = "developer_options"
    const val FACTORY_RESET = "factory_reset"
    const val INSTALL = "install"
    const val KIOSK = "kiosk"
    const val LOCATION = "location"
    const val OEM_CONFIG = "oem_config"
    const val WEB_FILTER = "web_filter"
    const val PASSWORD = "password"
    const val SCREEN_CAPTURE = "screen_capture"
    const val STATUS_BAR = "status_bar"
    const val USB = "usb"

    val ALL = listOf(
        APPS, AUTO_TIME, BLUETOOTH, CAMERA, DEVELOPER_OPTIONS, FACTORY_RESET,
        INSTALL, KIOSK, LOCATION, OEM_CONFIG, PASSWORD, SCREEN_CAPTURE, STATUS_BAR, USB, WEB_FILTER,
    )
}

/** `apps`: the app blocklist. Listed packages are suspended; an empty list unblocks all. */
data class AppsRule(val blocked: List<String>) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.APPS
}

/** `kiosk`: lock task packages. An empty allowlist clears the kiosk. */
/** `web_filter`: DNS filtering (T12). Mode off/blocklist/allowlist with a domain list. */
data class WebFilterRule(val mode: String, val domains: List<String>) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.WEB_FILTER
}

/** `location`: opt-in collection (T10). "on" collects fixes per sync pass; absent = off. */
data class LocationRule(val on: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.LOCATION
}

/** `oem_config`: managed-config restrictions pushed to an OEMConfig app (row 23). */
data class OemConfigRule(val packageName: String, val restrictions: Map<String, Any?>) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.OEM_CONFIG
}

data class ManagedConfigRule(val packageName: String, val revision: String, val restrictions: Map<String, Any?>) : PolicyRule() {
    override val name: String get() = "managed_config"
    override fun toString(): String = "ManagedConfigRule(package=$packageName)"
}

data class KioskStripConfig(
    val operator: Boolean = true,
    val battery: Boolean = true,
    val wifi: Boolean = true,
    val clock: Boolean = true,
    val endShift: Boolean = true,
)

data class KioskLayout(
    val mode: String = "multi",
    val columns: Int? = null,
    val tile: String? = null,
    val wallpaper: String = "paper",
    val headerTitle: String? = null,
    val showLogo: Boolean = true,
    val strip: KioskStripConfig = KioskStripConfig(),
)

sealed class KioskItem {
    data class Package(val packageName: String) : KioskItem()
    data class Category(val category: String) : KioskItem()
}

data class KioskModelOverride(
    val manufacturer: String,
    val model: String,
    val category: String,
    val packageName: String,
)

data class KioskPrerequisite(
    val forType: String,
    val packageName: String = "",
    val category: String = "",
    val releaseId: String,
)

data class KioskRule(
    val allowlist: List<String>,
    val exitPin: KioskExitPin? = null,
    val layout: KioskLayout? = null,
    val items: List<KioskItem> = emptyList(),
    val modelOverrides: List<KioskModelOverride> = emptyList(),
    val hasItems: Boolean = false,
    val prerequisites: List<KioskPrerequisite> = emptyList(),
) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.KIOSK
}

/** `camera`: whether the camera is disabled device-wide. */
data class CameraRule(val disabled: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.CAMERA
}

/** `install`: whether installs from unknown sources are blocked. */
data class InstallRule(val unknownSourcesBlocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.INSTALL
}

/**
 * `password`: minimum quality and optional minimum length. Quality names are the schema's
 * vocabulary; [AndroidPolicyApplier] maps them one-to-one onto DevicePolicyManager constants.
 */
data class PasswordRule(val quality: String, val minLength: Int?) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.PASSWORD

    companion object {
        val QUALITIES = linkedSetOf("none", "something", "numeric", "alphabetic", "alphanumeric", "complex")
    }
}

/**
 * The single-boolean restriction rules of ADR 0048. Each maps to a concrete Device Owner
 * call; [AndroidPolicyApplier] owns the translation. `screen_capture` additionally carries
 * a platform floor (API 34) the applier reports as unsupported below it.
 */
data class UsbRule(val blocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.USB
}

data class BluetoothRule(val blocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.BLUETOOTH
}

data class StatusBarRule(val disabled: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.STATUS_BAR
}

data class DeveloperOptionsRule(val blocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.DEVELOPER_OPTIONS
}

data class ScreenCaptureRule(val blocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.SCREEN_CAPTURE
}

data class FactoryResetRule(val blocked: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.FACTORY_RESET
}

data class AutoTimeRule(val required: Boolean) : PolicyRule() {
    override val name: String get() = PolicyRuleNames.AUTO_TIME
}

sealed class PolicyRule {
    abstract val name: String
}

/** One rule from a published policy that this agent will not even try to enforce. */
data class UnsupportedRule(val rule: String, val reason: String)

/** The outcome of parsing one published policy's rules. */
data class ParsedRules(
    val rules: List<PolicyRule>,
    val unsupported: List<UnsupportedRule>,
) {
    val complete: Boolean get() = unsupported.isEmpty()
}

object PolicyRules {
    private const val MAX_RULES = 32
    private const val MAX_ALLOWLIST = 50
    private const val MAX_MODEL_OVERRIDES = 100
    private const val MAX_PREREQUISITES = 20
    private const val MAX_MFR_MODEL_LEN = 64
    private const val MAX_BLOCKED_APPS = 100
    private const val MAX_MIN_LENGTH = 64
    private val PACKAGE_REGEX = Regex("[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*)+")
    private val UUID_REGEX = Regex("[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")
    private val PROTECTED_OVERRIDE_PACKAGES = setOf("id.cendoryx.agent", "android", "com.android.systemui")

    /**
     * Parses the wire `rules` object into enforceable rules. Unknown names and malformed
     * payloads never throw: they become [UnsupportedRule] entries so the server hears that
     * this agent cannot apply them.
     */
    fun parse(rules: Map<String, Any?>): ParsedRules {
        val parsed = ArrayList<PolicyRule>(rules.size)
        val unsupported = ArrayList<UnsupportedRule>()
        for ((key, value) in rules) {
            if (parsed.size + unsupported.size >= MAX_RULES) {
                unsupported.add(UnsupportedRule(key.take(64), "too many rules to apply"))
                continue
            }
            when (key) {
                PolicyRuleNames.APPS -> parseApps(value, key, unsupported)?.let { parsed.add(it) }
                PolicyRuleNames.AUTO_TIME -> parseSimple(value, key, "required", unsupported) { required ->
                    AutoTimeRule(required)
                }?.let { parsed.add(it) }
                PolicyRuleNames.BLUETOOTH -> parseSimple(value, key, "blocked", unsupported) { blocked ->
                    BluetoothRule(blocked)
                }?.let { parsed.add(it) }
                PolicyRuleNames.CAMERA -> parseSimple(value, key, "disabled", unsupported) { disabled ->
                    CameraRule(disabled)
                }?.let { parsed.add(it) }
                PolicyRuleNames.DEVELOPER_OPTIONS -> parseSimple(value, key, "blocked", unsupported) { blocked ->
                    DeveloperOptionsRule(blocked)
                }?.let { parsed.add(it) }
                PolicyRuleNames.FACTORY_RESET -> parseSimple(value, key, "blocked", unsupported) { blocked ->
                    FactoryResetRule(blocked)
                }?.let { parsed.add(it) }
                PolicyRuleNames.INSTALL -> parseSimple(value, key, "unknown_sources_blocked", unsupported) { blocked ->
                    InstallRule(blocked)
                }?.let { parsed.add(it) }
                PolicyRuleNames.KIOSK -> parseKiosk(value, key, unsupported)?.let { parsed.add(it) }
                PolicyRuleNames.LOCATION -> parseLocation(value, key, unsupported)?.let { parsed.add(it) }
                PolicyRuleNames.OEM_CONFIG -> parseOemConfig(value, key, unsupported)?.let { parsed.add(it) }
                "managed_config" -> {
                    val obj = value as? Map<*, *>
                    val pkg = obj?.get("package") as? String
                    val rev = obj?.get("schema_revision") as? String
                    val restrictions = obj?.get("restrictions") as? Map<*, *>
                    if (pkg != null && pkg.matches(Regex("[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*)+")) &&
                        rev != null && rev.matches(Regex("[0-9a-f]{64}")) && restrictions != null && restrictions.keys.all { it is String }) {
                        parsed.add(ManagedConfigRule(pkg, rev, restrictions.entries.associate { (k, v) -> k as String to v }))
                    } else unsupported.add(UnsupportedRule(key, "invalid managed configuration"))
                }
                PolicyRuleNames.WEB_FILTER -> parseWebFilter(value, key, unsupported)?.let { parsed.add(it) }
                PolicyRuleNames.PASSWORD -> parsePassword(value, key, unsupported)?.let { parsed.add(it) }
                PolicyRuleNames.SCREEN_CAPTURE -> parseSimple(value, key, "blocked", unsupported) { blocked ->
                    ScreenCaptureRule(blocked)
                }?.let { parsed.add(it) }
                PolicyRuleNames.STATUS_BAR -> parseSimple(value, key, "disabled", unsupported) { disabled ->
                    StatusBarRule(disabled)
                }?.let { parsed.add(it) }
                PolicyRuleNames.USB -> parseSimple(value, key, "blocked", unsupported) { blocked ->
                    UsbRule(blocked)
                }?.let { parsed.add(it) }
                else -> unsupported.add(UnsupportedRule(key, "unknown rule"))
            }
        }
        return ParsedRules(parsed, unsupported)
    }

    private inline fun parseSimple(
        value: Any?,
        key: String,
        field: String,
        unsupported: MutableList<UnsupportedRule>,
        build: (Boolean) -> PolicyRule,
    ): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val flag = obj[field] as? Boolean ?: run {
            unsupported.add(UnsupportedRule(key, field + " must be true or false"))
            return null
        }
        return build(flag)
    }

    /** `web_filter` carries a mode plus a bounded list of lower-case domains. */
    private fun parseWebFilter(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val mode = obj["mode"] as? String ?: run {
            unsupported.add(UnsupportedRule(key, "mode must be off, blocklist or allowlist"))
            return null
        }
        if (mode != "off" && mode != "blocklist" && mode != "allowlist") {
            unsupported.add(UnsupportedRule(key, "mode must be off, blocklist or allowlist"))
            return null
        }
        val raw = obj["domains"] as? List<*> ?: run {
            unsupported.add(UnsupportedRule(key, "domains must be an array"))
            return null
        }
        if (raw.size > 100) {
            unsupported.add(UnsupportedRule(key, "domains hold more than 100 entries"))
            return null
        }
        val domains = ArrayList<String>(raw.size)
        for (d in raw) {
            val s = (d as? String)?.trim()?.lowercase() ?: run {
                unsupported.add(UnsupportedRule(key, "domains entry is not a domain name"))
                return null
            }
            if (s.isEmpty() || s.contains('/') || s.contains(':')) {
                unsupported.add(UnsupportedRule(key, "domains entry is not a domain name"))
                return null
            }
            domains.add(s)
        }
        return WebFilterRule(mode, domains)
    }

    /** `location` carries a string mode ("on"/"off") instead of a boolean. */
    private fun parseLocation(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val mode = obj["mode"] as? String ?: run {
            unsupported.add(UnsupportedRule(key, "mode must be on or off"))
            return null
        }
        if (mode != "on" && mode != "off") {
            unsupported.add(UnsupportedRule(key, "mode must be on or off"))
            return null
        }
        return LocationRule(mode == "on")
    }

    /** `oem_config`: a target package plus a flat map of primitive restrictions. */
    private fun parseOemConfig(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val pkg = obj["package"] as? String ?: run {
            unsupported.add(UnsupportedRule(key, "package is required"))
            return null
        }
        val raw = obj["restrictions"] as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "restrictions must be an object"))
            return null
        }
        val restrictions = LinkedHashMap<String, Any?>()
        for ((k, v) in raw) {
            if (k !is String || k.isBlank()) {
                unsupported.add(UnsupportedRule(key, "restriction key is not a string"))
                return null
            }
            when (v) {
                is String, is Boolean, is Number -> restrictions[k] = v
                else -> {
                    unsupported.add(UnsupportedRule(key, "restriction value must be a string, number or boolean"))
                    return null
                }
            }
        }
        return OemConfigRule(pkg, restrictions)
    }

    private fun parseApps(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val raw = obj["blocked"] as? List<*> ?: run {
            unsupported.add(UnsupportedRule(key, "blocked must be an array"))
            return null
        }
        if (raw.size > MAX_BLOCKED_APPS) {
            unsupported.add(UnsupportedRule(key, "blocked holds more than " + MAX_BLOCKED_APPS + " packages"))
            return null
        }
        val packages = ArrayList<String>(raw.size)
        for (item in raw) {
            val p = (item as? String)?.trim()
            if (p.isNullOrEmpty()) {
                unsupported.add(UnsupportedRule(key, "blocked entry is not a package name"))
                return null
            }
            packages.add(p)
        }
        return AppsRule(packages)
    }

    private fun parseKiosk(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val allowedKioskKeys = setOf("allowlist", "items", "model_overrides", "prerequisites", "exit_pin", "layout")
        for (k in obj.keys) {
            if (k !is String || k !in allowedKioskKeys) {
                unsupported.add(UnsupportedRule(key, "unknown field $k"))
                return null
            }
        }
        val hasAllowlist = obj.containsKey("allowlist")
        val hasItems = obj.containsKey("items")
        if (!hasAllowlist && !hasItems) {
            unsupported.add(UnsupportedRule(key, "allowlist or items is required"))
            return null
        }
        val packages = ArrayList<String>()
        if (hasAllowlist) {
            val raw = obj["allowlist"] as? List<*> ?: run {
                unsupported.add(UnsupportedRule(key, "allowlist must be an array"))
                return null
            }
            if (raw.size > MAX_ALLOWLIST) {
                unsupported.add(UnsupportedRule(key, "allowlist holds more than " + MAX_ALLOWLIST + " packages"))
                return null
            }
            for (item in raw) {
                val p = item as? String
                if (p.isNullOrBlank()) {
                    unsupported.add(UnsupportedRule(key, "allowlist entry is not a package name"))
                    return null
                }
                packages.add(p)
            }
        }
        val items = if (hasItems) {
            parseKioskItems(obj["items"], key, unsupported) ?: return null
        } else {
            emptyList()
        }
        val modelOverrides = if (obj.containsKey("model_overrides")) {
            parseKioskModelOverrides(obj["model_overrides"], key, unsupported) ?: return null
        } else {
            emptyList()
        }
        val prerequisites = if (obj.containsKey("prerequisites")) {
            parseKioskPrerequisites(obj["prerequisites"], key, unsupported) ?: return null
        } else {
            emptyList()
        }
        var exitPin: KioskExitPin? = null
        if (obj.containsKey("exit_pin")) {
            exitPin = KioskExitPin.parse(obj["exit_pin"]) ?: run {
                unsupported.add(UnsupportedRule(key, "exit_pin is malformed"))
                return null
            }
        }
        val layout = if (obj.containsKey("layout")) parseKioskLayout(obj["layout"], unsupported) else null
        if (layout?.mode == "single" && hasItems && items.size > 1) {
            unsupported.add(UnsupportedRule(key, "single mode allows at most 1 item"))
            return null
        }
        return KioskRule(packages, exitPin, layout, items, modelOverrides, hasItems, prerequisites)
    }

    private fun parseKioskItems(
        value: Any?,
        key: String,
        unsupported: MutableList<UnsupportedRule>,
    ): List<KioskItem>? {
        val raw = value as? List<*> ?: run {
            unsupported.add(UnsupportedRule(key, "items must be an array"))
            return null
        }
        if (raw.size > MAX_ALLOWLIST) {
            unsupported.add(UnsupportedRule(key, "items holds more than $MAX_ALLOWLIST entries"))
            return null
        }
        val out = ArrayList<KioskItem>(raw.size)
        val seenPkgs = HashSet<String>()
        val seenCats = HashSet<String>()
        for (entry in raw) {
            val itemObj = entry as? Map<*, *> ?: run {
                unsupported.add(UnsupportedRule(key, "items entry is not an object"))
                return null
            }
            when (val type = itemObj["type"] as? String) {
                "package" -> {
                    if (!itemObj.keys.all { it == "type" || it == "package" }) {
                        unsupported.add(UnsupportedRule(key, "items package entry has unknown fields"))
                        return null
                    }
                    val pkg = itemObj["package"] as? String
                    if (pkg == null || pkg.length > 200 || !PACKAGE_REGEX.matches(pkg)) {
                        unsupported.add(UnsupportedRule(key, "items package is invalid"))
                        return null
                    }
                    if (!seenPkgs.add(pkg)) {
                        unsupported.add(UnsupportedRule(key, "items repeats package $pkg"))
                        return null
                    }
                    out.add(KioskItem.Package(pkg))
                }
                "category" -> {
                    if (!itemObj.keys.all { it == "type" || it == "category" }) {
                        unsupported.add(UnsupportedRule(key, "items category entry has unknown fields"))
                        return null
                    }
                    val cat = itemObj["category"] as? String
                    if (cat == null || cat !in KioskCategory.ALL) {
                        unsupported.add(UnsupportedRule(key, "items category is unsupported"))
                        return null
                    }
                    if (!seenCats.add(cat)) {
                        unsupported.add(UnsupportedRule(key, "items repeats category $cat"))
                        return null
                    }
                    out.add(KioskItem.Category(cat))
                }
                else -> {
                    unsupported.add(UnsupportedRule(key, "items entry type $type is invalid"))
                    return null
                }
            }
        }
        return out
    }

    private fun parseKioskModelOverrides(
        value: Any?,
        key: String,
        unsupported: MutableList<UnsupportedRule>,
    ): List<KioskModelOverride>? {
        val raw = value as? List<*> ?: run {
            unsupported.add(UnsupportedRule(key, "model_overrides must be an array"))
            return null
        }
        if (raw.size > MAX_MODEL_OVERRIDES) {
            unsupported.add(UnsupportedRule(key, "model_overrides holds more than $MAX_MODEL_OVERRIDES entries"))
            return null
        }
        val expectedKeys = setOf("manufacturer", "model", "category", "package")
        val out = ArrayList<KioskModelOverride>(raw.size)
        val seen = HashSet<String>()
        for (entry in raw) {
            val ov = entry as? Map<*, *> ?: run {
                unsupported.add(UnsupportedRule(key, "model_overrides entry is not an object"))
                return null
            }
            if (ov.keys != expectedKeys) {
                unsupported.add(UnsupportedRule(key, "model_overrides entry must have manufacturer, model, category, package"))
                return null
            }
            val mfr = (ov["manufacturer"] as? String)?.trim()
            val model = (ov["model"] as? String)?.trim()
            val cat = ov["category"] as? String
            val pkg = ov["package"] as? String
            if (mfr.isNullOrEmpty() || mfr.length > MAX_MFR_MODEL_LEN ||
                model.isNullOrEmpty() || model.length > MAX_MFR_MODEL_LEN ||
                cat == null || cat !in KioskCategory.ALL ||
                pkg == null || pkg.length > 200 || !PACKAGE_REGEX.matches(pkg) ||
                pkg in PROTECTED_OVERRIDE_PACKAGES
            ) {
                unsupported.add(UnsupportedRule(key, "model_overrides entry is invalid"))
                return null
            }
            val tuple = "${mfr.lowercase()}|${model.lowercase()}|$cat"
            if (!seen.add(tuple)) {
                unsupported.add(UnsupportedRule(key, "model_overrides repeats $tuple"))
                return null
            }
            out.add(KioskModelOverride(mfr, model, cat, pkg))
        }
        return out
    }

    private fun parseKioskPrerequisites(
        value: Any?,
        key: String,
        unsupported: MutableList<UnsupportedRule>,
    ): List<KioskPrerequisite>? {
        val raw = value as? List<*> ?: run {
            unsupported.add(UnsupportedRule(key, "prerequisites must be an array"))
            return null
        }
        if (raw.size > MAX_PREREQUISITES) {
            unsupported.add(UnsupportedRule(key, "prerequisites holds more than $MAX_PREREQUISITES entries"))
            return null
        }
        val allowedEntryKeys = setOf("for_type", "package", "category", "release_id")
        val seen = HashSet<String>(raw.size)
        val out = ArrayList<KioskPrerequisite>(raw.size)
        for (entry in raw) {
            val pr = entry as? Map<*, *> ?: run {
                unsupported.add(UnsupportedRule(key, "prerequisites entry is not an object"))
                return null
            }
            if (pr.keys.any { it !is String || it !in allowedEntryKeys }) {
                unsupported.add(UnsupportedRule(key, "prerequisites entry has unknown field"))
                return null
            }
            val forType = (pr["for_type"] as? String)?.trim().orEmpty()
            val pkg = (pr["package"] as? String)?.trim().orEmpty()
            val cat = (pr["category"] as? String)?.trim().orEmpty()
            val releaseId = (pr["release_id"] as? String)?.trim()?.lowercase().orEmpty()
            if (!UUID_REGEX.matches(releaseId)) {
                unsupported.add(UnsupportedRule(key, "prerequisites release_id must be a UUID"))
                return null
            }
            when (forType) {
                "package" -> {
                    if (cat.isNotEmpty() || pkg.isEmpty() || pkg.length > 200 || !PACKAGE_REGEX.matches(pkg) || pkg in PROTECTED_OVERRIDE_PACKAGES) {
                        unsupported.add(UnsupportedRule(key, "prerequisites package entry is invalid"))
                        return null
                    }
                    if (!seen.add("pkg:$pkg")) {
                        unsupported.add(UnsupportedRule(key, "prerequisites repeats package $pkg"))
                        return null
                    }
                    out.add(KioskPrerequisite(forType = "package", packageName = pkg, releaseId = releaseId))
                }
                "category" -> {
                    if (pkg.isNotEmpty() || cat !in KioskCategory.ALL) {
                        unsupported.add(UnsupportedRule(key, "prerequisites category entry is invalid"))
                        return null
                    }
                    if (!seen.add("cat:$cat")) {
                        unsupported.add(UnsupportedRule(key, "prerequisites repeats category $cat"))
                        return null
                    }
                    out.add(KioskPrerequisite(forType = "category", category = cat, releaseId = releaseId))
                }
                else -> {
                    unsupported.add(UnsupportedRule(key, "prerequisites for_type must be package or category"))
                    return null
                }
            }
        }
        return out
    }

    private fun parseKioskLayout(value: Any?, unsupported: MutableList<UnsupportedRule>): KioskLayout? {
        val report = { reason: String ->
            unsupported.add(UnsupportedRule("kiosk.layout", reason))
            null
        }
        val obj = value as? Map<*, *> ?: return report("not an object")
        val allowedKeys = setOf("mode", "columns", "tile", "wallpaper", "header_title", "show_logo", "strip")
        for (k in obj.keys) {
            if (k !is String || k !in allowedKeys) return report("unknown field $k")
        }
        val mode = when (val raw = obj["mode"]) {
            null -> "multi"
            is String -> if (raw == "multi" || raw == "single") raw else return report("mode must be multi or single")
            else -> return report("mode must be multi or single")
        }
        val columns = when (val raw = obj["columns"]) {
            null -> null
            is Long -> raw.toInt().also { if (it !in 2..4) return report("columns must be 2..4") }
            is Int -> raw.also { if (it !in 2..4) return report("columns must be 2..4") }
            else -> return report("columns must be 2..4")
        }
        val tile = when (val raw = obj["tile"]) {
            null -> null
            is String -> if (raw == "m" || raw == "l") raw else return report("tile must be m or l")
            else -> return report("tile must be m or l")
        }
        val wallpaper = when (val raw = obj["wallpaper"]) {
            null -> "paper"
            is String -> if (raw in setOf("paper", "graphite", "blueprint")) raw else return report("wallpaper unsupported")
            else -> return report("wallpaper unsupported")
        }
        val headerTitle = when (val raw = obj["header_title"]) {
            null -> null
            is String -> if (raw.length <= 28) raw else return report("header_title exceeds 28 chars")
            else -> return report("header_title must be a string")
        }
        val showLogo = when (val raw = obj["show_logo"]) {
            null -> true
            is Boolean -> raw
            else -> return report("show_logo must be boolean")
        }
        val strip = if (obj.containsKey("strip")) {
            val s = obj["strip"] as? Map<*, *> ?: return report("strip must be an object")
            val stripKeys = setOf("operator", "battery", "wifi", "clock", "end_shift")
            for ((sk, sv) in s) {
                if (sk !is String || sk !in stripKeys) return report("unknown strip field $sk")
                if (sv !is Boolean) return report("strip $sk must be boolean")
            }
            KioskStripConfig(
                operator = (s["operator"] as? Boolean) ?: true,
                battery = (s["battery"] as? Boolean) ?: true,
                wifi = (s["wifi"] as? Boolean) ?: true,
                clock = (s["clock"] as? Boolean) ?: true,
                endShift = (s["end_shift"] as? Boolean) ?: true,
            )
        } else {
            KioskStripConfig()
        }
        return KioskLayout(
            mode = mode,
            columns = columns,
            tile = tile,
            wallpaper = wallpaper,
            headerTitle = headerTitle,
            showLogo = showLogo,
            strip = strip,
        )
    }

    private fun parsePassword(value: Any?, key: String, unsupported: MutableList<UnsupportedRule>): PolicyRule? {
        val obj = value as? Map<*, *> ?: run {
            unsupported.add(UnsupportedRule(key, "not an object"))
            return null
        }
        val quality = obj["quality"] as? String
        if (quality == null || quality !in PasswordRule.QUALITIES) {
            unsupported.add(UnsupportedRule(key, "quality is missing or unsupported"))
            return null
        }
        var minLength: Int? = null
        when (val raw = obj["min_length"]) {
            null -> Unit
            is Long -> minLength = raw.toInt()
            is Int -> minLength = raw
            is Double -> {
                unsupported.add(UnsupportedRule(key, "min_length must be an integer"))
                return null
            }
            else -> {
                unsupported.add(UnsupportedRule(key, "min_length must be an integer"))
                return null
            }
        }
        if (minLength != null && (minLength < 1 || minLength > MAX_MIN_LENGTH)) {
            unsupported.add(UnsupportedRule(key, "min_length is out of range"))
            return null
        }
        if (quality == "none" && minLength != null) {
            unsupported.add(UnsupportedRule(key, "min_length needs a quality other than none"))
            return null
        }
        return PasswordRule(quality, minLength)
    }
}
