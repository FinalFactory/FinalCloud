package de.finalcloud.app.widget

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.view.View
import android.widget.RemoteViews
import androidx.core.net.toUri
import de.finalcloud.app.FinalCloud
import de.finalcloud.app.MainActivity
import de.finalcloud.app.R
import de.finalcloud.app.data.CalendarEvent
import de.finalcloud.app.data.CalendarInfo
import de.finalcloud.app.data.wire
import java.io.File
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable

@Serializable
data class WidgetEventItem(
    val id: String,
    val title: String,
    val subtitle: String,
    val colorHex: String,
)

object CalendarWidgetFormatter {
    private val hexColor = Regex("^#[0-9a-fA-F]{6}$")
    private val timeFmt = DateTimeFormatter.ofPattern("HH:mm", Locale.getDefault())
    private val dayFmt = DateTimeFormatter.ofPattern("EEE, d MMM", Locale.getDefault())
    private val headerFmt = DateTimeFormatter.ofPattern("EEE, d MMM", Locale.getDefault())

    fun todayHeader(now: ZonedDateTime = ZonedDateTime.now()): String = now.format(headerFmt)

    fun safeHexColor(raw: String?, fallback: String = "#FF9A55"): String =
        raw?.trim()?.takeIf(hexColor::matches) ?: fallback

    fun formatUpcoming(
        events: List<CalendarEvent>,
        calendars: List<CalendarInfo>,
        now: Instant = Instant.now(),
        zone: ZoneId = ZoneId.systemDefault(),
        limit: Int = 5,
    ): List<WidgetEventItem> {
        val colorByCalendar = calendars.associate { it.id to safeHexColor(it.color) }
        val today = now.atZone(zone).toLocalDate()
        val tomorrow = today.plusDays(1)
        val parsed = events.mapNotNull { ev ->
            val start = runCatching { Instant.parse(ev.startIso) }.getOrNull() ?: return@mapNotNull null
            val end = runCatching { Instant.parse(ev.endIso) }.getOrNull() ?: start
            if (!end.isAfter(now)) return@mapNotNull null
            Triple(ev, start, end)
        }.sortedWith(compareBy<Triple<CalendarEvent, Instant, Instant>> { it.second }.thenBy { it.first.id })

        return parsed.take(limit).map { (ev, start, _) ->
            val localStart = start.atZone(zone)
            val eventDate: LocalDate = if (ev.allDay) {
                start.atZone(ZoneId.of("UTC")).toLocalDate()
            } else {
                localStart.toLocalDate()
            }
            val dayLabel = when (eventDate) {
                today -> "Today"
                tomorrow -> "Tomorrow"
                else -> eventDate.format(dayFmt)
            }
            val timePart = if (ev.allDay) "$dayLabel · All day" else "$dayLabel · ${localStart.format(timeFmt)}"
            val loc = ev.location.trim()
            val subtitle = if (loc.isNotEmpty()) "$timePart · $loc" else timePart
            WidgetEventItem(
                id = ev.id,
                title = ev.title.ifBlank { "(Untitled event)" },
                subtitle = subtitle,
                colorHex = colorByCalendar[ev.calendarId] ?: "#FF9A55",
            )
        }
    }
}

class CalendarWidgetProvider : AppWidgetProvider() {

    override fun onUpdate(context: Context, appWidgetManager: AppWidgetManager, appWidgetIds: IntArray) {
        if (appWidgetIds.isEmpty()) return
        val pending = goAsync()
        scope.launch {
            try {
                refreshAll(context.applicationContext, appWidgetManager, appWidgetIds)
            } finally {
                pending.finish()
            }
        }
    }

    override fun onReceive(context: Context, intent: Intent) {
        super.onReceive(context, intent)
        if (intent.action == ACTION_REFRESH) {
            val mgr = AppWidgetManager.getInstance(context)
            val ids = mgr.getAppWidgetIds(ComponentName(context, CalendarWidgetProvider::class.java))
            if (ids.isEmpty()) return
            val pending = goAsync()
            scope.launch {
                try {
                    refreshAll(context.applicationContext, mgr, ids)
                } finally {
                    pending.finish()
                }
            }
        }
    }

