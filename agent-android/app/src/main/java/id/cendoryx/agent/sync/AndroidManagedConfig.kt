package id.cendoryx.agent.sync

import android.content.Context
import android.content.RestrictionEntry
import android.content.RestrictionsManager
import android.os.Bundle
import id.cendoryx.agent.core.ManagedField

internal object AndroidManagedConfig {
    fun fields(context: Context, pkg: String): List<ManagedField>? =
        context.getSystemService(RestrictionsManager::class.java)?.getManifestRestrictions(pkg)?.map { field(it, 1) }

    private fun field(entry: RestrictionEntry, depth: Int): ManagedField {
        require(depth <= 8)
        val children = entry.restrictions.orEmpty()
        val type = when (entry.type) {
            RestrictionEntry.TYPE_BOOLEAN -> "bool"
            RestrictionEntry.TYPE_INTEGER -> "integer"
            RestrictionEntry.TYPE_STRING -> "string"
            RestrictionEntry.TYPE_CHOICE -> "choice"
            RestrictionEntry.TYPE_MULTI_SELECT -> "multi_select"
            RestrictionEntry.TYPE_BUNDLE -> "bundle"
            RestrictionEntry.TYPE_BUNDLE_ARRAY -> "bundle_array"
            else -> error("unsupported manifest restriction")
        }
        // Android declares a bundle array via a single template bundle.
        val nested = when(type) {
            "bundle" -> children
            "bundle_array" -> children.single().also { require(it.type == RestrictionEntry.TYPE_BUNDLE) }.restrictions.orEmpty()
            else -> emptyArray()
        }
        val choices = if (type == "choice" || type == "multi_select") entry.choiceValues.orEmpty().toList() else emptyList()
        return ManagedField(entry.key, entry.title.orEmpty(), type, choices, nested.map { field(it, depth + 1) })
    }

    fun bundle(fields: List<ManagedField>, values: Map<*, *>): Bundle = Bundle().apply {
        for ((key, value) in values) {
            val name = key as String
            val field = fields.single { it.key == name }
            when (field.type) {
                "bool" -> putBoolean(name, value as Boolean)
                "integer" -> {
                    require(value is Int || value is Long)
                    val n = (value as Number).toLong(); require(n in Int.MIN_VALUE.toLong()..Int.MAX_VALUE.toLong())
                    putInt(name, n.toInt())
                }
                "string" -> putString(name, value as String)
                "choice" -> putString(name, (value as String).also { require(it in field.choices) })
                "multi_select" -> putStringArray(name, (value as List<*>).map { (it as String).also { s -> require(s in field.choices) } }.toTypedArray())
                "bundle" -> putBundle(name, bundle(field.children, value as Map<*, *>))
                "bundle_array" -> putParcelableArray(name, (value as List<*>).map { bundle(field.children, it as Map<*, *>) }.toTypedArray())
                else -> error("unsupported manifest restriction")
            }
        }
    }

    @Suppress("DEPRECATION")
    fun same(a: Bundle, b: Bundle): Boolean = a.keySet() == b.keySet() && a.keySet().all { key ->
        fun equal(x: Any?, y: Any?): Boolean = when {
            x is Bundle && y is Bundle -> same(x, y)
            x is Array<*> && y is Array<*> -> x.size == y.size && x.indices.all { equal(x[it], y[it]) }
            else -> x == y
        }
        equal(a.get(key), b.get(key))
    }
}
