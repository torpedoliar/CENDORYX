package id.cendoryx.agent.core

/**
 * Per-rule enforcement results and the version-level state they imply (ADR 0041).
 * `applied_policy_version` may only be reported once every outcome is terminal — applied,
 * unsupported or failed — which is exactly [PolicyApplyResult.allTerminal].
 */
enum class RuleApplyState(val wire: String) {
    APPLIED("applied"),
    WAITING("waiting"),
    UNSUPPORTED("unsupported"),
    FAILED("failed"),
}

data class RuleOutcome(val rule: String, val state: RuleApplyState, val reason: String?)

/**
 * One apply attempt for one policy version. Every rule the policy carries must have an
 * outcome before this version may be reported as applied.
 */
data class PolicyApplyResult(val version: Long, val outcomes: List<RuleOutcome>) {

    /** True when every rule reached a terminal state, whatever that state is. */
    val allTerminal: Boolean
        get() = outcomes.isNotEmpty() && outcomes.all { o ->
            o.state == RuleApplyState.APPLIED || o.state == RuleApplyState.UNSUPPORTED || o.state == RuleApplyState.FAILED
        }

    /**
     * The version-level state for the server: `applied` only when every rule really
     * applied, `partial` when at least one is unsupported or failed, `pending` before an
     * apply has run. Never a claim of compliance.
     */
    fun level(): String {
        if (!allTerminal) return "pending"
        return if (outcomes.all { it.state == RuleApplyState.APPLIED }) "applied" else "partial"
    }

    /** Wire body for the heartbeat's `policy_rule_status`, bounded and sanitised. */
    fun toWire(): List<Map<String, Any?>> = outcomes.map { o ->
        val entry = LinkedHashMap<String, Any?>()
        entry["rule"] = o.rule.take(64)
        entry["state"] = o.state.wire
        val reason = o.reason?.trim()
        if (!reason.isNullOrEmpty()) entry["reason"] = reason.take(200)
        entry
    }

    override fun toString(): String =
        "PolicyApplyResult(version=$version, " + outcomes.joinToString(prefix = "[", postfix = "]") { it.rule + ":" + it.state.wire } + ")"

    companion object {
        /** Restores a persisted result; null when the stored shape is unusable. */
        fun fromJson(raw: String?): PolicyApplyResult? {
            if (raw.isNullOrBlank()) return null
            return try {
                val obj = Json.parseObject(raw)
                val version = (obj["version"] as? Long) ?: (obj["version"] as? Int)?.toLong() ?: return null
                val list = obj["outcomes"] as? List<*> ?: return null
                val outcomes = ArrayList<RuleOutcome>(list.size)
                for (item in list) {
                    val o = item as? Map<*, *> ?: return null
                    val rule = o["rule"] as? String ?: return null
                    val state = when (o["state"] as? String) {
                        "applied" -> RuleApplyState.APPLIED
                        "waiting" -> RuleApplyState.WAITING
                        "unsupported" -> RuleApplyState.UNSUPPORTED
                        "failed" -> RuleApplyState.FAILED
                        else -> return null
                    }
                    outcomes.add(RuleOutcome(rule, state, o["reason"] as? String))
                }
                PolicyApplyResult(version, outcomes)
            } catch (e: JsonException) {
                null
            } catch (e: IllegalArgumentException) {
                null
            }
        }
    }

    fun toJson(): String {
        val outcomes = outcomes.map { o ->
            linkedMapOf<String, Any?>(
                "rule" to o.rule.take(64),
                "state" to o.state.wire,
                "reason" to o.reason?.trim()?.take(200)?.ifBlank { null },
            )
        }
        return Json.encode(linkedMapOf<String, Any?>("version" to version, "outcomes" to outcomes))
    }
}

/**
 * Applies a whole parsed policy. Implementations must be idempotent per version: running
 * twice must leave the device in the same state and may re-report outcomes.
 */
interface PolicyApplier {
    /**
     * Enforces every rule of one policy version and reports one outcome per rule. Rules a
     * category no longer carries (a camera rule absent from the new version) are reset to
     * the platform default by the implementation, so a weaker policy can take effect.
     */
    fun applyAll(rules: List<PolicyRule>): List<RuleOutcome>

    /**
     * Enforces a parsed policy while knowing which rules failed to parse ([ParsedRules.unsupported]),
     * so a malformed rule does not trigger a false "rule removed" reset or emit a duplicate outcome.
     */
    fun applyAll(parsed: ParsedRules): List<RuleOutcome> = applyAll(parsed.rules)

    /**
     * Enforces a parsed policy with its wire envelope ([PublishedAgentPolicy]), including version
     * and hydrated [KioskPrerequisiteRelease] entries (Kiosk Stage 3).
     */
    fun applyAll(policy: PublishedAgentPolicy, parsed: ParsedRules): List<RuleOutcome> = applyAll(parsed)
}

/** Builds an outcome for a rule without applying it (service missing, device not owner). */
fun PolicyRule.outcome(state: RuleApplyState, reason: String?): RuleOutcome =
    RuleOutcome(name, state, reason)
