package de.finalcloud.app

import de.finalcloud.app.data.*
import de.finalcloud.app.push.*
import de.finalcloud.app.ui.screens.*
import de.finalcloud.app.ui.theme.FinalCloudSkin
import de.finalcloud.app.widget.CalendarMonthGridBuilder
import de.finalcloud.app.widget.CalendarWidgetFormatter
import java.time.Instant
import java.time.LocalDate
import java.time.YearMonth
import java.time.ZoneOffset
import kotlinx.serialization.json.jsonObject
import org.junit.Assert.*
import org.junit.Test

class CompanionTest {
    private fun json(raw: String) = wire.parseToJsonElement(raw).jsonObject

    @Test fun pairingUsesHttpsAndPreservesPortsAndLeadingZeros() {
        val link = requireNotNull(Pairing.parse(" finalcloud-pair://mail.example.org:8443?code=00ab-Cd23 "))
        assertEquals("https://mail.example.org:8443/", link.origin.toString())
        assertEquals("00ABCD23", link.code)
        assertEquals("00ABCD23", Pairing.normalize("00abCd23"))
        assertEquals("https://[::1]/", Pairing.parse("finalcloud-pair://[::1]/?code=abcdefgh")?.origin.toString())
    }

    @Test fun rejectsAmbiguousPairingLinks() {
        listOf(null, "https://example.org?code=12345678", "finalcloud-pair://user@example.org?code=12345678",
            "finalcloud-pair://example.org/login?code=12345678", "finalcloud-pair://example.org?code=12345678#token",
            "finalcloud-pair://example.org?code=12345678&code=87654321", "finalcloud-pair://example.org?code=a",
            "finalcloud-pair://example.org:65536?code=12345678", "finalcloud-pair://example.org?code=1234%2F5678",
            "finalcloud-pair://example.org?code=12345-678").forEach { assertNull(it, Pairing.parse(it)) }
    }

    @Test fun detectsContextualCodesAndRejectsUnrelatedNumbers() {
        assertEquals("0012", VerificationCode.find("Your PIN is 0012"))
        assertEquals("12345678", VerificationCode.find("12345678 is your verification code"))
        assertEquals("456123", VerificationCode.find("Order 123456. Sicherheitscode: 456-123"))
        assertEquals("12345", VerificationCode.find("One-time password\n12345"))
        assertNull(VerificationCode.find("Invoice 12345678"))
        assertNull(VerificationCode.find("Code: 123456789"))
        assertNull(VerificationCode.find("OTP 987"))
    }

    @Test fun checksNotificationTitleAndKeepsActionsSpecificToMail() {
        fun push(link: String) = PushPayloadParser.parse(json("""{"event":"notify.push","data":{
            "title":"Login code 4567","body":"Sign in","deep_link":"$link"}}"""), "me")
        assertEquals("4567", push("finalcloud://mail/msg/42")?.code)
        assertNull(push("finalcloud://approvals/42")?.code)
        assertEquals("approval/42", push("finalcloud://approvals/42")?.tag)
    }

    @Test fun folderMappingMatchesCoreViews() {
        assertEquals(mapOf("Inbox" to "inbox", "Starred" to "starred", "Sent" to "sent",
            "Archive" to "archived", "Spam" to "spam", "Trash" to "trash", "All mail" to "all"),
            MailFolder.entries.associate { it.title to it.view })
    }

    private val raw = """"id":"m1","account_id":"a1","account_email":"me@example.org",
        "from_addr":"sender@example.org","received_at":"2026-01-02T03:04:05Z","subject":"Re: Test",
        "to_addrs":["me@example.org","other@example.org"],"cc_addrs":["OTHER@example.org","cc@example.org"]"""

