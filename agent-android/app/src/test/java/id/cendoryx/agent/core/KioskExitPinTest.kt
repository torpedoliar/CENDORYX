package id.cendoryx.agent.core

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.Base64

class KioskExitPinTest {
    private fun hex(s: String) = s.chunked(2).map { it.toInt(16).toByte() }.toByteArray()

    /** RFC 7914 §11 / common PBKDF2-HMAC-SHA256 vector: P="password", S="salt", c=1, dkLen=32. */
    @Test fun derivationMatchesThePublishedVector() {
        val got = KioskExitPin.derive("password", "salt".toByteArray(), 1, 32)
        assertArrayEquals(hex("120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"), got)
    }

    @Test fun matchesOnlyTheRightPin() {
        val salt = ByteArray(16) { it.toByte() }
        val pin = KioskExitPin(salt, KioskExitPin.derive("4821", salt, 100_000, 32), 100_000)
        assertTrue(pin.matches("4821"))
        assertFalse(pin.matches("4822"))
        assertFalse(pin.matches(""))
        assertFalse(pin.toString().contains("4821"))
    }

    @Test fun parsesTheWireShapeAndRefusesWeakOrMalformed() {
        val enc = Base64.getEncoder()
        val wire = mapOf("salt" to enc.encodeToString(ByteArray(16)), "hash" to enc.encodeToString(ByteArray(32)), "iterations" to 120_000L)
        assertEquals(120_000, KioskExitPin.parse(wire)!!.iterations)
        assertNull(KioskExitPin.parse(wire + ("iterations" to 1000L)))
        assertNull(KioskExitPin.parse(wire + ("salt" to "AAEC")))
        assertNull(KioskExitPin.parse("1234"))
    }

    @Test fun fiveMissesLockThePromptForFiveMinutes() {
        var t = ExitPinThrottle()
        repeat(4) { t = t.afterFailure(1_000) }
        assertFalse(t.locked(1_000))
        t = t.afterFailure(1_000)
        assertTrue(t.locked(1_000 + ExitPinThrottle.LOCK_MS - 1))
        assertFalse(t.locked(1_000 + ExitPinThrottle.LOCK_MS))
    }
}
