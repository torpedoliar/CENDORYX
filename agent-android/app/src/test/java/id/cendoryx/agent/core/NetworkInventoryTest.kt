package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test

class NetworkInventoryTest {
    @Test fun ssidIsUnknownWithoutLocationPermission() {
        // Android hides the SSID behind location: report the marker, never a stale name.
        assertEquals(NetworkInventory.UNKNOWN_SSID, NetworkInventory.ssid("\"Gudang-5G\"", locationGranted = false))
    }

    @Test fun ssidLosesPlatformQuotesAndMasksPlatformPlaceholder() {
        assertEquals("Gudang-5G", NetworkInventory.ssid("\"Gudang-5G\"", locationGranted = true))
        assertEquals(NetworkInventory.UNKNOWN_SSID, NetworkInventory.ssid("<unknown ssid>", locationGranted = true))
        assertNull("not on Wi-Fi", NetworkInventory.ssid(null, locationGranted = true))
        assertNull(NetworkInventory.ssid("\"" + "s".repeat(40) + "\"", locationGranted = true))
    }

    @Test fun macIsLowercasedAndRandomisedPlaceholderDropped() {
        assertEquals("aa:bb:cc:00:11:22", NetworkInventory.mac("AA:BB:CC:00:11:22"))
        // The platform answers this constant when an app may not read the real MAC.
        assertNull(NetworkInventory.mac("02:00:00:00:00:00"))
        assertNull(NetworkInventory.mac("garbage"))
        assertNull(NetworkInventory.mac(null))
    }

    @Test fun imeiAndMeidAcceptOnlyWellFormedIdentifiers() {
        assertEquals("356938035643809", NetworkInventory.imei("356938035643809"))
        assertNull(NetworkInventory.imei(""))
        assertNull(NetworkInventory.imei("35693803564380X"))
        assertEquals("A0000000000001", NetworkInventory.meid("a0000000000001"))
        assertNull(NetworkInventory.meid("12"))
    }

    @Test fun signalOutsidePlausibleRangeIsDropped() {
        assertEquals(-87, NetworkInventory.signalDbm(-87))
        // CellSignalStrength.UNAVAILABLE is Integer.MAX_VALUE.
        assertNull(NetworkInventory.signalDbm(Int.MAX_VALUE))
        assertNull(NetworkInventory.signalDbm(-200))
    }

    @Test fun carrierBlankIsNullAndLongNameTrimmed() {
        assertEquals("Telkomsel", NetworkInventory.carrier(" Telkomsel "))
        assertNull(NetworkInventory.carrier("  "))
        assertEquals(64, NetworkInventory.carrier("x".repeat(80))!!.length)
    }

    @Test fun heartbeatCarriesInventoryOnlyWhenKnown() {
        val base = HeartbeatFacts(batteryPercent = 50, storageFreeBytes = 1L, agentVersion = "0.3.0")
        val withInventory = base.copy(
            imei = "356938035643809", wifiMac = "aa:bb:cc:00:11:22", wifiSsid = "Gudang-5G",
            ipAddress = "10.20.30.40", carrier = "Telkomsel", signalDbm = -87,
        )
        val body = Json.parseObject(AgentWire.heartbeat("https://mdm.example", "c", withInventory, "ua").body)
        assertEquals("356938035643809", body["imei"])
        assertEquals("aa:bb:cc:00:11:22", body["wifi_mac"])
        assertEquals("Gudang-5G", body["wifi_ssid"])
        assertEquals("10.20.30.40", body["ip_address"])
        assertEquals("Telkomsel", body["carrier"])
        assertEquals(-87L, body["signal_dbm"])
        val bare = Json.parseObject(AgentWire.heartbeat("https://mdm.example", "c", base, "ua").body)
        for (key in listOf("imei", "meid", "wifi_mac", "wifi_ssid", "ip_address", "carrier", "signal_dbm")) {
            assertFalse("$key must be absent when unknown so the server keeps the last value", bare.containsKey(key))
        }
    }
}
