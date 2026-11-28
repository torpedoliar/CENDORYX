package id.cendoryx.agent.core

import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.util.Base64
import javax.net.ssl.SNIHostName
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLParameters
import javax.net.ssl.X509TrustManager
/**
 * SPKI pinning for the agent↔server transport (ADR 0032 §4). The agent trusts exactly the
 * private Cendoryx CA anchors pinned at provisioning — never the system or user store — so
 * a corporate TLS-inspection proxy or a DNS-hijacked server fails instead of being silently
 * trusted. There is no TOFU and no remote bypass: a wrong pin means a dead connection, and
 * recovery is a new QR.
 *
 * A pin is the base64 SHA-256 of a certificate's DER-encoded SubjectPublicKeyInfo. Any
 * certificate in the presented chain may match (leaf or CA), which is what makes pinning
 * the CA stable across leaf rotation. At most three pins fit — the active anchor plus
 * spares, per the rotation note in ADR 0032 §4.
 */
object PinnedTrust {
    const val MAX_PINS = 3
    const val PIN_BYTES = 32
    private const val MAX_PIN_TEXT = 64

    /** Splits the provisioning extra into validated raw pins; throws on anything malformed. */
    fun parsePins(raw: String?): List<ByteArray> {
        if (raw.isNullOrBlank()) return emptyList()
        val out = ArrayList<ByteArray>(MAX_PINS)
        for (part in raw.split(',')) {
            val text = part.trim()
            if (text.isEmpty()) continue
            if (text.length > MAX_PIN_TEXT) throw IllegalArgumentException("pin is too long")
            val decoded = try {
                Base64.getDecoder().decode(text)
            } catch (e: IllegalArgumentException) {
                try {
                    Base64.getUrlDecoder().decode(text)
                } catch (e2: IllegalArgumentException) {
                    throw IllegalArgumentException("pin is not base64")
                }
            }
            if (decoded.size != PIN_BYTES) throw IllegalArgumentException("pin must be $PIN_BYTES bytes of SHA-256")
            if (out.any { it.contentEquals(decoded) }) continue
            out.add(decoded)
            if (out.size > MAX_PINS) throw IllegalArgumentException("at most $MAX_PINS pins are accepted")
        }
        return out
    }

    /** base64 SHA-256 SPKI of one certificate (the pin format the server must publish). */
    fun pinOf(cert: X509Certificate): String {
        val spki = cert.publicKey.encoded
            ?: throw IllegalArgumentException("certificate carries no encodable public key")
        return Base64.getEncoder().encodeToString(MessageDigest.getInstance("SHA-256").digest(spki))
    }

    /** True when at least one certificate in the chain matches one of the pins. */
    fun verify(chain: Array<X509Certificate>, pins: List<ByteArray>): Boolean = anchorIndex(chain, pins) >= 0

    /** Index of the first chain certificate whose SPKI is pinned, or -1. */
    private fun anchorIndex(chain: Array<X509Certificate>, pins: List<ByteArray>): Int {
        if (pins.isEmpty()) return -1
        chain.forEachIndexed { i, cert ->
            val digest = MessageDigest.getInstance("SHA-256").digest(cert.publicKey.encoded)
            if (pins.any { it.contentEquals(digest) }) return i
        }
        return -1
    }

    /**
     * The real trust decision: a pinned certificate must be present AND the leaf must chain
     * to it cryptographically. Each certificate below the anchor has to be signed by the next
     * one, name it as issuer, and that issuer has to be a CA. Without this, a forged leaf
     * shipped next to the (public) pinned CA certificate would pass — a full MITM.
     */
    fun verifyChain(chain: Array<X509Certificate>, pins: List<ByteArray>): Boolean {
        val anchor = anchorIndex(chain, pins)
        if (anchor < 0) return false
        for (i in 0 until anchor) {
            val subject = chain[i]
            val issuer = chain[i + 1]
            if (subject.issuerX500Principal != issuer.subjectX500Principal) return false
            if (issuer.basicConstraints < 0) return false // the issuer is not a CA
            try {
                subject.verify(issuer.publicKey)
            } catch (e: Exception) {
                return false
            }
        }
        return true
    }

