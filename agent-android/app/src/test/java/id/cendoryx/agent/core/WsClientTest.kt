package id.cendoryx.agent.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.DataInputStream
import java.io.EOFException
import java.net.ServerSocket
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread

class WsClientTest {
    @Test fun connectsMaskedSendsBinaryAndClosesCleanly() {
        val server = ServerSocket(0)
        val gotMasked = CountDownLatch(1)
        var capturedPayload: ByteArray? = null
        var clientUsedMask = false

        val srvThread = thread(isDaemon = true) {
            server.use { ss ->
                ss.accept().use { sock ->
                    val input = DataInputStream(sock.getInputStream())
                    val out = sock.getOutputStream()
                    val headers = StringBuilder()
                    while (true) {
                        @Suppress("DEPRECATION")
                        val line = input.readLine() ?: break
                        headers.append(line).append("\r\n")
                        if (line.isEmpty()) break
                    }
                    val key = Regex("Sec-WebSocket-Key:\\s*(\\S+)", RegexOption.IGNORE_CASE)
                        .find(headers)?.groupValues?.get(1).orEmpty()
                    val accept = Base64.getEncoder().encodeToString(
                        MessageDigest.getInstance("SHA-1")
                            .digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray()),
                    )
                    out.write(
                        ("HTTP/1.1 101 Switching Protocols\r\n" +
                            "Upgrade: websocket\r\nConnection: Upgrade\r\n" +
                            "Sec-WebSocket-Accept: $accept\r\n\r\n").toByteArray(),
                    )
                    out.flush()

                    // Read first masked binary frame from WsClient
                    val b0 = input.readUnsignedByte()
                    val b1 = input.readUnsignedByte()
                    clientUsedMask = (b1 and 0x80) != 0
                    val len = when (val p = b1 and 0x7F) {
                        126 -> input.readUnsignedShort()
                        else -> p
                    }
                    assertEquals(0x82, b0) // FIN + binary
                    val mask = ByteArray(4).also { input.readFully(it) }
                    val data = ByteArray(len).also { input.readFully(it) }
                    for (i in data.indices) data[i] = (data[i].toInt() xor mask[i % 4].toInt()).toByte()
                    capturedPayload = data
                    gotMasked.countDown()

                    // Echo unmasked binary frame back then wait close
                    out.write(byteArrayOf(0x82.toByte(), data.size.toByte()) + data)
                    out.flush()
                    try {
                        val closeB0 = input.readUnsignedByte()
                        assertEquals(0x88, closeB0)
                    } catch (_: EOFException) {
                    }
                }
            }
        }

        val url = "http://127.0.0.1:${server.localPort}/v1/agent/remote-sessions/sid-1/ws"
        val received = mutableListOf<ByteArray>()
        val gotEcho = CountDownLatch(1)
        val client = WsClient.connect(
            url = url,
            bearerToken = "tok-1",
            sslSocketFactory = null,
            onBinary = {
                received += it
                gotEcho.countDown()
            },
            onClosed = {},
        )
        val sample = byteArrayOf(1, 2, 3, 4, 5)
        client.sendBinary(sample)
        assertTrue(gotMasked.await(3, TimeUnit.SECONDS))
        assertTrue(clientUsedMask)
        assertArrayEquals(sample, capturedPayload)
        assertTrue(gotEcho.await(3, TimeUnit.SECONDS))
        assertArrayEquals(sample, received.single())
        client.close()
        srvThread.join(1000)
    }
}