    companion object {
        const val ACTION_REFRESH = "de.finalcloud.app.widget.ACTION_REFRESH_CALENDAR"
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

        private data class RowIds(val row: Int, val bar: Int, val title: Int, val subtitle: Int)

        private val rows = listOf(
            RowIds(R.id.widget_event_1, R.id.widget_event_1_bar, R.id.widget_event_1_title, R.id.widget_event_1_sub),
            RowIds(R.id.widget_event_2, R.id.widget_event_2_bar, R.id.widget_event_2_title, R.id.widget_event_2_sub),
            RowIds(R.id.widget_event_3, R.id.widget_event_3_bar, R.id.widget_event_3_title, R.id.widget_event_3_sub),
            RowIds(R.id.widget_event_4, R.id.widget_event_4_bar, R.id.widget_event_4_title, R.id.widget_event_4_sub),
            RowIds(R.id.widget_event_5, R.id.widget_event_5_bar, R.id.widget_event_5_title, R.id.widget_event_5_sub),
        )

        private fun cacheFile(context: Context): File = File(context.noBackupFilesDir, "calendar-widget-cache.json")

        fun requestRefresh(context: Context) {
            val appCtx = context.applicationContext
            CalendarMonthWidgetProvider.requestRefresh(appCtx)
            val mgr = AppWidgetManager.getInstance(appCtx)
            val ids = mgr.getAppWidgetIds(ComponentName(appCtx, CalendarWidgetProvider::class.java))
            if (ids.isEmpty()) return
            scope.launch { refreshAll(appCtx, mgr, ids) }
        }

        fun clearCacheAndRefresh(context: Context) {
            val appCtx = context.applicationContext
            runCatching { cacheFile(appCtx).delete() }
            CalendarMonthWidgetProvider.clearCacheAndRefresh(appCtx)
            requestRefresh(appCtx)
        }

        private suspend fun refreshAll(context: Context, mgr: AppWidgetManager, ids: IntArray) {
            val app = context.applicationContext as? FinalCloud
            val session = app?.session?.value
            if (session == null) {
                render(context, mgr, ids, emptyList(), "Sign in to FinalCloud to view upcoming events")
                return
            }
            if (session.expired.value) {
                render(context, mgr, ids, emptyList(), "Session expired — open FinalCloud to sign in")
                return
            }

            val zone = ZoneId.systemDefault()
            val now = ZonedDateTime.now(zone)
            val fromIso = now.toLocalDate().atStartOfDay(zone).toInstant().toString()
            val toIso = now.plusDays(14).toInstant().toString()

            val fetched = runCatching {
                val calendars = runCatching { session.api.calendars() }.getOrDefault(emptyList())
                val events = session.api.calendarEvents(fromIso, toIso)
                CalendarWidgetFormatter.formatUpcoming(events, calendars, now.toInstant(), zone, rows.size)
            }

            if (fetched.isSuccess) {
                val items = fetched.getOrDefault(emptyList())
                runCatching { cacheFile(context).writeText(wire.encodeToString(items)) }
                val emptyMsg = if (items.isEmpty()) "No upcoming events in the next 14 days" else null
                render(context, mgr, ids, items, emptyMsg)
            } else {
                val cached = runCatching {
                    val file = cacheFile(context)
                    if (file.isFile) wire.decodeFromString<List<WidgetEventItem>>(file.readText()) else emptyList()
                }.getOrDefault(emptyList())
                val statusMsg = if (cached.isEmpty()) "Calendar unavailable · Tap refresh to retry" else null
                render(context, mgr, ids, cached, statusMsg)
            }
        }

        private fun openIntent(context: Context, deepLink: String, requestCode: Int): PendingIntent {
            val intent = Intent(context, MainActivity::class.java).apply {
                action = Intent.ACTION_VIEW
                data = deepLink.toUri()
                addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            }
            return PendingIntent.getActivity(
                context,
                requestCode,
                intent,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        }

        private fun refreshIntent(context: Context): PendingIntent {
            val intent = Intent(context, CalendarWidgetProvider::class.java).apply {
                action = ACTION_REFRESH
            }
            return PendingIntent.getBroadcast(
                context,
                900,
                intent,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        }

        private fun render(
            context: Context,
            mgr: AppWidgetManager,
            ids: IntArray,
            items: List<WidgetEventItem>,
            emptyMessage: String?,
        ) {
            val headerDate = CalendarWidgetFormatter.todayHeader()
            val openCalendar = openIntent(context, "finalcloud://calendar", 901)
            val refreshPi = refreshIntent(context)

            for (appWidgetId in ids) {
                val views = RemoteViews(context.packageName, R.layout.widget_calendar)
                views.setTextViewText(R.id.widget_date, headerDate)
                views.setOnClickPendingIntent(R.id.widget_header, openCalendar)
                views.setOnClickPendingIntent(R.id.widget_empty, openCalendar)
                views.setOnClickPendingIntent(R.id.widget_refresh, refreshPi)

                if (items.isEmpty()) {
                    views.setViewVisibility(R.id.widget_empty, View.VISIBLE)
                    views.setTextViewText(R.id.widget_empty, emptyMessage ?: "No upcoming events")
                    for (slot in rows) views.setViewVisibility(slot.row, View.GONE)
                } else {
                    views.setViewVisibility(R.id.widget_empty, View.GONE)
                    rows.forEachIndexed { idx, slot ->
                        val item = items.getOrNull(idx)
                        if (item == null) {
                            views.setViewVisibility(slot.row, View.GONE)
                        } else {
                            views.setViewVisibility(slot.row, View.VISIBLE)
                            views.setTextViewText(slot.title, item.title)
                            views.setTextViewText(slot.subtitle, item.subtitle)
                            val parsedColor = runCatching { Color.parseColor(item.colorHex) }.getOrDefault(0xFFFF9A55.toInt())
                            views.setInt(slot.bar, "setBackgroundColor", parsedColor)
                            views.setOnClickPendingIntent(
                                slot.row,
                                openIntent(context, "finalcloud://calendar/event/${item.id}", 910 + idx),
                            )
                        }
                    }
                }
                mgr.updateAppWidget(appWidgetId, views)
            }
        }
    }
}
