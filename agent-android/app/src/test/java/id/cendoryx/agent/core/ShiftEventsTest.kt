package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** The payload contract the server's shift whitelist expects (ADR 0009). */
class ShiftEventsTest {
    @Test fun loginPayloadCarriesTheEmployeeId() {
        assertEquals(mapOf("operator" to "E-1042"), ShiftEvents.loginPayload("E-1042"))
    }

    @Test fun logoutPayloadReferencesTheLogin() {
        val payload = ShiftEvents.logoutPayload("11111111-1111-4111-8111-111111111111")
        assertEquals("11111111-1111-4111-8111-111111111111", payload["session_client_event_id"])
    }

    @Test fun invalidInputsAreRefusedBeforeQueueing() {
        var failed = false
        try { ShiftEvents.loginPayload(" ") } catch (e: IllegalArgumentException) { failed = true }
        assertTrue(failed)
        failed = false
        try { ShiftEvents.logoutPayload("") } catch (e: IllegalArgumentException) { failed = true }
        assertTrue(failed)
        // The server references the login by UUID: a non-UUID logout would be rejected
        // forever, wedging the pair.
        failed = false
        try { ShiftEvents.logoutPayload("not-a-uuid") } catch (e: IllegalArgumentException) { failed = true }
        assertTrue(failed)
    }
}
