package id.cendoryx.agent.core

/**
 * Builds the IPv4+UDP packet that carries a DNS answer back into the tun (T12). Pure, so
 * the three transport bugs found on the emulator stay regression-tested:
 *   - the header checksum must be computed (a zero checksum is dropped by the kernel);
 *   - source/destination IP and port must be swapped (the reply must come FROM the DNS
 *     server address, not from the client's);
 *   - a synthetic NXDOMAIN must be a valid 12-byte DNS header replaying the question id.
 */
object DnsReply {

    /** 20-byte IPv4 header + 8-byte UDP header. */
    const val HEADER_BYTES = 28

    /**
     * Wraps [answer] (`answerLen` bytes) as a UDP reply to the IPv4 [request] packet.
     * Returns null when the inputs cannot form a reply, so callers never write garbage.
     */
    fun build(request: ByteArray, answer: ByteArray, answerLen: Int): ByteArray? {
        if (request.size < HEADER_BYTES || answerLen < 12 || answerLen > answer.size) return null
        val reply = ByteArray(HEADER_BYTES + answerLen)
        reply[0] = request[0] // version + IHL (0x45 for the queries we read)
        reply[2] = ((HEADER_BYTES + answerLen) shr 8).toByte()
        reply[3] = ((HEADER_BYTES + answerLen) and 0xFF).toByte()
        reply[8] = 64.toByte() // ttl
        reply[9] = 17.toByte() // udp
        System.arraycopy(request, 16, reply, 12, 4) // reply src <- request dst
        System.arraycopy(request, 12, reply, 16, 4) // reply dst <- request src
        reply[20] = request[22]; reply[21] = request[23] // reply src port <- request dst port
        reply[22] = request[20]; reply[23] = request[21] // reply dst port <- request src port
        val udpLen = answerLen + 8
        reply[24] = (udpLen shr 8).toByte()
        reply[25] = (udpLen and 0xFF).toByte()
        val checksum = headerChecksum(reply)
        reply[10] = (checksum shr 8).toByte()
        reply[11] = (checksum and 0xFF).toByte()
        System.arraycopy(answer, 0, reply, HEADER_BYTES, answerLen)
        return reply
    }

    /**
     * A 12-byte NXDOMAIN answer for the DNS query starting at [dns] in [request]: same
     * transaction id and question count, QR=1, RCODE=3, no records.
     */
    fun nxDomain(request: ByteArray, dns: Int): ByteArray? {
        if (request.size < dns + 12) return null
        val answer = ByteArray(12)
        answer[0] = request[dns]
        answer[1] = request[dns + 1]
        answer[2] = (request[dns + 2].toInt() and 0x80 or 0x80).toByte() // QR=1, keep RD
        answer[3] = (request[dns + 3].toInt() and 0x01 or 0x03).toByte() // RCODE=3 (NXDOMAIN)
        answer[4] = request[dns + 4]
        answer[5] = request[dns + 5]
        return answer
    }

    /** RFC 791 checksum over the 20-byte IPv4 header, treating the field as zero. */
    fun headerChecksum(header: ByteArray): Int {
        var sum = 0
        var i = 0
        while (i < 20) {
            sum += ((header[i].toInt() and 0xFF) shl 8) or (header[i + 1].toInt() and 0xFF)
            i += 2
        }
        while (sum shr 16 != 0) sum = (sum and 0xFFFF) + (sum shr 16)
        return sum.inv() and 0xFFFF
    }
}