    /**
     * The client certificate the transport may present, parsed from the stored PEM; null
     * while the agent is still on bearer.
     */
    fun clientLeafOf(certPEM: String?): X509Certificate? {
        if (certPEM.isNullOrBlank()) return null
        return try {
            val factory = CertificateFactory.getInstance("X.509")
            factory.generateCertificate(certPEM.byteInputStream()) as? X509Certificate
        } catch (e: Exception) {
            null
        }
    }

    /**
     * An SSLContext whose trust manager accepts only chains matching the pins. The system
     * store is not consulted and certificate expiry is still enforced (an expired pinned
     * leaf fails closed). Null when there are no pins: callers must refuse https then.
     * [keyManagers], when non-null, present a client certificate over mTLS (ADR 0032 §3);
     * [clientLeaf] is that certificate, and the local chain is checked against it because
     * Android validates the client's own chain through checkClientTrusted during the
     * handshake — refusing there aborts every mTLS connection.
     */
    fun sslContext(
        pins: List<ByteArray>,
        keyManagers: Array<javax.net.ssl.KeyManager>? = null,
        clientLeaf: X509Certificate? = null,
    ): SSLContext? {
        val tm = trustManager(pins, clientLeaf) ?: return null
        val context = SSLContext.getInstance("TLS")
        context.init(keyManagers, arrayOf(tm), null)
        return context
    }

    /**
     * TLS parameters for the hand-rolled WSS transport. A pin anchors the CA, not the name,
     * so the certificate must ALSO name the host the URL asked for; without the endpoint
     * identification algorithm that check never runs and a hijacked DNS answer is accepted
     * by any server that holds the (public) pinned CA certificate. SNI is sent for names,
     * never for an IP literal.
     */
    fun identifiedTlsParameters(host: String): SSLParameters {
        val params = SSLParameters()
        params.endpointIdentificationAlgorithm = "HTTPS"
        if (!IPV4.matches(host)) {
            params.serverNames = listOf(SNIHostName(host))
        }
        return params
    }

    /** What the transport used before this fix; kept so the regression test can name it. */
    fun sniOnlyParameters(host: String): SSLParameters {
        val params = SSLParameters()
        if (!IPV4.matches(host)) {
            params.serverNames = listOf(SNIHostName(host))
        }
        return params
    }

    private val IPV4 = Regex("^\\d{1,3}(\\.\\d{1,3}){3}$")

    /** The pin-only trust manager; exposed for JVM tests. Null when there are no pins. */
    fun trustManager(pins: List<ByteArray>, clientLeaf: X509Certificate? = null): X509TrustManager? {
        if (pins.isEmpty()) return null
        return object : X509TrustManager {
            override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) {
                // The agent never serves TLS; this runs only for its OWN mTLS chain. The
                // only client certificate it may present is the one the server issued to
                // this device, matched byte for byte.
                val leaf = clientLeaf ?: throw CertificateException("no client certificate is installed")
                if (chain.isNullOrEmpty() || !chain[0].encoded.contentEquals(leaf.encoded)) {
                    throw CertificateException("client chain does not match the issued certificate")
                }
            }

            override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
                if (chain.isNullOrEmpty()) throw CertificateException("empty certificate chain")
                // Validity is enforced even for pinned anchors: an expired pinned leaf fails
                // closed, and the SPKI read below needs a parseable certificate anyway.
                for (cert in chain) {
                    cert.checkValidity()
                }
                if (!verifyChain(chain, pins)) {
                    throw CertificateException("server chain does not chain to the pinned Cendoryx CA")
                }
            }

            override fun getAcceptedIssuers(): Array<X509Certificate> = arrayOf()
        }
    }
}
