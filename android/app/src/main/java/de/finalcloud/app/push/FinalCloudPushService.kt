package de.finalcloud.app.push

import android.app.*
import android.content.*
import android.net.Uri
import android.net.Network
import android.net.ConnectivityManager
import android.os.*
import androidx.core.app.NotificationCompat
import androidx.core.net.toUri
import de.finalcloud.app.*
import de.finalcloud.app.data.*
import de.finalcloud.app.widget.CalendarWidgetProvider
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.serialization.json.jsonObject
import okhttp3.*

class FinalCloudPushService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val app get() = application as FinalCloud
    private val manager get() = getSystemService(NotificationManager::class.java)
    private var running: Session? = null
    private var connection: Job? = null
    private var disconnectAlertJob: Job? = null
    private var disconnectAlertShowing = false
    private val connectivity by lazy { getSystemService(ConnectivityManager::class.java) }
    private val network = MutableStateFlow<Network?>(null)
    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(current: Network) { network.value = current }
        override fun onLost(current: Network) { network.compareAndSet(current, null) }
    }
    private val recent = linkedMapOf<String, Push>()
    private val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT

    override fun onBind(intent: Intent?) = null

    override fun onCreate() {
        super.onCreate()
        manager.createNotificationChannels(listOf(
            NotificationChannel("connection", "Private connection", NotificationManager.IMPORTANCE_LOW),
            NotificationChannel("mail_normal", "Mail", NotificationManager.IMPORTANCE_DEFAULT),
            NotificationChannel("mail_high_2fa", "Priority mail and codes", NotificationManager.IMPORTANCE_HIGH),
            NotificationChannel("calendar", "Calendar", NotificationManager.IMPORTANCE_DEFAULT),
            NotificationChannel("desk", "Support Desk", NotificationManager.IMPORTANCE_HIGH),
            NotificationChannel("session", "Session status", NotificationManager.IMPORTANCE_DEFAULT),
            NotificationChannel("approvals", "Approvals", NotificationManager.IMPORTANCE_HIGH),
        ))
        DisconnectedNotification.ensureChannel(this)
        startForeground(100, status("Connecting to FinalCloud"))
        network.value = connectivity.activeNetwork
        connectivity.registerDefaultNetworkCallback(callback)
    }

    private fun status(text: String) = NotificationCompat.Builder(this, "connection")
        .setSmallIcon(R.drawable.ic_finalcloud).setContentTitle(text).setOngoing(true)
        .setOnlyAlertOnce(true).setContentIntent(open(null)).build()

    private fun scheduleDisconnectedAlert(session: Session, noNetwork: Boolean) {
        if (!DisconnectedNotification.shouldShow(
                hasSession = app.session.value === session,
                sessionExpired = session.expired.value,
                pushEnabled = app.pushEnabled.value,
                alertEnabled = app.offlineAlertEnabled.value,
                connected = session.connected.value,
            )
        ) {
            clearDisconnectedAlert()
            return
        }
        if (disconnectAlertShowing) {
            DisconnectedNotification.show(this, session, noNetwork = noNetwork, silent = true)
            return
        }
        if (disconnectAlertJob?.isActive == true) return
        disconnectAlertJob = scope.launch {
            delay(DisconnectedNotification.DISCONNECT_GRACE_MS)
            if (app.session.value !== session || session.connected.value || session.expired.value) return@launch
            if (!app.pushEnabled.value || !app.offlineAlertEnabled.value) return@launch
            disconnectAlertShowing = true
            DisconnectedNotification.show(
                this@FinalCloudPushService,
                session,
                noNetwork = network.value == null,
                silent = false,
            )
        }
    }

    private fun clearDisconnectedAlert() {
        disconnectAlertJob?.cancel()
        disconnectAlertJob = null
        disconnectAlertShowing = false
        DisconnectedNotification.clear(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val session = app.session.value
        if (session == null || session.expired.value || !app.pushEnabled.value) {
            clearDisconnectedAlert()
            stopSelf()
            return START_NOT_STICKY
        }
        if (running !== session) {
            connection?.cancel()
            clearDisconnectedAlert()
            recent.clear()
            running = session
            connection = scope.launch {
                launch {
                    session.expired.first { it }
                    stopExpired(session)
                }
                launch {
                    app.offlineAlertEnabled.drop(1).collect { alertOn ->
                        if (!alertOn) {
                            clearDisconnectedAlert()
                        } else if (!session.connected.value && !session.expired.value && app.pushEnabled.value) {
                            disconnectAlertShowing = true
                            DisconnectedNotification.show(
                                this@FinalCloudPushService,
                                session,
                                noNetwork = network.value == null,
                                silent = false,
                            )
                        }
                    }
                }
                network.collectLatest { current ->
                    if (current != null) {
                        scheduleDisconnectedAlert(session, noNetwork = false)
                        connect(session)
                    } else {
                        session.connected.value = false
                        manager.notify(100, status("Waiting for network"))
                        scheduleDisconnectedAlert(session, noNetwork = true)
                    }
                }
            }
        }
        return START_STICKY
    }

    // One coroutine owns the socket. All callbacks return to its main dispatcher before touching state.
    private suspend fun connect(session: Session) {
        var backoff = 1000L
        while (currentCoroutineContext().isActive && session === app.session.value) {
            val end = CompletableDeferred<Int>()
            val start = SystemClock.elapsedRealtime()
            val socket = session.api.socket(object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    scope.launch {
                        if (end.isCompleted || app.session.value !== session) return@launch
                        session.connected.value = true
                        clearDisconnectedAlert()
                        session.refresh.update { it + 1 }
                        manager.notify(100, status("FinalCloud connected"))
                    }
                }

                override fun onMessage(webSocket: WebSocket, text: String) {
                    if (text.length > 256_000) return
                    val frame = runCatching { wire.parseToJsonElement(text).jsonObject }.getOrNull() ?: return
                    val push = PushPayloadParser.parse(frame, session.user)
                    scope.launch {
                        if (end.isCompleted || app.session.value !== session) return@launch
                        val payload = frame.obj("data")?.obj("payload")
                        if (frame.string("event") in setOf("mail.enriched", "mail.suspicious_prompt") && payload != null) {
                            val id = payload.string("message_id")?.takeIf(::validId) ?: return@launch
                            attempt({}) { session.dao.saveExtraction(Extraction(id, payload.toString())) }
                            // A calendar proposal may follow an appointment extraction.
                            if (payload.obj("extracted")?.obj("appointment") != null) {
                                delay(1000)
                                session.refresh.update { it + 1 }
                            }
                            return@launch
                        }
                        if (frame.string("event") == "approvals.resolved") {
                            payload?.string("approval_id")?.let { manager.cancel("approval/$it", 1) }
                            CalendarWidgetProvider.requestRefresh(this@FinalCloudPushService)
                        } else if (frame.string("event")?.startsWith("calendar.") == true) {
                            CalendarWidgetProvider.requestRefresh(this@FinalCloudPushService)
                        }
                        session.refresh.update { it + 1 }
                        if (push == null) return@launch
                        // Core emits mail.received even for historical, read and rule-muted messages.
                        // Enrich the paired notify.push without bypassing the server's suppression policy.
                        if (frame.string("event") == "mail.received") {
                            recent[push.tag] = push
                            if (recent.size > 64) recent.remove(recent.keys.first())
                        } else {
                            val mail = recent.remove(push.tag)
                            post(session, push.copy(code = push.code ?: mail?.code, body = push.body.ifBlank { mail?.body.orEmpty() }))
                        }
                    }
                }

                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                    webSocket.close(1000, null)
                    end.complete(0)
                }
                override fun onClosed(webSocket: WebSocket, code: Int, reason: String) { end.complete(0) }
                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    end.complete(response?.code ?: 0)
                }
            })
            val statusCode = try { end.await() } finally {
                end.cancel()
                socket.cancel()
                session.connected.value = false
            }
            if (statusCode == 401) {
                session.expired.value = true
                return
            }
            if (SystemClock.elapsedRealtime() - start > 60_000) backoff = 1000L
            manager.notify(100, status("Offline · reconnecting"))
            scheduleDisconnectedAlert(session, noNetwork = network.value == null)
            delay(backoff)
            backoff = (2 * backoff).coerceAtMost(60_000L)
        }
    }

    private fun stopExpired(session: Session) {
        if (app.session.value !== session) return
        connection?.cancel()
        clearDisconnectedAlert()
        if (manager.areNotificationsEnabled()) {
            manager.notify(101, NotificationCompat.Builder(this, "session")
                .setSmallIcon(R.drawable.ic_finalcloud)
                .setContentTitle("Session expired — Sign in again")
                .setAutoCancel(true).setContentIntent(open(null)).build())
        }
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun open(link: String?) = PendingIntent.getActivity(this, 0,
        Intent(this, MainActivity::class.java).apply {
            action = Intent.ACTION_VIEW
            data = link?.let(Uri::parse)
            addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        }, flags)

    private fun post(session: Session, push: Push) {
        if (!manager.areNotificationsEnabled()) return
        val builder = NotificationCompat.Builder(this, push.channel)
            .setSmallIcon(R.drawable.ic_finalcloud).setContentTitle(push.title)
            .setContentText(push.body).setSubText(push.account).setAutoCancel(true)
            .setVisibility(NotificationCompat.VISIBILITY_SECRET)
            .setStyle(NotificationCompat.BigTextStyle().bigText(push.body))
        fun button(label: String, verb: String, id: String) {
            val intent = Intent(this, PushActionReceiver::class.java).apply {
                action = verb
                data = "finalcloud-action://$verb/${session.key}/$id".toUri()
                putExtra("key", session.key)
                putExtra("tag", push.tag)
                if (verb == "copy") putExtra("code", push.code)
            }
            val pending = PendingIntent.getBroadcast(this, 0, intent, flags)
            builder.addAction(NotificationCompat.Action.Builder(0, label, pending)
                .setAuthenticationRequired(true).build())
        }
        when (val dest = push.destination) {
            is Destination.Calendar -> {
                builder.setContentIntent(open("finalcloud://calendar" + (dest.id?.let { "/event/$it" } ?: "")))
                CalendarWidgetProvider.requestRefresh(this)
            }
            is Destination.Desk -> builder.setContentIntent(open("finalcloud://desk" + (dest.id?.let { "/conv/$it" } ?: "")))
            is Destination.Mail -> {
                builder.setContentIntent(open("finalcloud://mail" + (dest.id?.let { "/msg/$it" } ?: "")))
                dest.id?.let { id ->
                    if (push.code != null) button("Copy code", "copy", id)
                    button("Mark read", "read", id)
                    button("Archive", "archive", id)
                }
            }
            is Destination.Approvals -> {
                builder.setContentIntent(open("finalcloud://approvals" + (dest.id?.let { "/$it" } ?: "")))
                dest.id?.let {
                    button("Approve", "approve", it)
                    button("Reject", "reject", it)
                }
            }
            is Destination.Settings -> builder.setContentIntent(open("finalcloud://settings"))
        }
        manager.notify(push.tag, 1, builder.build())
    }

    override fun onDestroy() {
        clearDisconnectedAlert()
        connectivity.unregisterNetworkCallback(callback)
        scope.cancel()
        super.onDestroy()
    }
}
