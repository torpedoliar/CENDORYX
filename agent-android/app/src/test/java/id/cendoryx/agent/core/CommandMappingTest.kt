package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class CommandMappingTest {
    private fun command(type: String, payload: Map<String, Any?> = emptyMap()) =
        AgentCommand("c-1", type, payload, null)

    @Test fun mapsTheFourMvpCommands() {
        assertEquals(CommandAction.ShowMessage("halo"), CommandMapping.actionFor(command("message", mapOf("text" to "halo"))))
        assertEquals(CommandAction.Lock, CommandMapping.actionFor(command("lock")))
        assertEquals(CommandAction.Reboot, CommandMapping.actionFor(command("reboot")))
        assertEquals(CommandAction.Wipe, CommandMapping.actionFor(command("wipe")))
    }

    @Test fun trimsMessageAndCapsItsLength() {
        val padded = CommandMapping.actionFor(command("message", mapOf("text" to "  halo  ")))
        assertEquals(CommandAction.ShowMessage("halo"), padded)
        val long = "x".repeat(CommandMapping.MAX_MESSAGE_CHARS + 50)
        val truncated = CommandMapping.actionFor(command("message", mapOf("text" to long))) as CommandAction.ShowMessage
        assertEquals(CommandMapping.MAX_MESSAGE_CHARS, truncated.text.length)
    }

    @Test fun messageWithoutTextIsAckedAsUnsupported() {
        for (payload in listOf(emptyMap(), mapOf("text" to ""), mapOf("text" to "   "), mapOf("text" to 42))) {
            val action = CommandMapping.actionFor(command("message", payload))
            assertTrue("payload $payload must not execute", action is CommandAction.Unsupported)
        }
    }

    @Test fun unknownTypeBecomesUnsupportedWithSanitisedReason() {
        val unknown = CommandMapping.actionFor(command("nuke")) as CommandAction.Unsupported
        assertTrue(unknown.reason.contains("unsupported command type"))
        assertTrue(unknown.reason.contains("nuke"))
        val weird = CommandMapping.actionFor(command("nuke\n\u0000<script>")) as CommandAction.Unsupported
        assertTrue(weird.reason.contains("unknown"))
        assertTrue(weird.reason.none { it == '\n' || it == '<' })
    }

    @Test fun ackSucceededCarriesNoReason() {
        assertEquals("succeeded", AckOutcome.Succeeded.result)
        assertNull(AckOutcome.Succeeded.reason)
    }

    @Test fun failedReasonIsCollapsedCappedAndNeverBlank() {
        val multiline = AckOutcome.failed("line one\n\tline   two")
        assertEquals("line one line two", multiline.reason)
        assertEquals(AckOutcome.UNKNOWN_FAILURE, AckOutcome.failed("   ").reason)
        val long = AckOutcome.failed("x".repeat(AckOutcome.MAX_REASON_CHARS + 100))
        assertEquals(AckOutcome.MAX_REASON_CHARS, long.reason!!.length)
    }

    @Test fun ackRejectsAnUnknownResult() {
        var threw = false
        try {
            AckOutcome("maybe", null)
        } catch (e: IllegalArgumentException) {
            threw = true
        }
        assertTrue(threw)
    }

    @Test fun commandToStringHidesMessageText() {
        val rendered = command("message", mapOf("text" to "rahasia")).toString()
        assertTrue(rendered.contains("message"))
        assertTrue("payload text must not be logged", !rendered.contains("rahasia"))
    }
}
