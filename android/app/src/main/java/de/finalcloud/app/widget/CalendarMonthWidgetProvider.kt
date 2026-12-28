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
import androidx.core.content.edit
import androidx.core.net.toUri
import de.finalcloud.app.FinalCloud
import de.finalcloud.app.MainActivity
import de.finalcloud.app.R
import de.finalcloud.app.data.CalendarEvent
import de.finalcloud.app.data.CalendarInfo
import de.finalcloud.app.data.wire
import java.io.File
import java.time.DayOfWeek
import java.time.Instant
import java.time.LocalDate
import java.time.YearMonth
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.TextStyle
import java.time.temporal.TemporalAdjusters
import java.util.Locale
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable

@Serializable
data class MonthPillItem(
    val id: String,
    val title: String,
    val colorHex: String,
)

@Serializable
data class MonthDayCell(
    val dateIso: String,
    val dayOfMonth: Int,
    val inMonth: Boolean,
    val isToday: Boolean,
    val events: List<MonthPillItem>,
)

@Serializable
data class MonthGridSnapshot(
    val year: Int,
    val month: Int,
    val cells: List<MonthDayCell>,
)

object CalendarMonthGridBuilder {
    private val monthOnlyFmt = DateTimeFormatter.ofPattern("LLLL", Locale.getDefault())
    private val monthYearFmt = DateTimeFormatter.ofPattern("LLLL yyyy", Locale.getDefault())

    fun titleFor(target: YearMonth, today: LocalDate): String {
        val fmt = if (target.year == today.year) monthOnlyFmt else monthYearFmt
        val raw = target.atDay(1).format(fmt)
        return raw.replaceFirstChar { if (it.isLowerCase()) it.titlecase(Locale.getDefault()) else it.toString() }
    }

    fun contrastTextColor(hexColor: String): Int {
        val hex = hexColor.removePrefix("#")
        if (hex.length != 6) return 0xFFFFFFFF.toInt()
        val rgb = hex.toIntOrNull(16) ?: return 0xFFFFFFFF.toInt()
        val r = (rgb shr 16) and 0xFF
        val g = (rgb shr 8) and 0xFF
        val b = rgb and 0xFF
        val lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255.0
        return if (lum > 0.60) 0xFF11151B.toInt() else 0xFFFFFFFF.toInt()
    }

    fun gridRange(target: YearMonth): Pair<LocalDate, LocalDate> {
        val firstOfMonth = target.atDay(1)
        val gridStart = firstOfMonth.with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY))
        val gridEnd = gridStart.plusDays(41)
        return gridStart to gridEnd
    }

    fun build(
        target: YearMonth,
        events: List<CalendarEvent>,
        calendars: List<CalendarInfo>,
        today: LocalDate = LocalDate.now(),
        zone: ZoneId = ZoneId.systemDefault(),
        maxEventsPerDay: Int = 4,
    ): MonthGridSnapshot {
        val (gridStart, gridEnd) = gridRange(target)
        val colorByCalendar = calendars.associate { it.id to CalendarWidgetFormatter.safeHexColor(it.color) }

        data class SpanEvent(
            val id: String,
            val title: String,
            val colorHex: String,
            val allDay: Boolean,
            val startInstant: Instant,
            val firstDay: LocalDate,
            val lastDayInclusive: LocalDate,
        )

        val spans = events.mapNotNull { ev ->
            val start = runCatching { Instant.parse(ev.startIso) }.getOrNull() ?: return@mapNotNull null
            val end = runCatching { Instant.parse(ev.endIso) }.getOrNull() ?: start
            val firstDay: LocalDate
            val lastDay: LocalDate
            if (ev.allDay) {
                firstDay = start.atZone(ZoneId.of("UTC")).toLocalDate()
                val endDate = end.atZone(ZoneId.of("UTC")).toLocalDate()
                lastDay = if (endDate.isAfter(firstDay)) endDate.minusDays(1) else firstDay
            } else {
                firstDay = start.atZone(zone).toLocalDate()
                val endZoned = end.atZone(zone)
                val endDate = if (end.isAfter(start) && endZoned.toLocalTime().toSecondOfDay() == 0) {
                    endZoned.toLocalDate().minusDays(1)
                } else {
                    endZoned.toLocalDate()
                }
                lastDay = if (endDate.isBefore(firstDay)) firstDay else endDate
            }
            if (lastDay.isBefore(gridStart) || firstDay.isAfter(gridEnd)) return@mapNotNull null
            SpanEvent(
                id = ev.id,
                title = ev.title.ifBlank { "(Untitled)" },
                colorHex = colorByCalendar[ev.calendarId] ?: "#FF9A55",
                allDay = ev.allDay,
                startInstant = start,
                firstDay = firstDay,
                lastDayInclusive = lastDay,
            )
        }.sortedWith(compareByDescending<SpanEvent> { it.allDay }.thenBy { it.startInstant }.thenBy { it.id })

        val cells = (0 until 42).map { offset ->
            val date = gridStart.plusDays(offset.toLong())
            val matching = spans
                .filter { !date.isBefore(it.firstDay) && !date.isAfter(it.lastDayInclusive) }
                .take(maxEventsPerDay)
                .map { MonthPillItem(it.id, it.title, it.colorHex) }
            MonthDayCell(
                dateIso = date.toString(),
                dayOfMonth = date.dayOfMonth,
                inMonth = date.year == target.year && date.monthValue == target.monthValue,
                isToday = date == today,
                events = matching,
            )
        }
        return MonthGridSnapshot(target.year, target.monthValue, cells)
    }
}

