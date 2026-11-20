package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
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
