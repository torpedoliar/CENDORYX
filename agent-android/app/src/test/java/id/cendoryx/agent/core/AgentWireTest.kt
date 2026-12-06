package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

class AgentWireTest {
    private val server = "https://mdm.example.co.id"
    private val credential = "cred_abc"
    private val userAgent = "CendoryxAgent/0.2.0-agent-loop"
    private val facts = HeartbeatFacts(batteryPercent = 88, storageFreeBytes = 1_234_567_890L, agentVersion = "0.2.0-agent-loop")

    @Test fun heartbeatPostsFactsWithBearer() {
        val request = AgentWire.heartbeat(server, credential, facts, userAgent)
        assertEquals("POST", request.method)
        assertEquals("https://mdm.example.co.id/v1/agent/heartbeat", request.url)
        assertEquals("Bearer cred_abc", request.headers["Authorization"])
        assertEquals(userAgent, request.headers["User-Agent"])
        val body = Json.parseObject(request.body)
        assertEquals(88L, body["battery_percent"])
        assertEquals(1_234_567_890L, body["storage_free_bytes"])
        assertEquals("0.2.0-agent-loop", body["agent_version"])
        assertFalse("the credential must never enter the body", request.body.contains(credential))
        assertFalse("the credential must never enter the URL", request.url.contains(credential))
    }

    @Test fun heartbeatSendsNullsForFactsItCannotRead() {
        val request = AgentWire.heartbeat(server, credential, HeartbeatFacts(null, null, "0.2.0"), userAgent)
        val body = Json.parseObject(request.body)
        assertTrue(body.containsKey("battery_percent"))
        assertNull(body["battery_percent"])
        assertTrue(body.containsKey("storage_free_bytes"))
        assertNull(body["storage_free_bytes"])
    }

    @Test fun heartbeatIncludesPolicyVersionSeenOnlyWhenKnown() {
        val request = AgentWire.heartbeat(server, credential, facts.copy(policyVersionSeen = 12L), userAgent)
        assertEquals(12L, Json.parseObject(request.body)["policy_version_seen"])
        val absent = AgentWire.heartbeat(server, credential, facts, userAgent)
        assertFalse(Json.parseObject(absent.body).containsKey("policy_version_seen"))
    }

    @Test fun heartbeatIncludesAgentCapabilitiesWhenPresent() {
        val request = AgentWire.heartbeat(
            server,
            credential,
            facts.copy(agentCapabilities = listOf("kiosk_categories_v1")),
            userAgent,
        )
        assertEquals(listOf("kiosk_categories_v1"), Json.parseObject(request.body)["agent_capabilities"])
    }

    @Test fun policyFetchParsesRulesAnd204MeansNoPolicy() {
        val request = AgentWire.fetchPolicy(server, credential, userAgent)
        assertEquals("GET", request.method)
        assertEquals("$server/v1/agent/policy", request.url)
        val body = """{"policy_id":"p1","version":7,"published_at":"2026-11-02T10:00:00Z","rules":{"kiosk":true}}"""
        val parsed = AgentWire.interpretPolicy(HttpResponse(200, body))
        assertTrue(parsed is AgentResponse.Success)
        assertEquals(7L, (parsed as AgentResponse.Success).value?.version)
        assertTrue(AgentWire.interpretPolicy(HttpResponse(204, "")) is AgentResponse.Success)
        assertEquals(null, (AgentWire.interpretPolicy(HttpResponse(204, "")) as AgentResponse.Success).value)
        val negative = """{"policy_id":"p1","version":-1,"published_at":"2026-11-02T10:00:00Z","rules":{}}"""
        assertTrue(AgentWire.interpretPolicy(HttpResponse(200, negative)) is AgentResponse.Rejected)
    }

    @Test fun claimIsABodylessGetWithTheLimit() {
        val request = AgentWire.claimCommands(server, credential, 5, userAgent)
        assertEquals("GET", request.method)
        assertEquals("https://mdm.example.co.id/v1/agent/commands?limit=5", request.url)
        assertEquals("", request.body)
        assertEquals("Bearer cred_abc", request.headers["Authorization"])
    }

