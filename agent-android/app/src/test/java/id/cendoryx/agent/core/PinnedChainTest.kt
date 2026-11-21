package id.cendoryx.agent.core

import org.bouncycastle.asn1.x500.X500Name
import org.bouncycastle.asn1.x509.BasicConstraints
import org.bouncycastle.asn1.x509.Extension
import org.bouncycastle.cert.jcajce.JcaX509CertificateConverter
import org.bouncycastle.cert.jcajce.JcaX509v3CertificateBuilder
import org.bouncycastle.operator.jcajce.JcaContentSignerBuilder
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.math.BigInteger
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.Date

/**
 * The pinned trust manager must check the chain, not just look for a pinned key in it: a
 * forged leaf sent next to the real (public) CA certificate is the classic pinning bypass.
 */
class PinnedChainTest {
    private fun keys(): KeyPair = KeyPairGenerator.getInstance("EC").apply { initialize(256) }.generateKeyPair()

    private fun cert(subject: String, subjectKeys: KeyPair, issuer: String, issuerKeys: KeyPair, ca: Boolean): X509Certificate {
        val now = System.currentTimeMillis()
        val b = JcaX509v3CertificateBuilder(
            X500Name("CN=$issuer"), BigInteger.valueOf(now), Date(now - 60_000), Date(now + 86_400_000),
            X500Name("CN=$subject"), subjectKeys.public,
        )
        b.addExtension(Extension.basicConstraints, true, if (ca) BasicConstraints(0) else BasicConstraints(false))
        val signer = JcaContentSignerBuilder("SHA256withECDSA").build(issuerKeys.private)
        return JcaX509CertificateConverter().getCertificate(b.build(signer))
    }

    private val caKeys = keys()
    private val ca = cert("Cendoryx CA", caKeys, "Cendoryx CA", caKeys, ca = true)
    private val pins = PinnedTrust.parsePins(PinnedTrust.pinOf(ca))

    @Test fun realLeafSignedByThePinnedCaIsAccepted() {
        val leafKeys = keys()
        val leaf = cert("mdm.example", leafKeys, "Cendoryx CA", caKeys, ca = false)
        assertTrue(PinnedTrust.verifyChain(arrayOf(leaf, ca), pins))
        PinnedTrust.trustManager(pins)!!.checkServerTrusted(arrayOf(leaf, ca), "ECDHE_ECDSA")
    }

    @Test fun forgedLeafNextToTheRealCaIsRefused() {
        val attacker = keys()
        // Claims the CA as issuer, but is signed by the attacker's own key.
        val forged = cert("mdm.example", attacker, "Cendoryx CA", attacker, ca = false)
        assertTrue("the pinned key IS in the chain", PinnedTrust.verify(arrayOf(forged, ca), pins))
        assertFalse(PinnedTrust.verifyChain(arrayOf(forged, ca), pins))
        assertThrows(CertificateException::class.java) {
            PinnedTrust.trustManager(pins)!!.checkServerTrusted(arrayOf(forged, ca), "ECDHE_ECDSA")
        }
    }

    @Test fun leafSignedByANonCaIsRefused() {
        val leafKeys = keys()
        val notCa = cert("Cendoryx CA", caKeys, "Cendoryx CA", caKeys, ca = false)
        val leaf = cert("mdm.example", leafKeys, "Cendoryx CA", caKeys, ca = false)
        val notCaPins = PinnedTrust.parsePins(PinnedTrust.pinOf(notCa))
        assertFalse(PinnedTrust.verifyChain(arrayOf(leaf, notCa), notCaPins))
    }

    @Test fun chainWithoutThePinnedCaIsRefused() {
        val otherKeys = keys()
        val other = cert("Other CA", otherKeys, "Other CA", otherKeys, ca = true)
        val leaf = cert("mdm.example", keys(), "Other CA", otherKeys, ca = false)
        assertFalse(PinnedTrust.verifyChain(arrayOf(leaf, other), pins))
    }
}
