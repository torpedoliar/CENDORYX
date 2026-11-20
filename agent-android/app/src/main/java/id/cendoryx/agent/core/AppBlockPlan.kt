package id.cendoryx.agent.core

/**
 * The app blocklist decision (`apps` rule): which packages to suspend, which to release,
 * and which the agent refuses to touch. Pure and JVM-tested; the applier only performs
 * the two DevicePolicyManager calls this plan asks for.
 *
 * Releasing is part of the plan on purpose: Android keeps a package suspended until told
 * otherwise, so a package removed from the list (or the whole rule removed) must be
 * explicitly unsuspended, using the set the agent recorded at the previous apply.
 */
data class AppBlockPlan(
    val suspend: List<String>,
    val release: List<String>,
    val refused: List<String>,
) {
    companion object {
        /** Never suspended, whatever the policy says: the agent itself and the platform. */
        val PROTECTED = setOf("android", "com.android.systemui")

        fun of(previous: Set<String>, wanted: List<String>, ownPackage: String): AppBlockPlan {
            val refused = wanted.filter { it == ownPackage || it in PROTECTED }.distinct()
            val target = wanted.filter { it != ownPackage && it !in PROTECTED }.distinct()
            val release = previous.filter { it !in target }.sorted()
            return AppBlockPlan(suspend = target, release = release, refused = refused)
        }
    }
}
