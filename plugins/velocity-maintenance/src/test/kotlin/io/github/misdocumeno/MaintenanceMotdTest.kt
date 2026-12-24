package io.github.misdocumeno

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertTrue

class MaintenanceMotdTest {
    @Test
    fun `swaps centered brand name and keeps visible width`() {
        val normal =
            "<blue>-</blue>          <dark_purple><bold>MisPlease</bold></dark_purple>          <blue>-</blue><newline><blue>line two</blue>"
        val got = MaintenanceMotd.apply(normal)
        assertTrue(got.contains("<dark_purple><bold>(en mantenimiento)</bold></dark_purple>"), got)
        assertTrue(got.endsWith("<newline><blue>line two</blue>"), got)

        fun visible(s: String): Int = s.replace(Regex("<[^>]+>"), "").length
        val normalLine1 = normal.substringBefore("<newline>")
        val gotLine1 = got.substringBefore("<newline>")
        assertEquals(visible(normalLine1), visible(gotLine1))
    }

    @Test
    fun `falls back when the brand name is missing`() {
        val got = MaintenanceMotd.apply("<blue>Hello</blue><newline><blue>World</blue>")
        assertTrue(got.startsWith("<dark_purple><bold>(en mantenimiento)</bold></dark_purple> "), got)
        assertTrue(got.endsWith("<blue>Hello</blue><newline><blue>World</blue>"), got)
    }

    @Test
    fun `parseEnabled matches the gate`() {
        assertTrue(VelocityMaintenancePlugin.parseEnabled("1"))
        assertTrue(VelocityMaintenancePlugin.parseEnabled("{\"enabled\":true,\"message\":\"x\"}"))
        assertEquals(false, VelocityMaintenancePlugin.parseEnabled("{\"enabled\":false}"))
        assertEquals(false, VelocityMaintenancePlugin.parseEnabled(null))
    }
}
