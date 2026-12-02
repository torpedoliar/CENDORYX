package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Application inventory: when to report, how to fingerprint, and the wire shape. */
class InventoryTest {
    private val a = InstalledApp("com.example.a", "1.0", 10, system = true)
    private val b = InstalledApp("com.example.b", "2.0", 20, system = false)

    @Test fun theFirstSyncIsAlwaysDue() {
        assertTrue(InventoryReport.isDue(null, null, "h", 1_000L))
        assertTrue(InventoryReport.isDue(0L, "h", "h", 1_000L))
    }

    @Test fun aChangedListIsDueImmediately() {
        assertTrue(InventoryReport.isDue(1_000L, "old", "new", 2_000L))
    }

    @Test fun unchangedListRefreshesBeforeServer24hStaleCutoff() {
        val now = 10L * 24 * 60 * 60 * 1000
        assertTrue(InventoryReport.REFRESH_INTERVAL_MS < 24L * 60 * 60 * 1000)
        assertFalse(InventoryReport.isDue(now - 1_000L, "same", "same", now))
        assertFalse(InventoryReport.isDue(now - (InventoryReport.REFRESH_INTERVAL_MS - 1_000L), "same", "same", now))
        assertTrue(InventoryReport.isDue(now - InventoryReport.REFRESH_INTERVAL_MS, "same", "same", now))
        assertTrue(InventoryReport.isDue(now - 1_000L, "old", "new", now))
        assertTrue(InventoryReport.isDue(now - 60_000L, "same", "same", now, refreshIntervalMs = 30_000L))
    }

    @Test fun theHashIsOrderIndependentAndTracksVersionsAndMetadata() {
        val h1 = InventoryReport.hashOf(listOf(a, b))
        val h2 = InventoryReport.hashOf(listOf(b, a))
        assertEquals(h1, h2)
        assertTrue(h1 != InventoryReport.hashOf(listOf(a, b.copy(versionCode = 21))))
        assertTrue(h1 != InventoryReport.hashOf(listOf(a, b.copy(label = "App B"))))
        assertTrue(h1 != InventoryReport.hashOf(listOf(a, b.copy(launchable = true))))
        assertTrue(h1 != InventoryReport.hashOf(listOf(a, b.copy(categories = listOf(KioskCategory.BROWSER)))))
        val withCat = InventoryReport.hashOf(listOf(a, b.copy(launchable = true, categories = listOf(KioskCategory.BROWSER))))
        assertTrue(withCat != InventoryReport.hashOf(listOf(a, b.copy(launchable = true, categories = listOf(KioskCategory.BROWSER), defaultCategories = listOf(KioskCategory.BROWSER)))))
    }

    @Test fun theReportCarriesTheSnapshotAndTheInterpreterReadsStoredCount() {
        val richA = a.copy(label = "App A", launchable = true, categories = listOf(KioskCategory.CAMERA), defaultCategories = listOf(KioskCategory.CAMERA))
        val req = AgentWire.inventory("https://mdm.example", "tok", listOf(richA, b), "ua/1")
        assertEquals("https://mdm.example" + AgentWire.INVENTORY_PATH, req.url)
        assertEquals("Bearer tok", req.headers["Authorization"])
        assertTrue(req.body.contains("\"package\":\"com.example.a\""))
        assertTrue(req.body.contains("\"system\":true"))
        assertTrue(req.body.contains("\"label\":\"App A\""))
        assertTrue(req.body.contains("\"launchable\":true"))
        assertTrue(req.body.contains("\"categories\":[\"camera\"]"))
        assertTrue(req.body.contains("\"default_categories\":[\"camera\"]"))
        val res = AgentWire.interpretInventory(HttpResponse(200, """{"stored":2}"""))
        assertEquals(2, (res as AgentResponse.Success).value)
        assertTrue(AgentWire.interpretInventory(HttpResponse(401, "{}")) is AgentResponse.Unauthorized)
    }
}
