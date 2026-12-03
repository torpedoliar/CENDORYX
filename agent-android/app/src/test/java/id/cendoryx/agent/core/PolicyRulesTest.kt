package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The rule parser that turns a published policy's `rules` object into enforceable plans. */
class PolicyRulesTest {
    @Test fun parsesEverySupportedRule() {
        val parsed = PolicyRules.parse(
            mapOf(
                "camera" to mapOf<String, Any?>("disabled" to true),
                "install" to mapOf<String, Any?>("unknown_sources_blocked" to true),
                "kiosk" to mapOf<String, Any?>("allowlist" to listOf("com.example.kiosk", "com.launcher")),
                "password" to mapOf<String, Any?>("quality" to "numeric", "min_length" to 4L),
            ),
        )
        assertEquals(4, parsed.rules.size)
        assertTrue(parsed.complete)
        assertEquals(CameraRule(true), parsed.rules[0])
        assertEquals(InstallRule(true), parsed.rules[1])
        assertEquals(KioskRule(listOf("com.example.kiosk", "com.launcher")), parsed.rules[2])
        assertEquals(PasswordRule("numeric", 4), parsed.rules[3])
    }

    @Test fun parsesTheAppBlocklist() {
        val parsed = PolicyRules.parse(mapOf("apps" to mapOf("blocked" to listOf("com.game", " com.video "))))
        assertTrue(parsed.complete)
        assertEquals(AppsRule(listOf("com.game", "com.video")), parsed.rules.single())
        val bad = PolicyRules.parse(mapOf("apps" to mapOf("blocked" to "com.game")))
        assertEquals("apps", bad.unsupported.single().rule)
    }

    @Test fun anEmptyPolicyParsesToNothingAndIsComplete() {
        val parsed = PolicyRules.parse(emptyMap())
        assertTrue(parsed.rules.isEmpty())
        assertTrue(parsed.complete)
    }

    @Test fun unknownRulesAreUnsupportedNotFatal() {
        val parsed = PolicyRules.parse(mapOf("probe" to true, "camera" to mapOf<String, Any?>("disabled" to false)))
        assertEquals(1, parsed.rules.size)
        assertEquals(listOf(UnsupportedRule("probe", "unknown rule")), parsed.unsupported)
        assertFalse(parsed.complete)
    }

    @Test fun malformedPayloadsAreUnsupportedWithAReason() {
        val parsed = PolicyRules.parse(
            mapOf(
                "camera" to "yes",
                "install" to mapOf<String, Any?>("blocked" to true),
                "kiosk" to mapOf<String, Any?>("allowlist" to "com.a"),
                "password" to mapOf<String, Any?>("quality" to "unguessable"),
                "password2" to mapOf<String, Any?>("quality" to "none", "min_length" to 4L),
            ),
        )
        assertTrue(parsed.rules.isEmpty())
        assertEquals(5, parsed.unsupported.size)
        assertTrue(parsed.unsupported.any { it.rule == "camera" && it.reason.contains("not an object") })
        assertTrue(parsed.unsupported.any { it.rule == "install" && it.reason.contains("unknown_sources_blocked") })
        assertTrue(parsed.unsupported.any { it.rule == "kiosk" && it.reason.contains("allowlist") })
        assertTrue(parsed.unsupported.any { it.rule == "password" && it.reason.contains("quality") })
        // "password2" is an unknown name, not a second password rule.
        assertTrue(parsed.unsupported.any { it.rule == "password2" })
    }

    @Test fun passwordLengthBoundsAndNoneConflict() {
        val tooBig = PolicyRules.parse(mapOf("password" to mapOf<String, Any?>("quality" to "numeric", "min_length" to 65L)))
        assertTrue(tooBig.rules.isEmpty() && tooBig.unsupported.size == 1)
        val conflicting = PolicyRules.parse(mapOf("password" to mapOf<String, Any?>("quality" to "none", "min_length" to 4L)))
        assertTrue(conflicting.rules.isEmpty() && conflicting.unsupported.size == 1)
        val valid = PolicyRules.parse(mapOf("password" to mapOf<String, Any?>("quality" to "none")))
        assertEquals(PasswordRule("none", null), valid.rules.single())
    }

    @Test fun anEmptyKioskAllowlistIsAParseablePlanThatClearsTheKiosk() {
        val parsed = PolicyRules.parse(mapOf("kiosk" to mapOf<String, Any?>("allowlist" to emptyList<String>())))
        assertEquals(KioskRule(emptyList()), parsed.rules.single())
    }

