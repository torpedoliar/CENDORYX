package id.cendoryx.agent.core

import java.io.File
import java.io.IOException
import java.security.MessageDigest

/** Streams a file's SHA-256 — an APK is tens of megabytes, so never read it into memory. */
object ApkDigest {
    @Throws(IOException::class)
    fun sha256Hex(file: File): String {
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val chunk = ByteArray(8192)
            while (true) {
                val n = input.read(chunk)
                if (n < 0) break
                digest.update(chunk, 0, n)
            }
        }
        val out = StringBuilder(64)
        for (b in digest.digest()) {
            val v = b.toInt() and 0xFF
            out.append(HEX[v shr 4]).append(HEX[v and 0x0F])
        }
        return out.toString()
    }

    private const val HEX = "0123456789abcdef"
}
