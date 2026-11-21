package id.cendoryx.agent.core

import java.security.MessageDigest
import java.util.Base64
import javax.crypto.SecretKeyFactory
import javax.crypto.spec.PBEKeySpec

/**
 * The admin's kiosk exit PIN (ADR 0055) as the policy carries it: a PBKDF2-HMAC-SHA256
 * verifier derived in the dashboard. The device never learns the PIN itself; it can only
 * check a typed one against this verifier.
 */
data class KioskExitPin(val salt: ByteArray, val hash: ByteArray, val iterations: Int) {
    fun matches(pin: String): Boolean {
        if (pin.isEmpty() || pin.length > 32) return false
        val derived = derive(pin, salt, iterations, hash.size)
        return MessageDigest.isEqual(derived, hash)
    }

    override fun equals(other: Any?): Boolean =
        other is KioskExitPin && other.iterations == iterations && other.salt.contentEquals(salt) && other.hash.contentEquals(hash)

    override fun hashCode(): Int = 31 * salt.contentHashCode() + hash.contentHashCode() + iterations

    override fun toString(): String = "KioskExitPin(iterations=$iterations)"

    companion object {
        const val MIN_ITERATIONS = 100_000
        const val MAX_ITERATIONS = 2_000_000

        /** Parses the wire object; null for anything malformed (the rule becomes unsupported). */
        fun parse(value: Any?): KioskExitPin? {
            val obj = value as? Map<*, *> ?: return null
            val salt = decode(obj["salt"]) ?: return null
            val hash = decode(obj["hash"]) ?: return null
            val iterations = when (val raw = obj["iterations"]) {
                is Long -> raw.toInt()
                is Int -> raw
                else -> return null
            }
            if (salt.size != 16 || hash.size != 32 || iterations !in MIN_ITERATIONS..MAX_ITERATIONS) return null
            return KioskExitPin(salt, hash, iterations)
        }

        fun derive(pin: String, salt: ByteArray, iterations: Int, bytes: Int): ByteArray {
            val spec = PBEKeySpec(pin.toCharArray(), salt, iterations, bytes * 8)
            try {
                return SecretKeyFactory.getInstance("PBKDF2WithHmacSHA256").generateSecret(spec).encoded
            } finally {
                spec.clearPassword()
            }
        }

        private fun decode(v: Any?): ByteArray? = try {
            (v as? String)?.let { Base64.getDecoder().decode(it) }
        } catch (_: IllegalArgumentException) {
            null
        }
    }
}

/**
 * Wrong-PIN throttle for the kiosk exit: five misses lock the prompt for five minutes, so a
 * 4-digit PIN cannot be walked on the device. Pure: the caller persists [failures] and
 * [lockedUntilMs].
 */
data class ExitPinThrottle(val failures: Int = 0, val lockedUntilMs: Long = 0L) {
    fun locked(nowMs: Long): Boolean = nowMs < lockedUntilMs

    fun afterFailure(nowMs: Long): ExitPinThrottle {
        val n = failures + 1
        return if (n >= MAX_FAILURES) ExitPinThrottle(0, nowMs + LOCK_MS) else ExitPinThrottle(n, lockedUntilMs)
    }

    companion object {
        const val MAX_FAILURES = 5
        const val LOCK_MS = 5 * 60 * 1000L
    }
}