    @Test fun parsesValidKioskLayoutAndReportsMalformedLayoutWithoutDroppingAllowlist() {
        val parsed = PolicyRules.parse(
            mapOf(
                "kiosk" to mapOf<String, Any?>(
                    "allowlist" to listOf("id.cendoryx.agent", "com.android.chrome"),
                    "layout" to mapOf<String, Any?>(
                        "mode" to "multi",
                        "columns" to 3L,
                        "tile" to "l",
                        "wallpaper" to "blueprint",
                        "header_title" to "Quality Control",
                        "show_logo" to true,
                        "strip" to mapOf<String, Any?>(
                            "operator" to true,
                            "battery" to true,
                            "wifi" to false,
                            "clock" to true,
                            "end_shift" to false,
                        ),
                    ),
                ),
            ),
        )
        assertTrue(parsed.complete)
        val kiosk = parsed.rules.single() as KioskRule
        assertEquals(listOf("id.cendoryx.agent", "com.android.chrome"), kiosk.allowlist)
        assertEquals(
            KioskLayout(
                mode = "multi",
                columns = 3,
                tile = "l",
                wallpaper = "blueprint",
                headerTitle = "Quality Control",
                showLogo = true,
                strip = KioskStripConfig(operator = true, battery = true, wifi = false, clock = true, endShift = false),
            ),
            kiosk.layout,
        )

        val badLayout = PolicyRules.parse(
            mapOf(
                "kiosk" to mapOf<String, Any?>(
                    "allowlist" to listOf("id.cendoryx.agent", "com.android.chrome"),
                    "layout" to mapOf<String, Any?>("wallpaper" to "ocean", "columns" to 9L),
                ),
            ),
        )
        val kept = badLayout.rules.single() as KioskRule
        assertEquals(listOf("id.cendoryx.agent", "com.android.chrome"), kept.allowlist)
        assertNull(kept.layout)
        assertEquals("kiosk.layout", badLayout.unsupported.single().rule)
    }

    @Test fun parsesKioskItemsAndModelOverridesAndRejectsMalformedShapes() {
        val parsed = PolicyRules.parse(
            mapOf(
                "kiosk" to mapOf<String, Any?>(
                    "items" to listOf(
                        mapOf("type" to "category", "category" to "camera"),
                        mapOf("type" to "package", "package" to "com.sli.qc"),
                    ),
                    "model_overrides" to listOf(
                        mapOf(
                            "manufacturer" to "Zebra Technologies",
                            "model" to "TC52",
                            "category" to "camera",
                            "package" to "com.zebra.camera",
                        ),
                    ),
                ),
            ),
        )
        assertTrue(parsed.complete)
        val kiosk = parsed.rules.single() as KioskRule
        assertTrue(kiosk.hasItems)
        assertTrue(kiosk.allowlist.isEmpty())
        assertEquals(listOf(KioskItem.Category("camera"), KioskItem.Package("com.sli.qc")), kiosk.items)
        assertEquals(
            listOf(KioskModelOverride("Zebra Technologies", "TC52", "camera", "com.zebra.camera")),
            kiosk.modelOverrides,
        )

        val singleOneCat = PolicyRules.parse(
            mapOf(
                "kiosk" to mapOf<String, Any?>(
                    "items" to listOf(mapOf("type" to "category", "category" to "camera")),
                    "layout" to mapOf("mode" to "single"),
                ),
            ),
        )
        assertTrue(singleOneCat.complete)
        assertTrue((singleOneCat.rules.single() as KioskRule).hasItems)

        val badCases = listOf(
            mapOf("kiosk" to emptyMap<String, Any?>()),
            mapOf("kiosk" to mapOf("allowlist" to emptyList<String>(), "extra" to 1)),
            mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "games")))),
            mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "package", "package" to "bad")))),
            mapOf("kiosk" to mapOf("items" to listOf(mapOf("type" to "category", "category" to "camera"), mapOf("type" to "category", "category" to "camera")))),
            mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(
                        mapOf("type" to "category", "category" to "camera"),
                        mapOf("type" to "package", "package" to "com.sli.qc"),
                    ),
                    "layout" to mapOf("mode" to "single"),
                ),
            ),
            mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "category", "category" to "camera")),
                    "model_overrides" to listOf(
                        mapOf("manufacturer" to "Zebra", "model" to "TC52", "category" to "camera", "package" to "com.a.one"),
                        mapOf("manufacturer" to "zebra", "model" to "tc52", "category" to "camera", "package" to "com.a.two"),
                    ),
                ),
            ),
            mapOf(
                "kiosk" to mapOf(
                    "items" to listOf(mapOf("type" to "category", "category" to "camera")),
                    "model_overrides" to listOf(
                        mapOf("manufacturer" to "Zebra", "model" to "TC52", "category" to "camera", "package" to "android"),
                    ),
                ),
            ),
        )
        for (bad in badCases) {
            val res = PolicyRules.parse(bad)
            assertTrue("expected empty rules for $bad", res.rules.isEmpty())
            assertEquals("expected unsupported kiosk for $bad", "kiosk", res.unsupported.single().rule)
        }
    }
}

