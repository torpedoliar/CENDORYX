package id.cendoryx.agent.core

import java.security.MessageDigest

data class ManagedField(val key: String, val title: String, val type: String, val choices: List<String> = emptyList(), val children: List<ManagedField> = emptyList()) {
    fun wire(): Map<String, Any?> = mapOf("key" to key, "title" to title, "type" to type, "choices" to choices, "children" to children.map { it.wire() })
}

object ManagedConfig {
    fun revision(fields: List<ManagedField>): String {
        val order = Comparator<String> { a, b ->
            val x = a.toByteArray(); val y = b.toByteArray()
            (0 until minOf(x.size,y.size)).firstNotNullOfOrNull { i ->
                ((x[i].toInt() and 255) - (y[i].toInt() and 255)).takeIf { it != 0 }
            } ?: (x.size - y.size)
        }
        val canonical = StringBuilder()
        fun token(s: String) { canonical.append(s.toByteArray().size).append(':').append(s) }
        fun appendFields(items: List<ManagedField>) {
            canonical.append(items.size).append(':')
            for (f in items.sortedWith(compareBy(order) { it.key })) {
                token(f.key); token(f.type)
                canonical.append(f.choices.size).append(':')
                f.choices.sortedWith(order).forEach(::token)
                appendFields(f.children)
            }
        }
        token("managed-config-v1")
        appendFields(fields)
        return MessageDigest.getInstance("SHA-256").digest(canonical.toString().toByteArray()).joinToString("") { "%02x".format(it) }
    }
}
