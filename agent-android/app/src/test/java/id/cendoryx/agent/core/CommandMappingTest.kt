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
        assertEquals(CommandAction.Ring, CommandMapping.actionFor(command("ring")))
        assertEquals(CommandAction.Wipe, CommandMapping.actionFor(command("wipe")))
    }

    @Test fun resetPasswordMapsAndNeverPrintsThePassword() {
        val ok = CommandMapping.actionFor(AgentCommand("r", "reset_password", mapOf("password" to "4821"), null))
        assertEquals(CommandAction.ResetPassword("4821"), ok)
        assertEquals(false, ok.toString().contains("4821"))
        val short = CommandMapping.actionFor(AgentCommand("r", "reset_password", mapOf("password" to "12"), null))
        assertEquals(true, short is CommandAction.Unsupported)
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
    private fun installPayload(overrides: Map<String, Any?> = emptyMap()): Map<String, Any?> =
        mapOf(
            "release_id" to "11111111-1111-4111-8111-111111111111",
            "package" to "com.example.app",
            "version_code" to 42,
            "sha256" to "a".repeat(64),
            "size_bytes" to 1024,
            "url" to "/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk",
        ) + overrides

    @Test fun mapsInstallAppWithEveryTrustedField() {
        val action = CommandMapping.actionFor(command("install_app", installPayload())) as CommandAction.InstallApp
        assertEquals("11111111-1111-4111-8111-111111111111", action.releaseId)
        assertEquals("com.example.app", action.packageName)
        assertEquals(42L, action.versionCode)
        assertEquals("a".repeat(64), action.sha256)
        assertEquals(1024L, action.sizeBytes)
        assertEquals("/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk", action.url)
    }

    @Test fun pushFileMapsTheUploadResponseVerbatim() {
        val action = CommandMapping.actionFor(command("push_file", mapOf(
            "name" to "config.txt",
            "sha256" to "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
            "size_bytes" to 128,
            "url" to "/v1/agent/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        )))
        assertEquals(CommandAction.PushFile("config.txt", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 128, "/v1/agent/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), action)
    }

    @Test fun malformedPushFileNeverExecutes() {
        // A path separator in the name would write outside the agent storage.
        assertTrue(CommandMapping.actionFor(command("push_file", mapOf(
            "name" to "../escape.txt", "sha256" to "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "size_bytes" to 1,
            "url" to "/v1/agent/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"))) is CommandAction.Unsupported)
        // A wrong digest or a foreign URL shape is refused too.
        assertTrue(CommandMapping.actionFor(command("push_file", mapOf(
            "name" to "ok.txt", "sha256" to "zz", "size_bytes" to 1,
            "url" to "/v1/agent/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"))) is CommandAction.Unsupported)
        assertTrue(CommandMapping.actionFor(command("push_file", mapOf(
            "name" to "ok.txt", "sha256" to "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "size_bytes" to 1,
            "url" to "/etc/passwd"))) is CommandAction.Unsupported)
    }

    @Test fun uninstallAppMapsASingleWellFormedPackage() {
        val action = CommandMapping.actionFor(command("uninstall_app", mapOf("package" to "com.example.old")))
        assertEquals(CommandAction.UninstallApp("com.example.old"), action)
    }

    @Test fun malformedUninstallAppNeverExecutes() {
        // Extra fields would smuggle data past the server's shape check on an older server.
        val extra = CommandMapping.actionFor(command("uninstall_app", mapOf("package" to "com.a", "url" to "x")))
        assertTrue(extra is CommandAction.Unsupported)
        // No package, no removal.
        val empty = CommandMapping.actionFor(command("uninstall_app", emptyMap()))
        assertTrue(empty is CommandAction.Unsupported)
        val long = CommandMapping.actionFor(command("uninstall_app", mapOf("package" to "x".repeat(201))))
        assertTrue(long is CommandAction.Unsupported)
    }

    @Test fun clearAppDataMapsASingleWellFormedPackage() {
        val action = CommandMapping.actionFor(command("clear_app_data", mapOf("package" to "com.symbol.datawedge")))
        assertEquals(CommandAction.ClearAppData("com.symbol.datawedge"), action)
    }

    @Test fun malformedClearAppDataNeverExecutes() {
        val extra = CommandMapping.actionFor(command("clear_app_data", mapOf("package" to "com.symbol.datawedge", "url" to "x")))
        assertTrue(extra is CommandAction.Unsupported)
        val empty = CommandMapping.actionFor(command("clear_app_data", emptyMap()))
        assertTrue(empty is CommandAction.Unsupported)
        val blank = CommandMapping.actionFor(command("clear_app_data", mapOf("package" to "   ")))
        assertTrue(blank is CommandAction.Unsupported)
        val long = CommandMapping.actionFor(command("clear_app_data", mapOf("package" to "x".repeat(201))))
        assertTrue(long is CommandAction.Unsupported)
    }

    @Test fun remoteSessionMapsValidPayloadAndRejectsMalformed() {
        val ok = CommandMapping.actionFor(
            command("remote_session", mapOf("session_id" to "11111111-1111-4111-8111-111111111111", "max_idle_seconds" to 300)),
        )
        assertEquals(CommandAction.RemoteSession("11111111-1111-4111-8111-111111111111", 300), ok)

        assertTrue(CommandMapping.actionFor(command("remote_session", mapOf("session_id" to "bad", "max_idle_seconds" to 300))) is CommandAction.Unsupported)
        assertTrue(CommandMapping.actionFor(command("remote_session", mapOf("session_id" to "11111111-1111-4111-8111-111111111111", "max_idle_seconds" to 5))) is CommandAction.Unsupported)
        assertTrue(CommandMapping.actionFor(command("remote_session", emptyMap())) is CommandAction.Unsupported)
    }

    @Test fun malformedInstallAppNeverExecutes() {
        val cases = listOf(
            installPayload(mapOf("release_id" to "")),
            installPayload(mapOf("package" to " ")),
            installPayload(mapOf("sha256" to "not-a-hash")),
            installPayload(mapOf("sha256" to "a".repeat(63))),
            installPayload(mapOf("url" to "https://evil.example/apk")),
            installPayload(mapOf("url" to "/v1/agent/apps/not-a-uuid/apk")),
            installPayload(mapOf("version_code" to 0)),
            installPayload(mapOf("size_bytes" to 0)),
            installPayload(mapOf("size_bytes" to CommandMapping.MAX_APK_BYTES + 1)),
            installPayload().minus("package"),
        )
        for (payload in cases) {
            val action = CommandMapping.actionFor(command("install_app", payload))
            assertTrue("payload $payload must not execute", action is CommandAction.Unsupported)
        }
    }

    @Test fun resumeKioskMapsToResumeKioskAction() {
        assertEquals(CommandAction.ResumeKiosk, CommandMapping.actionFor(command("resume_kiosk")))
    }
}