class CalendarMonthWidgetProvider : AppWidgetProvider() {

    override fun onUpdate(context: Context, appWidgetManager: AppWidgetManager, appWidgetIds: IntArray) {
        if (appWidgetIds.isEmpty()) return
        val pending = goAsync()
        scope.launch {
            try {
                refreshIds(context.applicationContext, appWidgetManager, appWidgetIds)
            } finally {
                pending.finish()
            }
        }
    }

    override fun onDeleted(context: Context, appWidgetIds: IntArray) {
        val prefs = prefs(context)
        prefs.edit {
            for (id in appWidgetIds) {
                remove("offset_$id")
            }
        }
        for (id in appWidgetIds) {
            runCatching { cacheFile(context, id).delete() }
        }
    }

    override fun onReceive(context: Context, intent: Intent) {
        super.onReceive(context, intent)
        val action = intent.action ?: return
        if (action !in setOf(ACTION_PREV_MONTH, ACTION_NEXT_MONTH, ACTION_RESET_MONTH, ACTION_REFRESH)) return
        val mgr = AppWidgetManager.getInstance(context)
        val singleId = intent.getIntExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, AppWidgetManager.INVALID_APPWIDGET_ID)
        val ids = if (singleId != AppWidgetManager.INVALID_APPWIDGET_ID) {
            intArrayOf(singleId)
        } else {
            mgr.getAppWidgetIds(ComponentName(context, CalendarMonthWidgetProvider::class.java))
        }
        if (ids.isEmpty()) return

        if (singleId != AppWidgetManager.INVALID_APPWIDGET_ID) {
            val prefs = prefs(context)
            val current = prefs.getInt("offset_$singleId", 0)
            val updated = when (action) {
                ACTION_PREV_MONTH -> (current - 1).coerceAtLeast(-24)
                ACTION_NEXT_MONTH -> (current + 1).coerceAtMost(24)
                ACTION_RESET_MONTH -> 0
                else -> current
            }
            if (updated != current) {
                prefs.edit { putInt("offset_$singleId", updated) }
            }
        }

