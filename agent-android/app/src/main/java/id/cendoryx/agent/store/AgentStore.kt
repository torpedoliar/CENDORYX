package id.cendoryx.agent.store

import android.content.Context
import id.cendoryx.agent.core.EnrollmentConfig

/**
 * App-private SharedPreferences, excluded from backup. NOTE: the enrollment token
 * is stored unencrypted for now; moving it to an Android Keystore-backed store is
 * an open item in ADR 0030.
 */
class AgentStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences("cendoryx_agent", Context.MODE_PRIVATE)

    fun saveConfig(config: EnrollmentConfig) {
        prefs.edit()
            .putString(KEY_SERVER, config.serverUrl)
            .putString(KEY_TOKEN, config.token)
            .remove(KEY_ERROR)
            .apply()
    }

    fun saveConfigError(code: String) { prefs.edit().putString(KEY_ERROR, code).apply() }

    fun config(): EnrollmentConfig? {
        val s = prefs.getString(KEY_SERVER, null) ?: return null
        val t = prefs.getString(KEY_TOKEN, null) ?: return null
        return EnrollmentConfig(s, t)
    }

    fun configError(): String? = prefs.getString(KEY_ERROR, null)
    fun deviceId(): String? = prefs.getString(KEY_DEVICE_ID, null)

    private companion object {
        const val KEY_SERVER = "server_url"
        const val KEY_TOKEN = "enrollment_token"
        const val KEY_ERROR = "config_error"
        const val KEY_DEVICE_ID = "device_id"
    }
}
