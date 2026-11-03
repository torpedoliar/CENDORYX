package id.cendoryx.agent.core

import org.bouncycastle.asn1.x500.X500Name
import org.bouncycastle.asn1.x509.SubjectPublicKeyInfo
import org.bouncycastle.jce.provider.BouncyCastleProvider
import org.bouncycastle.operator.jcajce.JcaContentVerifierProviderBuilder
import org.bouncycastle.pkcs.PKCS10CertificationRequest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.KeyPairGenerator
import java.security.Security
import java.security.spec.ECGenParameterSpec

/** The PKCS#10 builder must produce a well-formed, self-consistent request for the same key. */
class Pkcs10Test {
    companion object {
        init {
            // BC assembles/verifies the CSR in tests; it is not a runtime Android provider.
            if (Security.getProvider("BC") == null) {
                Security.addProvider(BouncyCastleProvider())
            }
        }
    }

    private fun ecKeyPair(): Pair<java.security.PublicKey, java.security.PrivateKey> {
        val kpg = KeyPairGenerator.getInstance("EC")
        kpg.initialize(ECGenParameterSpec("secp256r1"))
        val kp = kpg.generateKeyPair()
        return kp.public to kp.private
    }

    @Test fun buildsAValidCsrForTheSameKey() {
        val (pub, priv) = ecKeyPair()
        val der = Pkcs10.build("00000000-0000-0000-0000-00000000abcd", pub, priv)
        val csr = PKCS10CertificationRequest(der)
        assertEquals(X500Name("CN=00000000-0000-0000-0000-00000000abcd"), csr.subject)
        assertTrue(
            "CSR signature must verify",
            csr.isSignatureValid(JcaContentVerifierProviderBuilder().build(csr.subjectPublicKeyInfo)),
        )
        // The embedded SPKI is byte-for-byte the key we handed the builder.
        assertEquals(SubjectPublicKeyInfo.getInstance(pub.encoded), csr.subjectPublicKeyInfo)
    }

    @Test fun rejectsBlankSubject() {
        val (pub, priv) = ecKeyPair()
        var threw = false
        try {
            Pkcs10.build("  ", pub, priv)
        } catch (e: IllegalArgumentException) {
            threw = true
        }
        assertTrue(threw)
    }
}