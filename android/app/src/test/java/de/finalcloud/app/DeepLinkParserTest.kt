package de.finalcloud.app

import de.finalcloud.app.data.*
import de.finalcloud.app.push.*
import org.junit.Assert.*
import org.junit.Test

class DeepLinkParserTest {
    @Test fun routesOnlyKnownDestinations() {
        assertEquals(Destination.Calendar(), DeepLinkParser.parse("finalcloud://calendar"))
        assertEquals(Destination.Calendar("a-123"), DeepLinkParser.parse("finalcloud://calendar/event/a-123"))
        assertNull(DeepLinkParser.parse("finalcloud://calendar/event/a%2Fb"))
        assertEquals(Destination.Mail(), DeepLinkParser.parse("finalcloud://mail"))
        assertEquals(Destination.Mail("a-123"), DeepLinkParser.parse("finalcloud://mail/msg/a-123"))
        assertEquals(Destination.Desk(), DeepLinkParser.parse("finalcloud://desk"))
        assertEquals(Destination.Desk("conv-99"), DeepLinkParser.parse("finalcloud://desk/conv/conv-99"))
        assertNull(DeepLinkParser.parse("finalcloud://desk/conv/a%2Fb"))
        assertEquals(Destination.Approvals(), DeepLinkParser.parse("finalcloud://approvals"))
        assertEquals(Destination.Approvals("42"), DeepLinkParser.parse("finalcloud://approvals/42"))
        assertEquals(Destination.Settings, DeepLinkParser.parse("finalcloud://settings"))
    }

    @Test fun rejectsAmbiguousPathsAndCommands() {
        listOf(null, "https://mail/msg/1", "finalcloud://mail/msg/", "finalcloud://mail/msg/../1",
            "finalcloud://mail/msg/a%2Fb", "finalcloud://approvals/42?approve=true",
            "finalcloud://approvals/42/reject").forEach { assertNull(DeepLinkParser.parse(it)) }
    }

    @Test fun requiresTrustedOriginForModules() {
        val origin = serverOrigin("https://finalcloud.example.ts.net:8443")
        assertEquals("https://finalcloud.example.ts.net:8443/m/calendar", origin.moduleUrl("/m/calendar").toString())
        listOf("//other", "https://other", "/\\other", "javascript:alert(1)").forEach {
            assertNull(origin.moduleUrl(it))
        }
        listOf("http://server", "https://user:pass@server", "https://server/token").forEach {
            assertTrue(runCatching { serverOrigin(it) }.isFailure)
        }
    }
}
