package id.cendoryx.agent.store

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import java.security.GeneralSecurityException
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Secret storage without a third-party dependency: an AES-256-GCM key that lives in the
 * Android Keystore (non-exportable, app-UID only) encrypts each value individually, and the
 * ciphertext goes into app-private SharedPreferences (backup already excluded, see
 * `data_extraction_rules`).
 *
 * Honest threat model (ADR 0035): this keeps the enrollment token and device credential out of
 * plaintext prefs, adb bug-report file dumps and backup images. It does **not** protect against
 * a rooted device or a compromised app UID — the Keystore will decrypt for that UID. Binding
 * the key to hardware attestation and replacing the bearer with an mTLS certificate is
 * ADR 0032's job. No user-authentication binding on purpose: shift devices (ADR 0009) have no
 * single owner to authenticate.
 */
class SecureStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    @Synchronized
    fun put(key: String, value: String) {
        prefs.edit().putString(key, encrypt(value)).apply()
    }

    @Synchronized
    fun get(key: String): String? {
        val stored = prefs.getString(key, null) ?: return null
        val plain = decrypt(stored)
        if (plain == null) {
            // Never leave an undecryptable blob behind: the caller treats null as "absent"
            // and the agent re-enrolls instead of failing forever.
            prefs.edit().remove(key).apply()
        }
        return plain
    }

    @Synchronized
    fun remove(key: String) {
        prefs.edit().remove(key).apply()
    }

    private fun encrypt(plain: String): String {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val ciphertext = cipher.doFinal(plain.toByteArray(Charsets.UTF_8))
        return Base64.encodeToString(cipher.iv, Base64.NO_WRAP) + "." +
            Base64.encodeToString(ciphertext, Base64.NO_WRAP)
    }

    private fun decrypt(stored: String): String? {
        val parts = stored.split('.')
        if (parts.size != 2) return null
        return try {
            val iv = Base64.decode(parts[0], Base64.NO_WRAP)
            val ciphertext = Base64.decode(parts[1], Base64.NO_WRAP)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(GCM_TAG_BITS, iv))
            String(cipher.doFinal(ciphertext), Charsets.UTF_8)
        } catch (e: GeneralSecurityException) {
            Log.w(TAG, "a stored secret could not be decrypted; dropping it")
            null
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "a stored secret was malformed; dropping it")
            null
        }
    }

    private fun key(): SecretKey = synchronized(KEY_LOCK) {
        val keyStore = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        (keyStore.getEntry(ALIAS, null) as? KeyStore.SecretKeyEntry)?.let { return it.secretKey }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        generator.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .setUserAuthenticationRequired(false)
                .build(),
        )
        generator.generateKey()
    }

    private companion object {
        const val PREFS = "cendoryx_agent_secure"
        const val ANDROID_KEYSTORE = "AndroidKeyStore"
        const val ALIAS = "cendoryx_agent_secrets_v1"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
        const val GCM_TAG_BITS = 128
        const val TAG = "CendoryxSecureStore"

        /** One lock for the whole process: two AgentStore instances must not mint the key twice. */
        val KEY_LOCK = Any()
    }
}