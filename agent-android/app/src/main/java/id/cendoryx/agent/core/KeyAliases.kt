package id.cendoryx.agent.core

/**
 * The two Keystore aliases the agent alternates between so every renewal gets a brand-new
 * key (ADR 0032 §3 rekey): the certificate is installed under the spare alias first, the
 * active alias is switched, and only then is the old key deleted. A failed renewal
 * therefore leaves the working identity untouched.
 */
object KeyAliases {
    const val A = "cdx_device_key_v1"
    const val B = "cdx_device_key_v2"

    val DEFAULT = A

    fun next(active: String): String = if (active == A) B else A
}