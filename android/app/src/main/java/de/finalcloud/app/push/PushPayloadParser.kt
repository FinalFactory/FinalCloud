package de.finalcloud.app.push

import de.finalcloud.app.data.*
import kotlinx.serialization.json.*

sealed interface Destination {
    data class Calendar(
        val id: String? = null,
        val date: String? = null,
        val create: Boolean = false,
    ) : Destination
    data class Mail(val id: String? = null) : Destination
    data class Desk(val id: String? = null) : Destination
    data class Approvals(val id: String? = null) : Destination
    data object Settings : Destination
}

object DeepLinkParser {
    private val isoDate = Regex("""^\d{4}-\d{2}-\d{2}$""")

    fun parse(link: String?): Destination? {
        if (link == null) return null
        val calendar = "finalcloud://calendar"
        val mail = "finalcloud://mail"
        val desk = "finalcloud://desk"
        val approvals = "finalcloud://approvals"
        val settings = "finalcloud://settings"
        return when {
            link == calendar -> Destination.Calendar()
            link == "$calendar/create" -> Destination.Calendar(create = true)
            link.startsWith("$calendar/date/") ->
                link.removePrefix("$calendar/date/").takeIf(isoDate::matches)?.let { Destination.Calendar(date = it) }
            link.startsWith("$calendar/event/") ->
                link.removePrefix("$calendar/event/").takeIf(::validId)?.let { Destination.Calendar(id = it) }
            link == mail -> Destination.Mail()
            link.startsWith("$mail/msg/") ->
                link.removePrefix("$mail/msg/").takeIf(::validId)?.let(Destination::Mail)
            link == desk -> Destination.Desk()
            link.startsWith("$desk/conv/") ->
                link.removePrefix("$desk/conv/").takeIf(::validId)?.let(Destination::Desk)
            link == approvals -> Destination.Approvals()
            link.startsWith("$approvals/") ->
                link.removePrefix("$approvals/").takeIf(::validId)?.let(Destination::Approvals)
            link == settings -> Destination.Settings
            else -> null
        }
    }
}

data class Push(
    val destination: Destination,
    val title: String,
    val body: String,
    val code: String? = null,
    val high: Boolean = false,
    val account: String? = null,
) {
    val tag get() = when (destination) {
        is Destination.Calendar -> "calendar/${destination.id}"
        is Destination.Mail -> "mail/${destination.id}"
        is Destination.Desk -> "desk/${destination.id}"
        is Destination.Approvals -> "approval/${destination.id}"
        is Destination.Settings -> "settings"
    }
    val channel get() = when {
        destination is Destination.Calendar -> "calendar"
        destination is Destination.Desk -> "desk"
        destination is Destination.Approvals -> "approvals"
        code != null || high -> "mail_high_2fa"
        else -> "mail_normal"
    }
}

object VerificationCode {
    private const val digits = """(?<![\p{L}\d])(\d{3}[ -]\d{3}|\d{4,8})(?![\p{L}\d])"""
    private const val hint = """\b(?:code|2fa|otp|passcode|verification|pin|sicherheitscode|bestätigungscode|anmeldecode|einmalpasswort|one.time password)\b"""
    private val explicit = Regex(digits)
    private val after = Regex("""$hint[^\d]{0,40}?$digits""", RegexOption.IGNORE_CASE)
    private val before = Regex("""$digits[^\d]{0,40}?$hint""", RegexOption.IGNORE_CASE)

    fun find(text: String, provided: String? = null): String? {
        val match = provided?.let(explicit::matchEntire) ?: after.find(text) ?: before.find(text)
        return match?.groupValues?.get(1)?.filter(Char::isDigit)
    }
}

object PushPayloadParser {
    fun parse(frame: JsonObject, user: String): Push? {
        val data = frame.obj("data") ?: return null
        val p = data.obj("payload") ?: data
        val target = p.string("user_id")
        if (!target.isNullOrEmpty() && target != user) return null
        val meta = p.obj("meta")
        val dest = when (frame.string("event")) {
            "approvals.created" -> p.string("approval_id")?.takeIf(::validId)?.let(Destination::Approvals)
            "mail.received" -> p.string("message_id")?.takeIf(::validId)?.let(Destination::Mail)
            "notify.push" -> if (p.containsKey("deep_link")) DeepLinkParser.parse(p.string("deep_link"))
                else meta?.string("msg_id")?.takeIf(::validId)?.let(Destination::Mail)
            else -> null
        } ?: return null
        val title = p.string("title") ?: p.string("from") ?: "FinalCloud"
        val body = p.string("body") ?: p.string("description") ?: p.string("subject").orEmpty()
        val text = "$title\n$body ${p.string("snippet").orEmpty()}".take(1024)
        val high = p.string("priority") == "high"
        val code = if (dest is Destination.Mail) {
            VerificationCode.find(text, meta?.string("code") ?: meta?.string("otp") ?: p.string("code"))
        } else null
        return Push(dest, title, body, code, high, meta?.string("account") ?: p.string("account_addr"))
    }
}
