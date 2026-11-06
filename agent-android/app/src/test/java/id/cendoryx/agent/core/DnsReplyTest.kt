package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Regression tests for the DNS reply transport (T12). Each test names the emulator bug it
 * keeps fixed: a zero IPv4 checksum, unswapped addresses/ports, and a malformed NXDOMAIN.
 */
class DnsReplyTest {

    /** A minimal IPv4+UDP DNS query as it arrives from the tun: client 10.255.255.2:40000
     *  -> server 10.255.255.53:53, transaction id 0x1234, question example.com A. */
    private fun query(): ByteArray {
        val pkt = ByteArray(28 + 29)
        pkt[0] = 0x45                       // version 4, IHL 5
        pkt[2] = ((pkt.size) shr 8).toByte(); pkt[3] = (pkt.size and 0xFF).toByte()
        pkt[8] = 64.toByte()                // ttl
        pkt[9] = 17.toByte()                // udp
        pkt[12] = 10; pkt[13] = -1; pkt[14] = -1; pkt[15] = 2      // src 10.255.255.2
        pkt[16] = 10; pkt[17] = -1; pkt[18] = -1; pkt[19] = 53     // dst 10.255.255.53
        pkt[20] = (40000 shr 8).toByte(); pkt[21] = (40000 and 0xFF).toByte()
        pkt[22] = 0; pkt[23] = 53                                  // dst port 53
        pkt[24] = ((29 + 8) shr 8).toByte(); pkt[25] = ((29 + 8) and 0xFF).toByte()
        // DNS header at 28: id 0x1234, flags 0x0100 (RD), qdcount 1
        pkt[28] = 0x12; pkt[29] = 0x34; pkt[30] = 0x01; pkt[31] = 0x00
        pkt[32] = 0x00; pkt[33] = 0x01
        return pkt
    }

    @Test fun replySwapsAddressesAndPorts() {
        val request = query()
        val answer = ByteArray(12) { 0 }
        answer[0] = 0x12; answer[1] = 0x34
        val reply = DnsReply.build(request, answer, 12)
        assertNotNull(reply)
        reply!!
        // Source must be the DNS server (10.255.255.53), destination the client.
        assertEquals(10, reply[12].toInt()); assertEquals(255, reply[13].toInt() and 0xFF)
        assertEquals(255, reply[14].toInt() and 0xFF); assertEquals(53, reply[15].toInt() and 0xFF)
        assertEquals(10, reply[16].toInt()); assertEquals(255, reply[17].toInt() and 0xFF)
        assertEquals(255, reply[18].toInt() and 0xFF); assertEquals(2, reply[19].toInt() and 0xFF)
        // Source port must be 53, destination 40000.
        assertEquals(0, reply[20].toInt()); assertEquals(53, reply[21].toInt() and 0xFF)
        assertEquals(40000, ((reply[22].toInt() and 0xFF) shl 8) or (reply[23].toInt() and 0xFF))
    }

    @Test fun replyCarriesAValidHeaderChecksum() {
        val reply = DnsReply.build(query(), ByteArray(12), 12)!!
        // The kernel drops a tun packet whose header checksum is wrong; verifying the
        // checksum over the whole header must yield zero, exactly like the kernel does.
        assertEquals(0, DnsReply.headerChecksum(reply))
    }

    @Test fun replyLengthsAndPayload() {
        val answer = ByteArray(40) { 0xAB.toByte() }
        val reply = DnsReply.build(query(), answer, 40)!!
        assertEquals(28 + 40, reply.size)
        assertEquals(28 + 40, ((reply[2].toInt() and 0xFF) shl 8) or (reply[3].toInt() and 0xFF))
        assertEquals(40 + 8, ((reply[24].toInt() and 0xFF) shl 8) or (reply[25].toInt() and 0xFF))
        assertEquals(0xAB.toByte(), reply[28])
        assertEquals(0xAB.toByte(), reply[67])
    }

    @Test fun nxDomainReplaysTheTransactionId() {
        val request = query()
        val answer = DnsReply.nxDomain(request, 28)!!
        assertEquals(0x12.toByte(), answer[0])
        assertEquals(0x34.toByte(), answer[1])
        // QR set, RCODE 3 (NXDOMAIN), question count replayed.
        assertTrue(answer[2].toInt() and 0x80 != 0)
        assertEquals(3, answer[3].toInt() and 0x0F)
        assertEquals(request[32], answer[4])
        assertEquals(request[33], answer[5])
    }

    @Test fun refusesGarbageWithoutWriting() {
        assertNull(DnsReply.build(ByteArray(10), ByteArray(12), 12))
        assertNull(DnsReply.build(query(), ByteArray(12), 11))
        assertNull(DnsReply.nxDomain(ByteArray(20), 28))
    }
}
