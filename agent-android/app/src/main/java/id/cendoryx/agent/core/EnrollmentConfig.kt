package id.cendoryx.agent.core

import java.net.URI
import java.net.URISyntaxException
import java.util.Base64

/**
 * Server URL + enrollment token + server SPKI pins carried in the QR payload's
 * `android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE` (ADR 0014, ADR 0030, ADR 0032 §4).
 *
 * Pure Kotlin: the Android layer flattens the PersistableBundle into a Map and
 * hands it to [parse], so every validation rule is unit-testable on the JVM.
 */
data class EnrollmentConfig(val serverUrl: String, val token: String, val pins: List<String> = emptyList()) {
    /** Never print the bearer secret (logs, crash reports, status screen). */
    override fun toString(): String =
        "EnrollmentConfig(serverUrl=$serverUrl, token=${mask(token)}, pins=${pins.size})"

    companion object {
        const val KEY_SERVER = "server"
        const val KEY_TOKEN = "token"
        const val KEY_PINS = "server_spki_pins"
        const val MAX_TOKEN_LENGTH = 512
        const val MAX_URL_LENGTH = 2048

        private val TOKEN_CHARS = Regex("^[A-Za-z0-9._~+/=-]+$")
        private val DEV_HOSTS = setOf("localhost", "127.0.0.1", "10.0.2.2", "::1", "[::1]")

        /**
         * @param extras flattened admin extras bundle (null when the provisioning
         *   intent carried none, e.g. `adb shell dpm set-device-owner`).
         * @param allowCleartextDev debug builds only: permit `http://` to loopback
         *   or the emulator host alias 10.0.2.2. Release builds pass false.
         */
        fun parse(extras: Map<String, Any?>?, allowCleartextDev: Boolean = false): ParseResult {
            if (extras == null || extras.isEmpty()) return ParseResult.Missing
            val rawServer = extras[KEY_SERVER]
            val rawToken = extras[KEY_TOKEN]
            if (rawServer == null && rawToken == null) return ParseResult.Missing
            val server = (rawServer as? String)?.trim()
                ?: return ParseResult.Invalid(ConfigError.SERVER_MISSING)
            val token = (rawToken as? String)?.trim()
                ?: return ParseResult.Invalid(ConfigError.TOKEN_MISSING)
            if (server.isEmpty()) return ParseResult.Invalid(ConfigError.SERVER_MISSING)
            if (token.isEmpty()) return ParseResult.Invalid(ConfigError.TOKEN_MISSING)
            if (token.length > MAX_TOKEN_LENGTH || !TOKEN_CHARS.matches(token)) {
                return ParseResult.Invalid(ConfigError.TOKEN_MALFORMED)
            }
            // ADR 0032 §4: pins are validated here, not at first connection — a malformed
            // pin is an authoring mistake and must fail at provisioning, not in the field.
            val pins = try {
                PinnedTrust.parsePins(rawPins(extras)).map { Base64.getEncoder().encodeToString(it) }
            } catch (e: IllegalArgumentException) {
                return ParseResult.Invalid(ConfigError.PINS_MALFORMED)
            }
            val normalized = normalizeServerUrl(server, allowCleartextDev)
                ?: return ParseResult.Invalid(ConfigError.SERVER_INVALID)
            if (normalized == CLEARTEXT_REJECTED) return ParseResult.Invalid(ConfigError.SERVER_NOT_HTTPS)
            // No TOFU: an https server must arrive with at least one pinned anchor. The
            // dev cleartext exception above is the only pinless path.
            if (normalized.startsWith("https://") && pins.isEmpty()) {
                return ParseResult.Invalid(ConfigError.PINS_MISSING)
            }
            return ParseResult.Ok(EnrollmentConfig(normalized, token, pins))
        }

        private fun rawPins(extras: Map<String, Any?>): String? = when (val raw = extras[KEY_PINS]) {
            null -> null
            is String -> raw
            else -> raw.toString()
        }

        private const val CLEARTEXT_REJECTED = "\u0000cleartext"

        /** Returns the canonical base URL (scheme://host[:port][/path], no trailing slash). */
        private fun normalizeServerUrl(raw: String, allowCleartextDev: Boolean): String? {
            if (raw.length > MAX_URL_LENGTH) return null
            val uri = try { URI(raw) } catch (e: URISyntaxException) { return null }
            val scheme = uri.scheme?.lowercase() ?: return null
            val host = uri.host?.lowercase() ?: return null
            if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) return null
            when (scheme) {
                "https" -> Unit
                "http" -> if (!allowCleartextDev || host !in DEV_HOSTS) return CLEARTEXT_REJECTED
                else -> return null
            }
            val port = if (uri.port == -1) "" else ":${uri.port}"
            val p = (uri.rawPath ?: "").trimEnd('/')
            return "$scheme://$host$port$p"
        }

        fun canAcceptUsbProvision(
            isDeviceOwner: Boolean,
            phase: AgentPhase,
            hasCredential: Boolean,
        ): Boolean = isDeviceOwner && !(phase == AgentPhase.ENROLLED && hasCredential)

        fun mask(token: String): String =
            if (token.length <= 4) "****" else token.take(4) + "…(" + token.length + ")"
    }
}

enum class ConfigError {
    SERVER_MISSING, SERVER_INVALID, SERVER_NOT_HTTPS,
    PINS_MISSING, PINS_MALFORMED,
    TOKEN_MISSING, TOKEN_MALFORMED,
}

sealed class ParseResult {
    /** No Cendoryx extras at all: device-owner set without enrollment material. */
    object Missing : ParseResult()
    data class Invalid(val error: ConfigError) : ParseResult()
    data class Ok(val config: EnrollmentConfig) : ParseResult()
}
