package id.cendoryx.agent.core

import java.io.BufferedInputStream
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.DataInputStream
import java.io.EOFException
import java.io.IOException
import java.io.OutputStream
import java.net.InetSocketAddress
import java.net.Socket
import java.net.URI
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import java.util.concurrent.atomic.AtomicBoolean
import javax.net.ssl.SNIHostName
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory
import kotlin.concurrent.thread

/**
 * Minimal RFC 6455 WebSocket client over raw JDK Socket / SSLSocket (pinned TLS + mTLS) so
 * the Android agent stays dependency-free and offline-buildable.
 */
class WsClient private constructor(
    private val socket: Socket,
    private val input: DataInputStream,
    private val output: OutputStream,
    private val onBinary: (ByteArray) -> Unit,
    private val onClosed: (String) -> Unit,
) : Closeable {

    private val writeLock = Any()
    private val closed = AtomicBoolean(false)
    private val rand = SecureRandom()

    init {
        thread(isDaemon = true, name = "CendoryxWsReader") {
            readLoop()
        }
    }

    fun sendBinary(payload: ByteArray) {
        writeFrame(0x02, payload)
    }

    fun sendPing() {
        writeFrame(0x09, ByteArray(0))
    }

    private fun writeFrame(opcode: Int, payload: ByteArray) {
        if (closed.get()) throw IOException("websocket closed")
        val mask = ByteArray(4).also { rand.nextBytes(it) }
        val len = payload.size
        val header = when {
            len < 126 -> byteArrayOf((0x80 or opcode).toByte(), (0x80 or len).toByte())
            len <= 0xFFFF -> byteArrayOf(
                (0x80 or opcode).toByte(),
                (0x80 or 126).toByte(),
                ((len ushr 8) and 0xFF).toByte(),
                (len and 0xFF).toByte(),
            )
            else -> {
                val b = ByteBuffer.allocate(10)
                b.put((0x80 or opcode).toByte())
                b.put((0x80 or 127).toByte())
                b.putLong(len.toLong())
                b.array()
            }
        }
        val masked = payload.copyOf()
        for (i in masked.indices) {
            masked[i] = (masked[i].toInt() xor mask[i % 4].toInt()).toByte()
        }
        synchronized(writeLock) {
            if (closed.get()) throw IOException("websocket closed")
            output.write(header)
            output.write(mask)
            if (masked.isNotEmpty()) output.write(masked)
            output.flush()
        }
    }

    private fun readLoop() {
        var reason = "eof"
        try {
            var fragOp = 0
            val fragBuf = ByteArrayOutputStream()
            while (!closed.get()) {
                val b0 = input.readUnsignedByte()
                val b1 = input.readUnsignedByte()
                val fin = (b0 and 0x80) != 0
                val op = b0 and 0x0F
                val isMasked = (b1 and 0x80) != 0
                val len7 = b1 and 0x7F
                val lenLong: Long = when (len7) {
                    126 -> input.readUnsignedShort().toLong()
                    127 -> input.readLong()
                    else -> len7.toLong()
                }
                if (lenLong < 0 || lenLong > MAX_INCOMING_BYTES) {
                    reason = "frame_too_large"
                    break
                }
                val mask = if (isMasked) ByteArray(4).also { input.readFully(it) } else null
                val data = ByteArray(lenLong.toInt())
                input.readFully(data)
                if (mask != null) {
                    for (i in data.indices) {
                        data[i] = (data[i].toInt() xor mask[i % 4].toInt()).toByte()
                    }
                }
                when (op) {
                    0x08 -> {
                        reason = "peer_closed"
                        break
                    }
                    0x09 -> runCatching { writeFrame(0x0A, data) }
                    0x0A -> Unit
                    0x01, 0x02 -> {
                        fragBuf.reset()
                        fragOp = op
                        fragBuf.write(data)
                        if (fin) {
                            val full = fragBuf.toByteArray()
                            fragBuf.reset()
                            fragOp = 0
                            onBinary(full)
                        }
                    }
                    0x00 -> {
                        if (fragOp == 0) {
                            reason = "protocol_error"
                            break
                        }
                        if (fragBuf.size() + data.size > MAX_INCOMING_BYTES) {
                            reason = "frame_too_large"
                            break
                        }
                        fragBuf.write(data)
                        if (fin) {
                            val full = fragBuf.toByteArray()
                            fragBuf.reset()
                            fragOp = 0
                            onBinary(full)
                        }
                    }
                }
            }
        } catch (_: EOFException) {
            reason = "eof"
        } catch (e: IOException) {
            reason = e.message ?: "io_error"
        } finally {
            closeInternal(sendClose = false, reason = reason)
        }
    }

    override fun close() {
        closeInternal(sendClose = true, reason = "local_close")
    }

    private fun closeInternal(sendClose: Boolean, reason: String) {
        if (!closed.compareAndSet(false, true)) return
        if (sendClose) {
            runCatching {
                val closePayload = byteArrayOf(0x03, 0xE8.toByte()) // 1000
                val mask = ByteArray(4).also { rand.nextBytes(it) }
                val masked = closePayload.copyOf().apply {
                    for (i in indices) this[i] = (this[i].toInt() xor mask[i % 4].toInt()).toByte()
                }
                synchronized(writeLock) {
                    output.write(byteArrayOf(0x88.toByte(), 0x82.toByte()))
                    output.write(mask)
                    output.write(masked)
                    output.flush()
                }
            }
        }
        runCatching { socket.close() }
        onClosed(reason)
    }

    companion object {
        private const val WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
        private const val MAX_INCOMING_BYTES = 2 * 1024 * 1024 + 4096

        fun connect(
            url: String,
            bearerToken: String?,
            sslSocketFactory: SSLSocketFactory?,
            onBinary: (ByteArray) -> Unit,
            onClosed: (String) -> Unit,
        ): WsClient {
            val uri = URI(url)
            val isTls = uri.scheme.equals("https", true) || uri.scheme.equals("wss", true)
            val port = if (uri.port > 0) uri.port else if (isTls) 443 else 80
            val host = uri.host ?: throw IOException("missing host in $url")
            val path = (uri.rawPath ?: "/") + (uri.rawQuery?.let { "?$it" } ?: "")

            val rawSock = Socket()
            rawSock.connect(InetSocketAddress(host, port), 10_000)
            val sock: Socket = if (isTls) {
                val factory = sslSocketFactory ?: throw IOException("TLS socket factory required for $url")
                val tlsSock = factory.createSocket(rawSock, host, port, true) as SSLSocket
                val params = tlsSock.sslParameters
                if (!host.matches(Regex("^\\d+\\.\\d+\\.\\d+\\.\\d+$"))) {
                    params.serverNames = listOf(SNIHostName(host))
                }
                tlsSock.sslParameters = params
                tlsSock.startHandshake()
                tlsSock
            } else {
                rawSock
            }

            sock.soTimeout = 0
            val keyBytes = ByteArray(16).also { SecureRandom().nextBytes(it) }
            val wsKey = Base64.getEncoder().encodeToString(keyBytes)
            val req = StringBuilder()
                .append("GET ").append(path).append(" HTTP/1.1\r\n")
                .append("Host: ").append(host).append(":").append(port).append("\r\n")
                .append("Upgrade: websocket\r\n")
                .append("Connection: Upgrade\r\n")
                .append("Sec-WebSocket-Key: ").append(wsKey).append("\r\n")
                .append("Sec-WebSocket-Version: 13\r\n")
            if (!bearerToken.isNullOrBlank()) {
                req.append("Authorization: Bearer ").append(bearerToken).append("\r\n")
            }
            req.append("\r\n")

            val out = sock.getOutputStream()
            out.write(req.toString().toByteArray(Charsets.US_ASCII))
            out.flush()

            val inp = DataInputStream(BufferedInputStream(sock.getInputStream()))
            @Suppress("DEPRECATION")
            val statusLine = inp.readLine() ?: throw IOException("unexpected EOF reading handshake")
            if (!statusLine.startsWith("HTTP/1.1 101") && !statusLine.startsWith("HTTP/1.0 101")) {
                sock.close()
                throw IOException("websocket upgrade refused: $statusLine")
            }
            var acceptGot: String? = null
            while (true) {
                @Suppress("DEPRECATION")
                val line = inp.readLine() ?: throw IOException("unexpected EOF in headers")
                if (line.isEmpty()) break
                val colon = line.indexOf(':')
                if (colon > 0 && line.substring(0, colon).trim().equals("Sec-WebSocket-Accept", ignoreCase = true)) {
                    acceptGot = line.substring(colon + 1).trim()
                }
            }
            val expectedAccept = Base64.getEncoder().encodeToString(
                MessageDigest.getInstance("SHA-1").digest((wsKey + WS_GUID).toByteArray(Charsets.US_ASCII)),
            )
            if (acceptGot != expectedAccept) {
                sock.close()
                throw IOException("invalid Sec-WebSocket-Accept header")
            }
            return WsClient(sock, inp, out, onBinary, onClosed)
        }
    }
}