    @Test fun claimRejectsAnImpossibleLimit() {
        for (limit in listOf(0, -1, AgentWire.MAX_COMMAND_LIMIT + 1)) {
            var threw = false
            try {
                AgentWire.claimCommands(server, credential, limit, userAgent)
            } catch (e: IllegalArgumentException) {
                threw = true
            }
            assertTrue("limit $limit must be rejected", threw)
        }
    }

    @Test fun ackPostsResultAndReasonToTheCommandPath() {
        val request = AgentWire.ack(server, credential, "c-1", AckOutcome.failed("device owner required"), userAgent)
        assertEquals("POST", request.method)
        assertEquals("https://mdm.example.co.id/v1/agent/commands/c-1/ack", request.url)
        val body = Json.parseObject(request.body)
        assertEquals("failed", body["result"])
        assertEquals("device owner required", body["reason"])
    }

    @Test fun successfulAckOmitsTheReason() {
        val request = AgentWire.ack(server, credential, "c-1", AckOutcome.Succeeded, userAgent)
        val body = Json.parseObject(request.body)
        assertEquals("succeeded", body["result"])
        assertFalse(body.containsKey("reason"))
    }

    @Test fun commandIdIsPercentEncodedIntoThePath() {
        val request = AgentWire.ack(server, credential, "a b/c", AckOutcome.Succeeded, userAgent)
        assertEquals("https://mdm.example.co.id/v1/agent/commands/a%20b%2Fc/ack", request.url)
    }

    @Test fun encodePathSegmentLeavesUuidAndPlainIdsAlone() {
        assertEquals("7b0c1f6e-9d2a-4c1e-9f00-1a2b3c4d5e6f", AgentWire.encodePathSegment("7b0c1f6e-9d2a-4c1e-9f00-1a2b3c4d5e6f"))
        assertEquals("cmd_1.2~3-4", AgentWire.encodePathSegment("cmd_1.2~3-4"))
        assertEquals("", AgentWire.encodePathSegment(""))
    }

    @Test fun parsesCommandsWithPayloadAndExpiry() {
        val body = "{\"commands\":[" +
            "{\"id\":\"c-1\",\"type\":\"message\",\"payload\":{\"text\":\"halo\"},\"created_at\":\"2026-11-02T10:00:00Z\",\"expires_at\":\"2026-11-03T10:00:00Z\"}," +
            "{\"id\":\"c-2\",\"type\":\"lock\",\"payload\":{}}" +
            "]}"
        val commands = AgentWire.parseCommands(body)
        assertEquals(2, commands.size)
        assertEquals("c-1", commands[0].id)
        assertEquals("message", commands[0].type)
        assertEquals("halo", commands[0].payload["text"])
        assertEquals(Instant.parse("2026-11-03T10:00:00Z").toEpochMilli(), commands[0].expiresAtEpochMs)
        assertEquals("c-2", commands[1].id)
        assertTrue(commands[1].payload.isEmpty())
        assertNull(commands[1].expiresAtEpochMs)
    }

    @Test fun skipsEntriesWithoutIdOrTypeAndToleratesMissingPayload() {
        val body = "{\"commands\":[" +
            "{\"type\":\"lock\"}," +
            "{\"id\":\"c-2\"}," +
            "{\"id\":\"c-3\",\"type\":\"lock\",\"payload\":null}" +
            "]}"
        val commands = AgentWire.parseCommands(body)
        assertEquals(1, commands.size)
        assertEquals("c-3", commands.single().id)
        assertTrue(commands.single().payload.isEmpty())
    }

    @Test fun malformedCommandBodyIsRejectedRatherThanRetried() {
        val rejection = AgentWire.interpretCommands(HttpResponse(200, "not json"))
        assertTrue(rejection is AgentResponse.Rejected)
        assertTrue(AgentWire.interpretCommands(HttpResponse(200, "{}")) is AgentResponse.Rejected)
    }

    @Test fun heartbeatStatusClassification() {
        assertTrue(AgentWire.interpretHeartbeat(HttpResponse(200, "{}")) is AgentResponse.Success)
        for (status in listOf(401, 403, 404, 410)) {
            assertEquals(AgentResponse.Unauthorized(status), AgentWire.interpretHeartbeat(HttpResponse(status, "")))
        }
        for (status in listOf(408, 429, 500, 503)) {
            assertTrue(AgentWire.interpretHeartbeat(HttpResponse(status, "")) is AgentResponse.Retryable)
        }
        assertTrue(AgentWire.interpretHeartbeat(HttpResponse(400, "")) is AgentResponse.Rejected)
    }