/** Level and wire rendering of the apply result (ADR 0041). */
class PolicyApplyTest {
    @Test fun levelIsAppliedOnlyWhenEveryRuleApplied() {
        val all = PolicyApplyResult(3, listOf(
            RuleOutcome("camera", RuleApplyState.APPLIED, null),
            RuleOutcome("kiosk", RuleApplyState.APPLIED, null),
        ))
        assertEquals("applied", all.level())
        assertTrue(all.allTerminal)

        val partial = PolicyApplyResult(3, listOf(
            RuleOutcome("camera", RuleApplyState.APPLIED, null),
            RuleOutcome("install", RuleApplyState.UNSUPPORTED, "unknown rule"),
        ))
        assertEquals("partial", partial.level())
        assertTrue(partial.allTerminal)

        val failed = PolicyApplyResult(3, listOf(RuleOutcome("camera", RuleApplyState.FAILED, "rejected: SecurityException")))
        assertEquals("partial", failed.level())

        assertFalse(PolicyApplyResult(3, emptyList()).allTerminal)
        assertEquals("pending", PolicyApplyResult(3, emptyList()).level())
    }

    @Test fun wireRoundTripKeepsRuleStateAndBoundsTheReason() {
        val result = PolicyApplyResult(7, listOf(
            RuleOutcome("camera", RuleApplyState.APPLIED, null),
            RuleOutcome("probe", RuleApplyState.FAILED, "x".repeat(500)),
        ))
        val wire = result.toWire()
        assertEquals(2, wire.size)
        assertEquals("camera", wire[0]["rule"])
        assertEquals("applied", wire[0]["state"])
        assertNull(wire[0]["reason"])
        assertEquals(200, (wire[1]["reason"] as String).length)

        val restored = PolicyApplyResult.fromJson(result.toJson())
        requireNotNull(restored)
        assertEquals(7L, restored.version)
        assertEquals(RuleApplyState.APPLIED, restored.outcomes[0].state)
        assertEquals(200, restored.outcomes[1].reason?.length)
        assertTrue(restored.allTerminal)
    }

    @Test fun fromJsonRejectsGarbage() {
        assertNull(PolicyApplyResult.fromJson(null))
        assertNull(PolicyApplyResult.fromJson(""))
        assertNull(PolicyApplyResult.fromJson("not json"))
        assertNull(PolicyApplyResult.fromJson("""{"version":1}"""))
        assertNull(PolicyApplyResult.fromJson("""{"version":1,"outcomes":[{"rule":"camera","state":"weird"}]}"""))
    }

    @Test fun toStringNeverEchoesPayloadValues() {
        val result = PolicyApplyResult(2, listOf(RuleOutcome("camera", RuleApplyState.APPLIED, null)))
        assertTrue(result.toString().contains("camera:applied"))
    }

    @Test fun parsesTheOptInLocationRule() {
        val on = PolicyRules.parse(mapOf("location" to mapOf<String, Any?>("mode" to "on")))
        assertEquals(listOf<PolicyRule>(LocationRule(true)), on.rules)
        val off = PolicyRules.parse(mapOf("location" to mapOf<String, Any?>("mode" to "off")))
        assertEquals(listOf<PolicyRule>(LocationRule(false)), off.rules)
        val bad = PolicyRules.parse(mapOf("location" to mapOf<String, Any?>("mode" to "always")))
        assertTrue(bad.rules.isEmpty() && bad.unsupported.size == 1)
    }

    @Test fun parsesEveryAdr0048RestrictionRule() {
        val parsed = PolicyRules.parse(
            mapOf(
                "usb" to mapOf<String, Any?>("blocked" to true),
                "bluetooth" to mapOf<String, Any?>("blocked" to false),
                "status_bar" to mapOf<String, Any?>("disabled" to true),
                "developer_options" to mapOf<String, Any?>("blocked" to true),
                "screen_capture" to mapOf<String, Any?>("blocked" to true),
                "factory_reset" to mapOf<String, Any?>("blocked" to true),
                "auto_time" to mapOf<String, Any?>("required" to true),
            ),
        )
        assertEquals(7, parsed.rules.size)
        assertTrue(parsed.complete)
        assertEquals(UsbRule(true), parsed.rules[0])
        assertEquals(BluetoothRule(false), parsed.rules[1])
        assertEquals(StatusBarRule(true), parsed.rules[2])
        assertEquals(DeveloperOptionsRule(true), parsed.rules[3])
        assertEquals(ScreenCaptureRule(true), parsed.rules[4])
        assertEquals(FactoryResetRule(true), parsed.rules[5])
        assertEquals(AutoTimeRule(true), parsed.rules[6])
    }

