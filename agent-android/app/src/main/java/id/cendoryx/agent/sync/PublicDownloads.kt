package id.cendoryx.agent.sync

import android.Manifest
import android.app.admin.DevicePolicyManager
import android.content.ContentValues
import android.content.Context
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import java.io.File
import java.io.IOException

/**
 * Where a pushed file (T9) lands: the shared `Download/Cendoryx/` folder, so the plant's own
 * apps (a WMS reading a config or price list) and the file manager can open it. The agent's
 * app-specific folder was invisible to them on Android 11+ (scoped storage).
 *
 * Reading the file is still each app's business: an app needs its own storage access
 * (READ_EXTERNAL_STORAGE up to Android 12, media/SAF or All-files access after), which the
 * admin can grant through a policy. A file of the same name is replaced, so a re-push of
 * `config.json` updates it instead of piling up `config (1).json`.
 */
object PublicDownloads {
    const val FOLDER = "Cendoryx"

    /** Copies [source] into Download/Cendoryx/[name] and returns the bytes written. */
    @Throws(IOException::class)
    fun place(context: Context, name: String, source: File): Long =
        if (Build.VERSION.SDK_INT >= 29) placeMediaStore(context, name, source) else placeLegacy(context, name, source)

    @androidx.annotation.RequiresApi(29)
    private fun placeMediaStore(context: Context, name: String, source: File): Long {
        val resolver = context.contentResolver
        val collection = MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
        val relative = Environment.DIRECTORY_DOWNLOADS + "/" + FOLDER + "/"
        // Replace an earlier push of the same name. The agent can only see and delete rows
        // it created itself, which is exactly the set it may replace.
        resolver.query(
            collection, arrayOf(MediaStore.MediaColumns._ID),
            MediaStore.MediaColumns.DISPLAY_NAME + " = ? AND " + MediaStore.MediaColumns.RELATIVE_PATH + " = ?",
            arrayOf(name, relative), null,
        )?.use { c ->
            while (c.moveToNext()) {
                resolver.delete(android.content.ContentUris.withAppendedId(collection, c.getLong(0)), null, null)
            }
        }
        val values = ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, name)
            put(MediaStore.MediaColumns.RELATIVE_PATH, relative)
            put(MediaStore.MediaColumns.IS_PENDING, 1)
        }
        val uri = resolver.insert(collection, values) ?: throw IOException("the Downloads collection refused the file")
        try {
            val written = resolver.openOutputStream(uri, "w")?.use { out ->
                source.inputStream().use { it.copyTo(out) }
            } ?: throw IOException("could not open the Downloads entry")
            // Pending entries are invisible to other apps until published.
            resolver.update(uri, ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
            return written
        } catch (e: Exception) {
            runCatching { resolver.delete(uri, null, null) }
            throw if (e is IOException) e else IOException(e.message ?: e.javaClass.simpleName)
        }
    }

    /** Android 8-9: the public folder needs WRITE_EXTERNAL_STORAGE, which a Device Owner grants itself. */
    @Suppress("DEPRECATION")
    private fun placeLegacy(context: Context, name: String, source: File): Long {
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
        if (dpm != null && dpm.isDeviceOwnerApp(context.packageName)) {
            runCatching {
                dpm.setPermissionGrantState(
                    CendoryxAdminReceiver.component(context), context.packageName,
                    Manifest.permission.WRITE_EXTERNAL_STORAGE, DevicePolicyManager.PERMISSION_GRANT_STATE_GRANTED,
                )
            }
        }
        val dir = File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), FOLDER)
        if (!dir.exists() && !dir.mkdirs()) throw IOException("could not create Download/$FOLDER")
        val target = File(dir, name)
        source.copyTo(target, overwrite = true)
        return target.length()
    }
}
