package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Rekey alternates two Keystore aliases so a failed renewal never destroys the identity. */
class KeyAliasesTest {
    @Test fun alternatesBetweenTheTwoAliases() {
        val a = KeyAliases.DEFAULT
        val b = KeyAliases.next(a)
        assertNotEquals(a, b)
        assertEquals(a, KeyAliases.next(b))
        assertEquals(KeyAliases.A, a)
        assertEquals(KeyAliases.B, b)
    }

    @Test fun unknownActiveFallsBackToTheOtherAlias() {
        assertTrue(KeyAliases.next("something-else") == KeyAliases.A || KeyAliases.next("something-else") == KeyAliases.B)
    }
}