    @Test fun claimStatusClassification() {
        assertTrue(AgentWire.interpretCommands(HttpResponse(200, "{\"commands\":[]}")) is AgentResponse.Success)
        assertEquals(AgentResponse.Unauthorized(401), AgentWire.interpretCommands(HttpResponse(401, "")))
        assertTrue(AgentWire.interpretCommands(HttpResponse(503, "")) is AgentResponse.Retryable)
        assertTrue(AgentWire.interpretCommands(HttpResponse(404, "")) is AgentResponse.Rejected)
    }

    @Test fun ackStatusClassification() {
        val confirmed = AgentWire.interpretAck(
            HttpResponse(200, "{\"id\":\"c-1\",\"device_id\":\"dev-1\",\"status\":\"succeeded\"}"),
        )
        assertEquals(AgentResponse.Success(AckReceipt("c-1", "dev-1", "succeeded")), confirmed)
        val receipt = (confirmed as AgentResponse.Success).value
        assertTrue(receipt.confirmsSucceeded("c-1", "dev-1"))
        assertFalse(receipt.confirmsSucceeded("c-2", "dev-1"))
        assertFalse(receipt.confirmsSucceeded("c-1", "dev-2"))

        val failedAck = AgentWire.interpretAck(
            HttpResponse(200, "{\"id\":\"c-1\",\"device_id\":\"dev-1\",\"status\":\"failed\"}"),
        )
        assertTrue(failedAck is AgentResponse.Success)
        assertFalse((failedAck as AgentResponse.Success).value.confirmsSucceeded("c-1", "dev-1"))

        val emptyObj = AgentWire.interpretAck(HttpResponse(200, "{}"))
        assertEquals(AgentResponse.Success(AckReceipt()), emptyObj)
        assertFalse((emptyObj as AgentResponse.Success).value.confirmsSucceeded("c-1", "dev-1"))

        assertTrue(AgentWire.interpretAck(HttpResponse(200, "")) is AgentResponse.Rejected)
        assertTrue(AgentWire.interpretAck(HttpResponse(200, "not-json")) is AgentResponse.Rejected)
        assertEquals(AgentResponse.Rejected(404, "HTTP 404"), AgentWire.interpretAck(HttpResponse(404, "")))
        assertEquals(AgentResponse.Rejected(409, "HTTP 409"), AgentWire.interpretAck(HttpResponse(409, "")))
        assertEquals(AgentResponse.Unauthorized(401), AgentWire.interpretAck(HttpResponse(401, "")))
        assertTrue(AgentWire.interpretAck(HttpResponse(429, "")) is AgentResponse.Retryable)
        assertTrue(AgentWire.interpretAck(HttpResponse(400, "")) is AgentResponse.Rejected)
    }

    @Test fun timestampsParseRfc3339AndGarbageBecomesNull() {
        assertEquals(Instant.parse("2026-11-03T10:00:00Z").toEpochMilli(), AgentWire.parseTimestampMs("2026-11-03T10:00:00Z"))
        assertEquals(Instant.parse("2026-11-03T17:00:00+07:00").toEpochMilli(), AgentWire.parseTimestampMs("2026-11-03T17:00:00+07:00"))
        assertNull(AgentWire.parseTimestampMs(null))
        assertNull(AgentWire.parseTimestampMs(""))
        assertNull(AgentWire.parseTimestampMs("kemarin"))
    }
    @Test fun heartbeatCarriesVersionCodeAndParsesTheUpdate() {
        val request = AgentWire.heartbeat(server, credential, HeartbeatFacts(
            batteryPercent = 50, storageFreeBytes = 1, agentVersion = "0.2.0",
            agentVersionCode = 2,
        ), userAgent)
        assertTrue(request.body.contains("agent_version_code"))
        assertTrue(request.body.contains("2"))

        val replyJson = """{"status":"ok","device_mode":"shared_login","agent_update_required":true,
            "agent_update":{"release_id":"11111111-1111-4111-8111-111111111111","package":"id.cendoryx.agent",
            "version_code":3,"sha256":"${"b".repeat(64)}","size_bytes":2048,"url":"/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk"}}"""
        val reply = AgentWire.interpretHeartbeat(HttpResponse(200, replyJson))
        require(reply is AgentResponse.Success)
        val update = reply.value.agentUpdate
        requireNotNull(update)
        assertEquals(3L, update.versionCode)
        assertEquals("id.cendoryx.agent", update.packageName)
        assertEquals("/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk", update.url)
    }