    @Test fun adr0048MalformedPayloadsAreUnsupportedWithAReason() {
        val parsed = PolicyRules.parse(
            mapOf(
                "usb" to mapOf<String, Any?>("disabled" to true),
                "usb2" to mapOf<String, Any?>("blocked" to null),
                "bluetooth" to "blocked",
                "status_bar" to mapOf<String, Any?>("blocked" to true),
                "auto_time" to mapOf<String, Any?>("required" to "yes"),
                "screen_capture" to mapOf<String, Any?>(),
            ),
        )
        assertTrue(parsed.rules.isEmpty())
        assertEquals(6, parsed.unsupported.size)
        assertTrue(parsed.unsupported.all { it.reason != null })
    }

    @Test fun parsesTheWebFilterRule() {
        val parsed = PolicyRules.parse(mapOf(
            "web_filter" to mapOf<String, Any?>("mode" to "blocklist", "domains" to listOf("ads.example.com", "badsite.example")),
        ))
        assertEquals(listOf<PolicyRule>(WebFilterRule("blocklist", listOf("ads.example.com", "badsite.example"))), parsed.rules)
        assertTrue(parsed.complete)

        val bad = PolicyRules.parse(mapOf(
            "web_filter" to mapOf<String, Any?>("mode" to "always", "domains" to emptyList<String>()),
        ))
        assertTrue(bad.rules.isEmpty() && bad.unsupported.size == 1)
    }

    @Test fun parsesTheOemConfigRule() {
        val parsed = PolicyRules.parse(mapOf(
            "oem_config" to mapOf<String, Any?>(
                "package" to "com.zebra.oemconfig.common",
                "restrictions" to mapOf<String, Any?>("mx_mode" to "off", "int" to 7, "flag" to true),
            ),
        ))
        assertEquals(
            listOf<PolicyRule>(OemConfigRule("com.zebra.oemconfig.common",
                linkedMapOf("mx_mode" to "off", "int" to 7, "flag" to true))),
            parsed.rules,
        )
        assertTrue(parsed.complete)

        // A nested restriction no Bundle can carry must be unsupported, not silently dropped.
        val nested = PolicyRules.parse(mapOf(
            "oem_config" to mapOf<String, Any?>("package" to "com.a.b", "restrictions" to mapOf<String, Any?>("x" to mapOf("a" to 1))),
        ))
        assertTrue(nested.rules.isEmpty() && nested.unsupported.size == 1)
    }

    @Test fun parsesKioskPrerequisitesAndRejectsInvalidShapes() {
        val releaseId = "11111111-1111-4111-8111-111111111111"
        val releaseId2 = "22222222-2222-4222-8222-222222222222"
        val valid = PolicyRules.parse(mapOf(
            "kiosk" to mapOf(
                "items" to listOf(
                    mapOf("type" to "package", "package" to "com.sli.qc"),
                    mapOf("type" to "category", "category" to "camera"),
                ),
                "prerequisites" to listOf(
                    mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to releaseId),
                    mapOf("for_type" to "category", "category" to "camera", "release_id" to releaseId2),
                ),
            ),
        ))
        assertTrue(valid.complete)
        val kiosk = valid.rules.single() as KioskRule
        assertEquals(2, kiosk.prerequisites.size)
        assertEquals(releaseId, kiosk.prerequisites[0].releaseId)
        assertEquals("camera", kiosk.prerequisites[1].category)

        val protectedPkg = PolicyRules.parse(mapOf(
            "kiosk" to mapOf(
                "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                "prerequisites" to listOf(
                    mapOf("for_type" to "package", "package" to "id.cendoryx.agent", "release_id" to releaseId),
                ),
            ),
        ))
        assertTrue(protectedPkg.rules.isEmpty() && protectedPkg.unsupported.size == 1)

        val badUuid = PolicyRules.parse(mapOf(
            "kiosk" to mapOf(
                "items" to listOf(mapOf("type" to "package", "package" to "com.sli.qc")),
                "prerequisites" to listOf(
                    mapOf("for_type" to "package", "package" to "com.sli.qc", "release_id" to "not-a-uuid"),
                ),
            ),
        ))
        assertTrue(badUuid.rules.isEmpty() && badUuid.unsupported.size == 1)
    }
}