    @Test fun detailParsesFlagsAttachmentsAndInsightAndDropsActiveContent() {
        val (message, body) = parseDetail("m1", json("""{$raw,"is_starred":true,"is_deleted":true,
            "folder":"SENT","labels":["receipts"],"body_html":"<style>@import url('https://evil.invalid/a.css'); .box{color:#111;position:fixed}</style><b onclick='bad' style='font-family:Arial'>Hello</b><script>bad</script><img src='https://cdn.example.org/pic.png' onerror='bad'><a href='https://example.org'>Link</a><a href='javascript:alert(1)'>BadLink</a><iframe src='bad'></iframe>",
            "attachments":[{"id":"f1","filename":"Bill.pdf","content_type":"application/pdf","size_bytes":4100},
                {"id":"../unsafe"},{"id":"f2","size_bytes":-1}],
            "enrichment":{"summary":"Package","category":"shipping","labels":["order"],
                "extracted":{"carrier":"DHL","tracking_number":"000123","invoice_amount":19.95}}
        }"""))
        assertTrue(message.starred && message.deleted)
        assertEquals("SENT", message.folder)
        assertEquals(listOf("receipts"), message.labels)
        assertEquals("HelloLinkBadLink", body.plain.trim())
        val cleaned = requireNotNull(body.html)
        assertTrue(cleaned.contains("<style>"))
        assertTrue(cleaned.contains("font-family:Arial"))
        assertTrue(cleaned.contains("position:static"))
        assertTrue(cleaned.contains("https://cdn.example.org/pic.png"))
        assertTrue(cleaned.contains("""href="https://example.org""""))
        assertFalse(cleaned.contains("<script"))
        assertFalse(cleaned.contains("<iframe"))
        assertFalse(cleaned.contains("onclick"))
        assertFalse(cleaned.contains("onerror"))
        assertFalse(cleaned.contains("@import"))
        assertFalse(cleaned.contains("javascript:"))
        assertEquals(Attachment("f1", "Bill.pdf", "application/pdf", 4100), body.attachments.single())
        val converters = MailConverters()
        assertEquals(body.attachments, converters.parseAttachments(converters.attachments(body.attachments)))
        val insight = json(requireNotNull(body.extraction)).insight()
        assertEquals(Insight(false, "shipping", listOf("order"), "Package", "DHL", "000123", "19.95"), insight)
    }

    @Test fun detailKeepsLocalTrashFlagOnlyWhenOlderCoreOmitsIt() {
        assertTrue(parseDetail("m1", json("""{$raw}"""), cachedDeleted = true).first.deleted)
        assertFalse(parseDetail("m1", json("""{$raw,"is_deleted":false}"""), cachedDeleted = true).first.deleted)
    }

    @Test fun detailAllowsNullArraysAndWithholdsSuspiciousExtraction() {
        val (message, body) = parseDetail("m1", json("""{$raw,"labels":null,"attachments":null}"""))
        assertTrue(message.labels.isEmpty() && body.attachments.isEmpty())
        assertEquals(Insight(suspicious = true), json("""{"possible_prompt_injection":true,
            "labels":["hidden"],"extracted":{"tracking_number":"hidden"}}""").insight())
    }

    @Test fun replyAllDeduplicatesAndForwardDoesNotLeakRecipientsOrThread() {
        val (message, body) = parseDetail("m1", json("""{$raw,"message_id_hdr":"hdr","body_plain":"one\ntwo"}"""))
        val reply = draft(ComposeMode.ReplyAll, message, body)
        assertEquals("Re: Test", reply.subject)
        assertEquals("hdr", reply.replyHeader)
        assertEquals(Recipients(listOf(message.sender), listOf("other@example.org", "cc@example.org")), reply.recipients)
        assertTrue(reply.body.endsWith("> one\n> two"))
        assertTrue(draft(ComposeMode.Reply, message, body).recipients.cc.isEmpty())
        val forward = draft(ComposeMode.Forward, message, body)
        assertEquals("Fwd: Re: Test", forward.subject)
        assertNull(forward.replyHeader)
        assertEquals(Recipients(emptyList()), forward.recipients)
    }

    @Test fun modulesKeepSettingsSeparateAndRejectForeignTargets() {
        val origin = serverOrigin("https://localhost")
        val menu = moduleMenu(json("""{"nav":[{"module_id":"core.mail","label":"Mail","path":"/m/core.mail/ui/"},
            {"module_id":"core.desk","label":"Desk","icon":"headphones","path":"/m/core.desk/ui/"},
            {"module_id":"core.mail","label":"Invalid","path":"/m/core.other/ui/"}],
            "settings_sections":[{"module_id":"core.mail","label":"Mail","path":"/m/core.mail/ui/?view=settings"},
            {"module_id":"core.desk","label":"Desk","path":"/m/core.desk/ui/?view=settings",
              "items":[{"id":"email","label":"Email intake","path":"/m/core.desk/ui/?view=settings&section=email"},
                       {"id":"evil","label":"Evil","path":"/m/core.mail/ui/?view=settings"}]},
            {"module_id":"core.other","label":"External","path":"//example.org/"}]}"""), origin)
        assertEquals(listOf("/m/core.mail/ui/", "/m/core.desk/ui/"), menu.navigation.map { it.path })
        assertEquals(listOf("/m/core.mail/ui/?view=settings", "/m/core.desk/ui/?view=settings"), menu.settings.map { it.path })
        assertEquals(listOf("/m/core.desk/ui/?view=settings&section=email"), menu.settings[1].items.map { it.path })
        assertTrue(isAllowedWebViewResource("https://localhost/m/core.desk/ui/app.js", origin))
        assertTrue(isAllowedWebViewResource("data:image/svg+xml;base64,PHN2Zz4=", origin))
        assertTrue(isAllowedWebViewResource("blob:https://localhost/123", origin))
        assertTrue(isAllowedWebViewResource("about:blank", origin))
        assertFalse(isAllowedWebViewResource("https://evil.example/script.js", origin))
        val message = json(FinalCloudSkin().skinMessage())
        assertEquals("finalcloud:skin", message.string("type"))
        assertEquals("#55d39a", message.obj("vars")?.string("--accent"))
    }

    @Test fun calendarWidgetFormatterSortsUpcomingAndDropsPastEvents() {
        val now = Instant.parse("2026-12-28T10:00:00Z")
        val cals = listOf(CalendarInfo("work", "Work", "#3b82f6"), CalendarInfo("bad", "Bad", "red"))
        val events = listOf(
            CalendarEvent("past", "work", "Ended", "", "2026-12-28T08:00:00Z", "2026-12-28T09:00:00Z", false),
            CalendarEvent("later", "bad", "Release", "Office", "2026-12-29T14:30:00Z", "2026-12-29T15:30:00Z", false),
            CalendarEvent("allday", "work", "Holiday", "", "2026-12-28T00:00:00Z", "2026-12-29T00:00:00Z", true),
        )
        val formatted = CalendarWidgetFormatter.formatUpcoming(events, cals, now, ZoneOffset.UTC, limit = 5)
        assertEquals(listOf("allday", "later"), formatted.map { it.id })
        assertEquals("Today · All day", formatted[0].subtitle)
        assertEquals("#3b82f6", formatted[0].colorHex)
        assertEquals("Tomorrow · 14:30 · Office", formatted[1].subtitle)
        assertEquals("#FF9A55", formatted[1].colorHex)
    }

    @Test fun emailCanvasDetectsDarkSelfStyledAndLightFullBleedContainers() {
        val darkMail = prepareEmailForWebView(
            """<div style="display:none;max-height:0;overflow:hidden">Preheader</div>
               <table width="100%" style="background:#0e1113;padding:24px"><tr><td><h1>Confirm</h1></td></tr></table>""",
            emptyMap(),
        )
        assertEquals("#0e1113", darkMail.outerBg?.css)
        assertEquals(true, darkMail.outerBg?.isDark)
        assertTrue(darkMail.isFullWidthTable)
        assertTrue(darkMail.hasOuterPadding)

        val lightNewsletter = prepareEmailForWebView(
            """<style>body { background-color: rgb(244, 245, 247); }</style><div><p>Hello</p></div>""",
            emptyMap(),
        )
        assertEquals("#f4f5f7", lightNewsletter.outerBg?.css)
        assertEquals(false, lightNewsletter.outerBg?.isDark)

        val outlookRich = prepareEmailForWebView(
            """<div style="font-family:Arial;color:#222">Hi there</div>""",
            emptyMap(),
        )
        assertNull(outlookRich.outerBg)
        assertTrue(outlookRich.hasRichLayout)
        assertFalse(outlookRich.hasOuterPadding)
        assertFalse(outlookRich.isFullWidthTable)

        val plainRich = prepareEmailForWebView("<p>Hello world</p>", emptyMap())
        assertNull(plainRich.outerBg)
        assertFalse(plainRich.hasRichLayout)
    }

    @Test fun monthWidgetBuilds42DayMondayFirstGridWithMultiDayEvents() {
        val target = YearMonth.of(2026, 12)
        val today = LocalDate.of(2026, 12, 28)
        val cals = listOf(CalendarInfo("shift", "Shifts", "#FF6B57"), CalendarInfo("home", "Home", "#D4E157"))
        val events = listOf(
            CalendarEvent("e1", "shift", "S2 Frühschicht", "", "2026-12-28T06:00:00Z", "2026-12-28T14:00:00Z", false),
            CalendarEvent("e2", "home", "Eltern", "", "2026-12-02T00:00:00Z", "2026-12-04T00:00:00Z", true),
        )
        val snap = CalendarMonthGridBuilder.build(target, events, cals, today, ZoneOffset.UTC)
        assertEquals(42, snap.cells.size)
        // Dec 2026 starts on Tuesday, so grid starts Monday Nov 30, 2026
        assertEquals("2026-11-30", snap.cells.first().dateIso)
        assertFalse(snap.cells.first().inMonth)
        val dec2 = snap.cells.first { it.dateIso == "2026-12-02" }
        val dec3 = snap.cells.first { it.dateIso == "2026-12-03" }
        val dec4 = snap.cells.first { it.dateIso == "2026-12-04" }
        assertEquals(listOf("Eltern"), dec2.events.map { it.title })
        assertEquals(listOf("Eltern"), dec3.events.map { it.title })
        assertTrue(dec4.events.isEmpty())
        val dec28 = snap.cells.first { it.dateIso == "2026-12-28" }
        assertTrue(dec28.isToday)
        assertEquals(listOf("S2 Frühschicht"), dec28.events.map { it.title })
        assertEquals(0xFF11151B.toInt(), CalendarMonthGridBuilder.contrastTextColor("#D4E157"))
        assertEquals(0xFFFFFFFF.toInt(), CalendarMonthGridBuilder.contrastTextColor("#1E3A8A"))
        assertEquals(Destination.Calendar(create = true), DeepLinkParser.parse("finalcloud://calendar/create"))
        assertEquals(Destination.Calendar(date = "2026-12-28"), DeepLinkParser.parse("finalcloud://calendar/date/2026-12-28"))
    }

    @Test fun disconnectedAlertOnlyShowsWhenConfiguredEnabledAndOffline() {
        // Missing server setup -> never show
        assertFalse(DisconnectedNotification.shouldShow(hasSession = false, sessionExpired = false, pushEnabled = true, alertEnabled = true, connected = false))
        // Connected -> clears automatically / never show
        assertFalse(DisconnectedNotification.shouldShow(hasSession = true, sessionExpired = false, pushEnabled = true, alertEnabled = true, connected = true))
        // Disabled by user -> never show
        assertFalse(DisconnectedNotification.shouldShow(hasSession = true, sessionExpired = false, pushEnabled = true, alertEnabled = false, connected = false))
        // Push service off -> never show
        assertFalse(DisconnectedNotification.shouldShow(hasSession = true, sessionExpired = false, pushEnabled = false, alertEnabled = true, connected = false))
        // Expired session -> handled by session-expired notification instead
        assertFalse(DisconnectedNotification.shouldShow(hasSession = true, sessionExpired = true, pushEnabled = true, alertEnabled = true, connected = false))
        // Configured, active, enabled, and offline -> show persistent alert
        assertTrue(DisconnectedNotification.shouldShow(hasSession = true, sessionExpired = false, pushEnabled = true, alertEnabled = true, connected = false))
    }
}
