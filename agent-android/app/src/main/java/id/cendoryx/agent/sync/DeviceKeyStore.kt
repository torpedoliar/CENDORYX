package id.cendoryx.agent.sync

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyProperties
import java.io.ByteArrayInputStream
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.PublicKey
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import javax.net.ssl.KeyManager
import javax.net.ssl.KeyManagerFactory

/**
 * The device's non-exportable EC P-256 signing key (ADR 0032 §2). The key lives in
 * AndroidKeyStore and never leaves it; BouncyCastle only assembles the CSR around the
 * public half. After enrollment issues a client certificate, the same key presents it over
 * mTLS as the device identity.
 *
 * StrongBox is preferred and falls back to the TEE when unavailable; [keySecurityLevel]
 * reports what the platform actually gave us, and that claim is what the server records.
 */
object DeviceKeyStore {
    private const val KEYSTORE = "AndroidKeyStore"
    /** Default alias; the active one can be one of [id.cendoryx.agent.core.KeyAliases]. */
    const val ALIAS = "cdx_device_key_v1"

    private fun keystore(): KeyStore = KeyStore.getInstance(KEYSTORE).apply { load(null) }

    /**
     * EC P-256 key pair, generated once and reused. [attestationChallenge], when present,
     * is baked into the key so the attestation certificate proves this key was created for
     * that server-issued nonce (ADR 0032 §2).
     */
    fun ensureKey(attestationChallenge: ByteArray? = null, alias: String = ALIAS): Pair<PublicKey, PrivateKey> {
        val ks = keystore()
        if (ks.containsAlias(alias)) {
            val entry = ks.getEntry(alias, null) as KeyStore.PrivateKeyEntry
            return entry.certificate.publicKey to entry.privateKey
        }
        // StrongBox first where the platform offers it (API 28+); any failure falls back to
        // the TEE-backed keystore, which every Android 8+ device has.
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            try {
                val kp = generate(strongBox = true, challenge = attestationChallenge, alias = alias)
                return kp.public to kp.private
            } catch (e: Exception) {
                // fall through
            }
        }
        val kp = generate(strongBox = false, challenge = attestationChallenge, alias = alias)
        return kp.public to kp.private
    }

    /** Replaces the key entirely, e.g. before a fresh enrollment that must be attested. */
    fun deleteKey(alias: String = ALIAS) {
        val ks = keystore()
        if (ks.containsAlias(alias)) ks.deleteEntry(alias)
    }

    /** The attestation certificate chain (leaf + intermediates) as PEM, or null. */
    fun attestationChainPEM(alias: String = ALIAS): String? {
        val ks = keystore()
        val chain = ks.getCertificateChain(alias) ?: return null
        if (chain.isEmpty()) return null
        val sb = StringBuilder()
        for (cert in chain) {
            val body = android.util.Base64.encodeToString(cert.encoded, android.util.Base64.NO_WRAP)
            sb.append("-----BEGIN CERTIFICATE-----\n")
            // Wrap at 64 characters so the PEM is conventional.
            var i = 0
            while (i < body.length) {
                val end = minOf(i + 64, body.length)
                sb.append(body, i, end).append('\n')
                i = end
            }
            sb.append("-----END CERTIFICATE-----\n")
        }
        return sb.toString()
    }

    private fun generate(strongBox: Boolean, challenge: ByteArray?, alias: String): java.security.KeyPair {
        val builder = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            // The two consumers of this key need different digests, and omitting either
            // breaks it at runtime: Conscrypt signs the TLS handshake's CertificateVerify
            // with the pre-hashed transcript via NONEwithECDSA (so the key must authorize
            // DIGEST_NONE), while the CSR is signed as SHA256withECDSA in Java. An
            // unrestricted key ends up authorized for NONE only on this Keymaster, and a
            // SHA-256-only key aborts every mTLS handshake — both seen on the TC22 as
            // KeyStoreException "Incompatible digest" (Keystore code -13).
            .setDigests(
                KeyProperties.DIGEST_NONE,
                KeyProperties.DIGEST_SHA256,
                KeyProperties.DIGEST_SHA384,
                KeyProperties.DIGEST_SHA512,
                KeyProperties.DIGEST_SHA1,
            )
            .setUserAuthenticationRequired(false) // perangkat shift tanpa pemilik layar kunci
        if (challenge != null) builder.setAttestationChallenge(challenge)
        if (strongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) builder.setIsStrongBoxBacked(true)
        val kpg = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE)
        kpg.initialize(builder.build())
        return kpg.generateKeyPair()
    }

    /**
     * The hardware level the platform reports for the device key: software,
     * trusted_environment or strong_box. Null when it cannot be determined; the server
     * records it as a client claim, never as proof (ADR 0032 §1).
     */
    fun keySecurityLevel(alias: String = ALIAS): String? {
        val ks = keystore()
        if (!ks.containsAlias(alias)) return null
        val key = (ks.getEntry(alias, null) as? KeyStore.PrivateKeyEntry)?.privateKey ?: return null
        return try {
            val info = KeyFactory.getInstance(key.algorithm, KEYSTORE).getKeySpec(key, KeyInfo::class.java) as KeyInfo
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                when (info.securityLevel) {
                    KeyProperties.SECURITY_LEVEL_SOFTWARE -> "software"
                    KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT -> "trusted_environment"
                    KeyProperties.SECURITY_LEVEL_STRONGBOX -> "strong_box"
                    else -> null
                }
            } else {
                // getSecurityLevel is API 31+; below that the boolean is the best signal, and
                // it cannot distinguish StrongBox from the TEE.
                if (info.isInsideSecureHardware) "trusted_environment" else "software"
            }
        } catch (e: Exception) {
            null
        }
    }

    /** Associates the server-issued client certificate (PEM chain) with the Keystore key. */
    fun installClientCertificate(certPEM: String, alias: String = ALIAS) {
        val ks = keystore()
        require(ks.containsAlias(alias)) { "device key must exist before a certificate is installed" }
        val entry = ks.getEntry(alias, null) as KeyStore.PrivateKeyEntry
        val chain = parseChain(certPEM)
        ks.setKeyEntry(alias, entry.privateKey, null, chain)
    }

    /**
     * A KeyManager that presents the installed client certificate. Null while the agent is
     * still on bearer (nothing to present).
     */
    fun keyManagers(alias: String = ALIAS): Array<KeyManager>? {
        val ks = keystore()
        if (!ks.containsAlias(alias)) return null
        val kmf = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm())
        kmf.init(ks, null)
        return kmf.keyManagers
    }

    private fun parseChain(certPEM: String): Array<X509Certificate> {
        val factory = CertificateFactory.getInstance("X.509")
        val certs = factory.generateCertificates(ByteArrayInputStream(certPEM.toByteArray(Charsets.UTF_8)))
        return certs.map { it as X509Certificate }.toTypedArray()
    }
}