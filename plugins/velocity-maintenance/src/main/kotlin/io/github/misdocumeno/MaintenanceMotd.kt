package io.github.misdocumeno

/**
 * Rewrites the single velocity.toml MOTD for maintenance mode so the proxy
 * owns no copy of the template: swap the centred brand name on the first line
 * for "(en mantenimiento)" and rebalance the surrounding spaces to keep the
 * line's visible width. The Go gate applies the same rule while Velocity sleeps.
 */
internal object MaintenanceMotd {
    private const val OLD_LABEL = "MisPlease"
    private const val NEW_LABEL = "(en mantenimiento)"
    private const val STYLE_OPEN = "<dark_purple><bold>"
    private const val STYLE_CLOSE = "</bold></dark_purple>"
    private val HEX = Regex("^#[0-9a-fA-F]{6}$")
    private val NAMES = setOf(
        "black", "dark_blue", "dark_green", "dark_aqua", "dark_red", "dark_purple",
        "gold", "gray", "grey", "dark_gray", "dark_grey", "blue", "green", "aqua",
        "red", "light_purple", "purple", "yellow", "white",
        "bold", "b", "italic", "i", "em", "underlined", "u", "strikethrough", "st",
        "obfuscated", "obf", "newline", "br", "reset",
    )

    private fun tagLength(s: String, start: Int): Int {
        if (start < 0 || start >= s.length || s[start] != '<') return -1
        val end = s.indexOf('>', start)
        if (end <= start + 1) return -1
        var body = s.substring(start + 1, end)
        if (body.startsWith("/")) body = body.drop(1)
        body = body.removePrefix("color:").lowercase()
        if (body in NAMES || HEX.matches(body)) return end + 1 - start
        return -1
    }

    fun apply(normal: String): String {
        val idx = normal.indexOf(OLD_LABEL)
        if (idx < 0) {
            return STYLE_OPEN + NEW_LABEL + STYLE_CLOSE + " " + normal
        }

        // Include MiniMessage tags wrapping the label in the styled span, but
        // adjust the literal spaces outside them.
        var tagStart = idx
        while (tagStart > 0 && normal[tagStart - 1] == '>') {
            val open = normal.lastIndexOf('<', tagStart - 2)
            if (open < 0 || tagLength(normal, open) != tagStart - open) break
            tagStart = open
        }
        var tagEnd = idx + OLD_LABEL.length
        while (tagEnd < normal.length && normal[tagEnd] == '<') {
            val len = tagLength(normal, tagEnd)
            if (len <= 0) break
            tagEnd += len
        }

        var spaceStart = tagStart
        while (spaceStart > 0 && normal[spaceStart - 1] == ' ') spaceStart--
        var spaceEnd = tagEnd
        while (spaceEnd < normal.length && normal[spaceEnd] == ' ') spaceEnd++

        val width = (tagStart - spaceStart) + OLD_LABEL.length + (spaceEnd - tagEnd)
        val remaining = (width - NEW_LABEL.length).coerceAtLeast(0)
        val newLeft = remaining / 2
        val newRight = remaining - newLeft
        return normal.substring(0, spaceStart) +
            " ".repeat(newLeft) +
            normal.substring(tagStart, idx) +
            NEW_LABEL +
            normal.substring(idx + OLD_LABEL.length, tagEnd) +
            " ".repeat(newRight) +
            normal.substring(spaceEnd)
    }
}
