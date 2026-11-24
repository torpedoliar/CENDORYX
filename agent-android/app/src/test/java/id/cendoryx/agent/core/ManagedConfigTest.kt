package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ManagedConfigTest {
    @Test fun parsesNestedManagedConfigWithoutLosingEmptyArrays() {
        val r = PolicyRules.parse(Json.parseObject("""{"managed_config":{"package":"com.example.oem","schema_device_id":"00000000-0000-0000-0000-000000000001","schema_revision":"${"a".repeat(64)}","restrictions":{"scanner":{"enabled":true},"rows":[]}}}"""))
        assertTrue(r.unsupported.isEmpty())
        val rule = r.rules.single() as ManagedConfigRule
        assertEquals(mapOf("scanner" to mapOf("enabled" to true), "rows" to emptyList<Any>()), rule.restrictions)
    }

    @Test fun labelsAndOrderDoNotAffectRevision() {
        val field = ManagedField("mode", "Mode", "choice", listOf("a", "b"))
        assertEquals(ManagedConfig.revision(listOf(field)), ManagedConfig.revision(listOf(field.copy(title = "Mode scanner", choices = listOf("b", "a")))))
        assertNotEquals(ManagedConfig.revision(listOf(field)), ManagedConfig.revision(listOf(field.copy(choices = listOf("c")))))
    }
}