        val pending = goAsync()
        scope.launch {
            try {
                refreshIds(context.applicationContext, mgr, ids)
            } finally {
                pending.finish()
            }
        }
    }

    companion object {
        const val ACTION_PREV_MONTH = "de.finalcloud.app.widget.ACTION_MONTH_PREV"
        const val ACTION_NEXT_MONTH = "de.finalcloud.app.widget.ACTION_MONTH_NEXT"
        const val ACTION_RESET_MONTH = "de.finalcloud.app.widget.ACTION_MONTH_RESET"
        const val ACTION_REFRESH = "de.finalcloud.app.widget.ACTION_MONTH_REFRESH"

        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val weekRowIds = intArrayOf(
            R.id.week_row_0, R.id.week_row_1, R.id.week_row_2,
            R.id.week_row_3, R.id.week_row_4, R.id.week_row_5,
        )
        private val weekdayIds = intArrayOf(
            R.id.wd_0, R.id.wd_1, R.id.wd_2, R.id.wd_3, R.id.wd_4, R.id.wd_5, R.id.wd_6,
        )

        private fun prefs(context: Context) =
            context.getSharedPreferences("calendar_month_widget", Context.MODE_PRIVATE)

        private fun cacheFile(context: Context, widgetId: Int): File =
            File(context.noBackupFilesDir, "calendar-month-widget-$widgetId.json")

        fun requestRefresh(context: Context) {
            val appCtx = context.applicationContext
            val mgr = AppWidgetManager.getInstance(appCtx)
            val ids = mgr.getAppWidgetIds(ComponentName(appCtx, CalendarMonthWidgetProvider::class.java))
            if (ids.isEmpty()) return
            scope.launch { refreshIds(appCtx, mgr, ids) }
        }

        fun clearCacheAndRefresh(context: Context) {
            val appCtx = context.applicationContext
            val mgr = AppWidgetManager.getInstance(appCtx)
            val ids = mgr.getAppWidgetIds(ComponentName(appCtx, CalendarMonthWidgetProvider::class.java))
            for (id in ids) runCatching { cacheFile(appCtx, id).delete() }
            if (ids.isNotEmpty()) {
                scope.launch { refreshIds(appCtx, mgr, ids) }
            }
        }

        private suspend fun refreshIds(context: Context, mgr: AppWidgetManager, ids: IntArray) {
            val app = context.applicationContext as? FinalCloud
            val session = app?.session?.value
            val zone = ZoneId.systemDefault()
            val today = LocalDate.now(zone)

            if (session == null) {
                for (id in ids) {
                    renderStatus(context, mgr, id, YearMonth.from(today), today, "Sign in to FinalCloud to view your calendar")
                }
                return
            }
            if (session.expired.value) {
                for (id in ids) {
                    renderStatus(context, mgr, id, YearMonth.from(today), today, "Session expired — open FinalCloud to sign in")
                }
                return
            }

            val calendars = runCatching { session.api.calendars() }.getOrDefault(emptyList())
            val p = prefs(context)

            for (id in ids) {
                val monthOffset = p.getInt("offset_$id", 0)
                val target = YearMonth.from(today).plusMonths(monthOffset.toLong())
                val (gridStart, gridEnd) = CalendarMonthGridBuilder.gridRange(target)
                val fromIso = gridStart.minusDays(1).atStartOfDay(zone).toInstant().toString()
                val toIso = gridEnd.plusDays(2).atStartOfDay(zone).toInstant().toString()

                val fetched = runCatching {
                    val events = session.api.calendarEvents(fromIso, toIso)
                    CalendarMonthGridBuilder.build(target, events, calendars, today, zone)
                }

                if (fetched.isSuccess) {
                    val snap = fetched.getOrThrow()
                    runCatching { cacheFile(context, id).writeText(wire.encodeToString(snap)) }
                    renderGrid(context, mgr, id, snap, today)
                } else {
                    val cached = runCatching {
                        val f = cacheFile(context, id)
                        if (f.isFile) wire.decodeFromString<MonthGridSnapshot>(f.readText()) else null
                    }.getOrNull()
                    if (cached != null && cached.year == target.year && cached.month == target.monthValue) {
                        renderGrid(context, mgr, id, cached, today)
                    } else {
                        val emptyGrid = CalendarMonthGridBuilder.build(target, emptyList(), calendars, today, zone)
                        renderGrid(context, mgr, id, emptyGrid, today)
                    }
                }
            }
        }

        private fun actionIntent(context: Context, action: String, widgetId: Int, codeOffset: Int): PendingIntent {
            val intent = Intent(context, CalendarMonthWidgetProvider::class.java).apply {
                this.action = action
                putExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, widgetId)
            }
            return PendingIntent.getBroadcast(
                context,
                widgetId * 100 + codeOffset,
                intent,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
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

        private fun bindHeader(context: Context, views: RemoteViews, widgetId: Int, target: YearMonth, today: LocalDate) {
            views.setTextViewText(R.id.month_title, CalendarMonthGridBuilder.titleFor(target, today))
            val isCurrentMonth = target == YearMonth.from(today)
            views.setOnClickPendingIntent(
                R.id.month_title,
                if (isCurrentMonth) openIntent(context, "finalcloud://calendar", widgetId * 100 + 1)
                else actionIntent(context, ACTION_RESET_MONTH, widgetId, 2),
            )
            views.setOnClickPendingIntent(R.id.btn_prev, actionIntent(context, ACTION_PREV_MONTH, widgetId, 3))
            views.setOnClickPendingIntent(R.id.btn_next, actionIntent(context, ACTION_NEXT_MONTH, widgetId, 4))
            views.setOnClickPendingIntent(
                R.id.btn_add,
                openIntent(context, "finalcloud://calendar/create", widgetId * 100 + 5),
            )
            val locale = Locale.getDefault()
            for (i in 0..6) {
                val dow = DayOfWeek.of(i + 1)
                views.setTextViewText(weekdayIds[i], dow.getDisplayName(TextStyle.NARROW, locale))
            }
        }

        private fun renderStatus(
            context: Context,
            mgr: AppWidgetManager,
            widgetId: Int,
            target: YearMonth,
            today: LocalDate,
            message: String,
        ) {
            val views = RemoteViews(context.packageName, R.layout.widget_calendar_month)
            bindHeader(context, views, widgetId, target, today)
            views.setViewVisibility(R.id.month_status, View.VISIBLE)
            views.setTextViewText(R.id.month_status, message)
            views.setOnClickPendingIntent(R.id.month_status, openIntent(context, "finalcloud://calendar", widgetId * 100 + 6))
            views.setViewVisibility(R.id.month_grid, View.GONE)
            mgr.updateAppWidget(widgetId, views)
        }

        private fun renderGrid(
            context: Context,
            mgr: AppWidgetManager,
            widgetId: Int,
            snapshot: MonthGridSnapshot,
            today: LocalDate,
        ) {
            val target = YearMonth.of(snapshot.year, snapshot.month)
            val views = RemoteViews(context.packageName, R.layout.widget_calendar_month)
            bindHeader(context, views, widgetId, target, today)
            views.setViewVisibility(R.id.month_status, View.GONE)
            views.setViewVisibility(R.id.month_grid, View.VISIBLE)

            for (rowIdx in 0 until 6) {
                val rowViewId = weekRowIds[rowIdx]
                views.removeAllViews(rowViewId)
                for (colIdx in 0 until 7) {
                    val cellIdx = rowIdx * 7 + colIdx
                    val cell = snapshot.cells.getOrNull(cellIdx) ?: continue
                    val cellViews = RemoteViews(context.packageName, R.layout.widget_month_cell)
                    cellViews.setTextViewText(R.id.cell_day, cell.dayOfMonth.toString())
                    if (cell.isToday) {
                        cellViews.setInt(R.id.cell_day, "setBackgroundResource", R.drawable.widget_month_today_bg)
                        cellViews.setTextColor(R.id.cell_day, 0xFF11151B.toInt())
                    } else {
                        cellViews.setInt(R.id.cell_day, "setBackgroundResource", 0)
                        cellViews.setTextColor(
                            R.id.cell_day,
                            if (cell.inMonth) 0xFFE2E8F0.toInt() else 0xFF64707D.toInt(),
                        )
                    }
                    cellViews.removeAllViews(R.id.cell_events)
                    for (ev in cell.events) {
                        val pillViews = RemoteViews(context.packageName, R.layout.widget_month_event_pill)
                        pillViews.setTextViewText(R.id.pill_text, ev.title)
                        val bgColor = runCatching { Color.parseColor(ev.colorHex) }.getOrDefault(0xFFFF9A55.toInt())
                        pillViews.setInt(R.id.pill_bg, "setColorFilter", bgColor)
                        pillViews.setTextColor(R.id.pill_text, CalendarMonthGridBuilder.contrastTextColor(ev.colorHex))
                        cellViews.addView(R.id.cell_events, pillViews)
                    }
                    cellViews.setOnClickPendingIntent(
                        R.id.cell_root,
                        openIntent(context, "finalcloud://calendar/date/${cell.dateIso}", widgetId * 100 + 20 + cellIdx),
                    )
                    views.addView(rowViewId, cellViews)
                }
            }
            mgr.updateAppWidget(widgetId, views)
        }
    }
}