    @Test fun aBrokenUpdatePayloadIsIgnoredNotInstalled() {
        val reply = AgentWire.interpretHeartbeat(HttpResponse(200,
            """{"status":"ok","agent_update":{"release_id":"short","package":"x","version_code":3,"sha256":"zz","size_bytes":1,"url":"nope"}}"""))
        require(reply is AgentResponse.Success)
        assertNull(reply.value.agentUpdate)
    }

    @Test fun heartbeatSerializesSdkIntAndSupportedAbisAndPolicyParsesKioskPrerequisites() {
        val req = AgentWire.heartbeat(
            "https://mdm.example",
            "cred",
            HeartbeatFacts(
                batteryPercent = 88,
                storageFreeBytes = 2_000_000L,
                agentVersion = "0.4.0",
                agentCapabilities = listOf("kiosk_categories_v1", "kiosk_prereq_install_v1"),
                sdkInt = 33,
                supportedAbis = listOf("arm64-v8a", "armeabi-v7a"),
            ),
            "CendoryxAgent/0.4.0",
        )
        assertTrue(req.body.contains("\"sdk_int\":33"))
        assertTrue(req.body.contains("\"supported_abis\":[\"arm64-v8a\",\"armeabi-v7a\"]"))
        assertTrue(req.body.contains("kiosk_prereq_install_v1"))

        val policyJson = """
            {
              "policy_id": "p-1",
              "version": 9,
              "published_at": "2026-12-03T00:00:00Z",
              "rules": {"kiosk": {"items": [{"type": "package", "package": "com.sli.qc"}]}},
              "kiosk_prerequisites": [
                {
                  "release_id": "11111111-1111-4111-8111-111111111111",
                  "for_type": "package",
                  "package": "com.sli.qc",
                  "category": "",
                  "version_code": 42,
                  "sha256": "${"a".repeat(64)}",
                  "size_bytes": 4096,
                  "signing_cert_sha256": "${"b".repeat(64)}",
                  "min_sdk": 26,
                  "url": "/v1/agent/apps/11111111-1111-4111-8111-111111111111/apk",
                  "approved": true
                },
                {
                  "release_id": "22222222-2222-4222-8222-222222222222",
                  "for_type": "category",
                  "package": "com.sli.revoked",
                  "category": "scanner",
                  "version_code": 7,
                  "sha256": "${"c".repeat(64)}",
                  "size_bytes": 2048,
                  "signing_cert_sha256": "${"d".repeat(64)}",
                  "url": "",
                  "approved": false
                }
              ]
            }
        """.trimIndent()
        val parsed = AgentWire.interpretPolicy(HttpResponse(200, policyJson))
        require(parsed is AgentResponse.Success)
        val pol = requireNotNull(parsed.value)
        assertEquals(2, pol.kioskPrerequisites.size)
        assertEquals(true, pol.kioskPrerequisites[0].approved)
        assertEquals(26, pol.kioskPrerequisites[0].minSdk)
        assertEquals(false, pol.kioskPrerequisites[1].approved)
        assertEquals("", pol.kioskPrerequisites[1].url)
    }

    @Test fun heartbeatIncludesKioskPauseRemainingMsWhenSet() {
        val paused = AgentWire.heartbeat(server, credential, facts.copy(kioskPauseRemainingMs = 900_000L), userAgent)
        assertEquals(900_000L, Json.parseObject(paused.body)["kiosk_pause_remaining_ms"])

        val unpaused = AgentWire.heartbeat(server, credential, facts.copy(kioskPauseRemainingMs = 0L), userAgent)
        val unpausedBody = Json.parseObject(unpaused.body)
        assertTrue(unpausedBody.containsKey("kiosk_pause_remaining_ms"))
        assertEquals(0L, unpausedBody["kiosk_pause_remaining_ms"])

        val omitted = AgentWire.heartbeat(server, credential, facts, userAgent)
        assertFalse(Json.parseObject(omitted.body).containsKey("kiosk_pause_remaining_ms"))
    }
}
