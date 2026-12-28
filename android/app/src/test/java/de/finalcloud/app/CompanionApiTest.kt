package de.finalcloud.app

import de.finalcloud.app.data.*
import java.io.File
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonObject
import okhttp3.*
import okhttp3.ResponseBody.Companion.toResponseBody
import okio.Buffer
import org.junit.Assert.*
import org.junit.Test

class CompanionApiTest {
    private val origin = serverOrigin("https://example.org:8443")
    private val calls = mutableListOf<Request>()
    private val client = OkHttpClient.Builder().addInterceptor { chain ->
        val request = chain.request()
        calls.add(request)
        val data = when {
            request.url.encodedPath.endsWith("/messages") -> """{"messages":[]}"""
            request.url.encodedPath.endsWith("/calendars") -> """{"calendars":[{"id":"default","name":"Personal","color":"#387858"}]}"""
            request.url.encodedPath.endsWith("/events") -> """{"events":[{"id":"e1","calendar_id":"default","title":"Standup","start_iso":"2026-12-28T09:00:00Z","end_iso":"2026-12-28T09:30:00Z"}]}"""
            request.url.encodedPath.endsWith("/attachments/f1") -> "attachment data"
            request.url.encodedPath.endsWith("/remote-images") ->
                """{"images":{"https://cdn.example.org/a.png":"data:image/png;base64,iVBORw0KGgo=","https://evil.example/bad":"data:text/html;base64,PHNjcmlwdD4="}}"""
            request.url.encodedPath.endsWith("/exchange") -> """{"user":{"id":"a"},"token":"fixture"}"""
            else -> "{}"
        }
        Response.Builder().request(request).protocol(Protocol.HTTP_1_1).message("OK")
            .code(200).body(data.toResponseBody()).build()
    }.build()
    private val api = FinalCloudApi(origin, "fixture", client)

    private fun Request.payload() = wire.parseToJsonElement(Buffer().apply {
        requireNotNull(body).writeTo(this)
    }.readUtf8()).jsonObject

    @Test fun exchangeSendsCodeAndDeviceWithoutBearer() = runBlocking {
        val result = FinalCloudApi(origin, client = client).pair("AB12CD34", "mobile")
        assertEquals("a", result.obj("user")?.string("id"))
        assertEquals("fixture", result.string("token"))
        val request = calls.single()
        assertNull(request.header("Authorization"))
        assertEquals("POST", request.method)
        assertEquals("/api/auth/pair/exchange", request.url.encodedPath)
        assertEquals(wire.parseToJsonElement("""{"code":"AB12CD34","device_name":"mobile"}"""), request.payload())
    }

    @Test fun notificationActionsAndFolderQueriesUseAuthenticatedEndpoints() = runBlocking {
        MailFolder.entries.forEach { folder ->
            api.messages(null, folder, "a & b")
            val url = calls.last().url
            assertEquals("/m/core.mail/messages", url.encodedPath)
            assertEquals(folder.view, url.queryParameter("view"))
            assertEquals("a & b", url.queryParameter("q"))
        }
        api.patch("msg", MailChange(read = true, archived = true))
        assertEquals("PATCH", calls.last().method)
        assertEquals("/m/core.mail/messages/msg", calls.last().url.encodedPath)
        assertEquals(wire.parseToJsonElement("""{"is_read":true,"is_archived":true}"""), calls.last().payload())
        api.patch("msg", MailChange(starred = false, deleted = true))
        assertEquals(wire.parseToJsonElement("""{"is_starred":false,"is_deleted":true}"""), calls.last().payload())
        for (approve in listOf(true, false)) {
            api.resolve("req", approve)
            assertEquals("POST", calls.last().method)
            assertEquals("/api/approvals/req/resolve", calls.last().url.encodedPath)
            assertEquals(if (approve) "approved" else "rejected", calls.last().payload().string("decision"))
        }
        assertTrue(calls.all { it.header("Authorization") == "Bearer fixture" })
    }

    @Test fun sendSeparatesRecipientsAndRejectsHeaderInjection() = runBlocking {
        val recipients = Recipients(listOf("to@example.org"), listOf("cc@example.org"), listOf("hidden@example.org"))
        api.send("a", recipients, "Hello", "Message", null)
        val payload = calls.single().payload()
        assertEquals(recipients.to, payload.strings("to"))
        assertEquals(recipients.cc, payload.strings("cc"))
        assertEquals(recipients.bcc, payload.strings("bcc"))
        assertFalse("in_reply_to" in payload)
        assertTrue(runCatching { api.send("a", recipients, "test\r\nBcc: other", "Message", null) }.isFailure)
        assertEquals(1, calls.size)
    }

    @Test fun attachmentUsesBearerAndIgnoresUntrustedFilename() = runBlocking {
        val directory = File("build/tmp/attachment-test")
        val file = api.download("m1", Attachment("f1", "../../outside"), directory)
        try {
            val request = calls.single()
            assertEquals("Bearer fixture", request.header("Authorization"))
            assertEquals("/m/core.mail/messages/m1/attachments/f1", request.url.encodedPath)
            assertEquals(directory.canonicalFile, file.canonicalFile.parentFile)
            assertEquals("attachment data", file.readText())
            assertTrue(runCatching { api.download("m1", Attachment("../bad"), directory) }.isFailure)
            assertEquals(1, calls.size)
        } finally {
            file.delete()
        }
    }

    @Test fun remoteImagesProxiesSafeRasterDataUrisOnly() = runBlocking {
        val loaded = api.remoteImages(listOf("https://cdn.example.org/a.png", "https://evil.example/bad"))
        val request = calls.single()
        assertEquals("POST", request.method)
        assertEquals("/m/core.mail/remote-images", request.url.encodedPath)
        assertEquals("Bearer fixture", request.header("Authorization"))
        assertEquals(mapOf("https://cdn.example.org/a.png" to "data:image/png;base64,iVBORw0KGgo="), loaded)
    }

    @Test fun calendarEndpointsUseAuthenticatedQueries() = runBlocking {
        val cals = api.calendars()
        assertEquals("default", cals.single().id)
        assertEquals("/m/core.calendar/calendars", calls.last().url.encodedPath)
        val events = api.calendarEvents("2026-12-28T00:00:00Z", "2027-01-11T00:00:00Z")
        assertEquals("Standup", events.single().title)
        assertEquals("/m/core.calendar/events", calls.last().url.encodedPath)
        assertEquals("2026-12-28T00:00:00Z", calls.last().url.queryParameter("from"))
        assertEquals("2027-01-11T00:00:00Z", calls.last().url.queryParameter("to"))
    }
}
