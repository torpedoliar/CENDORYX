package id.cendoryx.agent.store

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import id.cendoryx.agent.core.EventOutbox
import java.security.GeneralSecurityException
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Encrypts the outbox file with its own AndroidKeyStore AES key — separate from the
 * credential key on purpose (agent-v1 §8: the outbox is a different secret class, and
 * re-keying one must not re-key the other). The ciphertext format matches [SecureStore]:
 * base64(iv).base64(ciphertext), one line per event.
 *
 * Same honest threat model as [SecureStore]: app-private storage plus a non-exportable key
 * keeps the events out of plaintext dumps and backups; a rooted device can still decrypt.
 */
class KeystoreOutboxCipher : EventOutbox.OutboxCipher {
    override fun encrypt(plain: String): String = try {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val ciphertext = cipher.doFinal(plain.toByteArray(Charsets.UTF_8))
        Base64.encodeToString(cipher.iv, Base64.NO_WRAP) + "." +
            Base64.encodeToString(ciphertext, Base64.NO_WRAP)
    } catch (e: GeneralSecurityException) {
        // Fail hard (agent-v1 §8): a stored empty line would read back as nothing and the
        // event — possibly a custody login — would be silently lost. The outbox rejects
        // empty output, the shift marker rolls back, and the operator sees the failure.
        Log.w(TAG, "outbox encryption failed; refusing to store the event unreadable", e)
        throw e
    }

    override fun decrypt(stored: String): String {
        val parts = stored.split('.')
        if (parts.size != 2) return ""
        return try {
            val iv = Base64.decode(parts[0], Base64.NO_WRAP)
            val ciphertext = Base64.decode(parts[1], Base64.NO_WRAP)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(GCM_TAG_BITS, iv))
            String(cipher.doFinal(ciphertext), Charsets.UTF_8)
        } catch (e: GeneralSecurityException) {
            Log.w(TAG, "an outbox line could not be decrypted; dropping it")
            ""
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "an outbox line was malformed; dropping it")
            ""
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
        const val ANDROID_KEYSTORE = "AndroidKeyStore"
        const val ALIAS = "cendoryx_agent_outbox_v1"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
        const val GCM_TAG_BITS = 128
        const val TAG = "CendoryxOutboxCipher"
        val KEY_LOCK = Any()
    }
}
