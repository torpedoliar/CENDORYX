package id.cendoryx.agent.sync

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.io.ByteArrayInputStream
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
 * StrongBox is preferred and falls back to the TEE when the device lacks it; the actual
 * level is homework to the server later — this object never claims which level it got.
 */
object DeviceKeyStore {
    private const val KEYSTORE = "AndroidKeyStore"
    const val ALIAS = "cdx_device_key_v1"

    private fun keystore(): KeyStore = KeyStore.getInstance(KEYSTORE).apply { load(null) }

    /** EC P-256 key pair, generated once and reused. Returns public + signing key. */
    fun ensureKey(): Pair<PublicKey, PrivateKey> {
        val ks = keystore()
        if (ks.containsAlias(ALIAS)) {
            val entry = ks.getEntry(ALIAS, null) as KeyStore.PrivateKeyEntry
            return entry.certificate.publicKey to entry.privateKey
        }
        val kpg = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE)
        val spec = KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256)
            .setUserAuthenticationRequired(false) // perangkat shift tanpa pemilik layar kunci
            .build()
        kpg.initialize(spec)
        val kp = kpg.generateKeyPair()
        return kp.public to kp.private
    }

    /** Associates the server-issued client certificate (PEM chain) with the Keystore key. */
    fun installClientCertificate(certPEM: String) {
        val ks = keystore()
        require(ks.containsAlias(ALIAS)) { "device key must exist before a certificate is installed" }
        val entry = ks.getEntry(ALIAS, null) as KeyStore.PrivateKeyEntry
        val chain = parseChain(certPEM)
        ks.setKeyEntry(ALIAS, entry.privateKey, null, chain)
    }

    /**
     * A KeyManager that presents the installed client certificate. Null while the agent is
     * still on bearer (nothing to present) — the caller must not hand null to a
     * REQUIRED-client-auth listener, only to an if-given one.
     */
    fun keyManagers(): Array<KeyManager>? {
        val ks = keystore()
        if (!ks.containsAlias(ALIAS)) return null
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