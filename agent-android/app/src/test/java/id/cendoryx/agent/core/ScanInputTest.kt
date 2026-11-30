package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Scan-first Shift Login: scanner broadcasts become a clean Employee ID candidate. */
class ScanInputTest {
    private fun from(vararg pairs: Pair<String, String?>): String? {
        val map = mapOf(*pairs)
        return ScanInput.employeeIdFrom { map[it] }
    }

    @Test fun readsZebraDataWedgeExtra() {
        assertEquals("EMP-11003", from("com.symbol.datawedge.data_string" to "EMP-11003"))
    }

    @Test fun readsHoneywellAndGenericExtras() {
        assertEquals("EMP-2", from("data" to "EMP-2"))
        assertEquals("EMP-3", from("barcode" to "EMP-3"))
    }

    @Test fun zebraWinsWhenSeveralExtrasArrive() {
        assertEquals("Z", from("barcode" to "G", "com.symbol.datawedge.data_string" to "Z", "data" to "H"))
    }

    @Test fun stripsScannerFramingAndBlanks() {
        assertEquals("EMP-11003", from("data" to "  EMP-11003\r\n"))
        assertEquals("EMP-7", from("data" to "\u001DEMP-7\u0004"))
    }

    @Test fun blankOrMissingIsNull() {
        assertNull(from())
        assertNull(from("data" to " \n "))
    }

    @Test fun cleanedValuePassesShiftValidation() {
        val id = from("data" to "EMP-11003\n")!!
        assertEquals(mapOf("operator" to "EMP-11003"), ShiftEvents.loginPayload(id))
    }
}

/**
 * The scanner broadcast is delivered by an exported receiver, so ANY app on the handset can
 * send it. A name in the payload is not proof of who sent it, so a cross-app scan must be
 * confirmed by the person at the device before it changes the shift (design task 13).
 */
class ScanInputTrustTest {
    @Test fun thePromptNamesWhatWillHappen() {
        val text = ScanInput.confirmationText("EMP-42")
        assertTrue("the operator must see the ID they are confirming", text.contains("EMP-42"))
    }
}
