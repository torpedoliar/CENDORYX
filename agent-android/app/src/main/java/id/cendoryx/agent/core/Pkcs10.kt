package id.cendoryx.agent.core

import org.bouncycastle.asn1.x500.X500Name
import org.bouncycastle.asn1.x509.SubjectPublicKeyInfo
import org.bouncycastle.operator.jcajce.JcaContentSignerBuilder
import org.bouncycastle.pkcs.PKCS10CertificationRequestBuilder
import java.security.PrivateKey
import java.security.PublicKey

/**
 * Builds a PKCS#10 Certification Request for one device's EC P-256 key (ADR 0032 §2).
 * The private key never leaves its provider: on Android it is a non-exportable
 * AndroidKeyStore key and only drives the `SHA256withECDSA` signature; BouncyCastle is
 * used purely to assemble the ASN.1 structure, exactly as ADR 0032 §2 prescribes.
 */
object Pkcs10 {
    private const val SIGNATURE_ALGORITHM = "SHA256withECDSA"

    /**
     * @param subjectCN the certificate Common Name — the device id, so no personal data
     *   enters the subject.
     * @param signer the private key object that signs the request. On Android this is the
     *   Keystore-backed key; on the JVM (tests) a software EC key.
     */
    fun build(subjectCN: String, publicKey: PublicKey, signer: PrivateKey): ByteArray {
        require(subjectCN.isNotBlank()) { "subject CN is required" }
        val builder = PKCS10CertificationRequestBuilder(
            X500Name("CN=" + subjectCN),
            SubjectPublicKeyInfo.getInstance(publicKey.encoded),
        )
        val contentSigner = JcaContentSignerBuilder(SIGNATURE_ALGORITHM).build(signer)
        return builder.build(contentSigner).encoded
    }
}