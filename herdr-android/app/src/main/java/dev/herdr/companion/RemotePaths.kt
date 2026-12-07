package dev.herdr.companion

import java.net.URI
import java.nio.file.Paths
import java.util.Locale

/**
 * Normalizes remote Relay paths (POSIX `/home/u/proj` or Windows `D:\proj`)
 * into virtual POSIX paths (`/home/u/proj` or `/D:/proj`) so containment and
 * relativization work identically on Android's Linux JVM.
 */
object RemotePaths {
    private val windowsDriveAbs = Regex("""^([A-Za-z]):([\\/].*)$""")
    private val slashWindowsDrive = Regex("""^/([A-Za-z]):(/.*)?$""")
    private val windowsDriveOnly = Regex("""^([A-Za-z]):$""")
    private val encodedBackslash = Regex("""(?i)%5c""")

    fun isWindowsDrivePath(path: String): Boolean {
        val trimmed = path.trim()
        return windowsDriveAbs.matches(trimmed) || slashWindowsDrive.matches(trimmed)
    }

    fun isWindowsDriveSegment(path: String): Boolean = windowsDriveOnly.matches(path)

    fun hasEncodedBackslash(raw: String): Boolean = encodedBackslash.containsMatchIn(raw)

    /**
     * Canonicalizes an absolute remote POSIX or Windows drive path to virtual POSIX form:
     * - `/work/project/` -> `/work/project`
     * - `/` -> `/`
     * - `D:\platform\` -> `/D:/platform`
     * - `/c:/Users/name` -> `/C:/Users/name`
     * - `C:\` -> `/C:`
     * Rejects UNC (`//host/share`, `\\host\share`), device paths (`\\?\...`),
     * drive-relative (`D:foo`), colons after the drive segment, relative paths, and control chars.
     */
    fun canonicalAbsolute(raw: String): String? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty() || trimmed.any { it.code < 32 }) return null
        if (trimmed.startsWith("//") || trimmed.startsWith("\\\\")) return null
        windowsDriveAbs.matchEntire(trimmed)?.let { m ->
            val drive = m.groupValues[1].uppercase(Locale.ROOT)
            val rest = m.groupValues[2].replace('\\', '/')
            if (rest.contains(':')) return null
            val normalized = Paths.get(rest).normalize().toString().trimEnd('/')
            return if (normalized.isEmpty() || normalized == "/") "/$drive:" else "/$drive:$normalized"
        }
        slashWindowsDrive.matchEntire(trimmed)?.let { m ->
            val drive = m.groupValues[1].uppercase(Locale.ROOT)
            val rest = m.groupValues[2].ifEmpty { "/" }
            if (rest.contains('\\') || rest.contains(':')) return null
            val normalized = Paths.get(rest).normalize().toString().trimEnd('/')
            return if (normalized.isEmpty() || normalized == "/") "/$drive:" else "/$drive:$normalized"
        }
        if (!trimmed.startsWith('/') || trimmed.contains('\\')) return null
        return Paths.get(trimmed).normalize().toString()
    }

    /**
     * Converts a remote `cwd` or user-entered directory to a Relay `filesystem`-scope path:
     * - `/fixture/project` -> `fixture/project`
     * - `D:\platform\` -> `D:/platform`
     * - `C:\` -> `C:`
     * - `/` -> ``
     */
    fun filesystemDirectory(raw: String): String? = canonicalAbsolute(raw)?.trim('/')

    /**
     * Formats a Relay path for user display without adding a redundant leading `/`
     * in front of Windows drive paths (`C:/Users/...` instead of `/C:/Users/...`).
     */
    fun display(path: String, cwd: String, unrestricted: Boolean): String {
        if (unrestricted) {
            if (path.isEmpty()) return "/"
            if (windowsDriveAbs.matches(path) || windowsDriveOnly.matches(path)) return path
            return "/$path"
        }
        val base = canonicalAbsolute(cwd)?.let {
            if (slashWindowsDrive.matches(it)) it.removePrefix("/") else it
        } ?: cwd.trimEnd('/', '\\')
        return if (path.isEmpty()) base.ifBlank { "/" } else "${base.trimEnd('/')}/$path"
    }

    fun parseFileUri(value: String): String? = runCatching {
        val uri = URI(value)
        if (!uri.scheme.equals("file", ignoreCase = true) || !uri.authority.isNullOrEmpty() || uri.rawQuery != null) return null
        Paths.get(uri).toString()
    }.getOrNull()
}
