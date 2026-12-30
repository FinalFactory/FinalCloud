package de.finalcloud.app.push

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import androidx.core.net.toUri
import de.finalcloud.app.FinalCloud
import de.finalcloud.app.MainActivity
import de.finalcloud.app.R
import de.finalcloud.app.Session

object DisconnectedNotification {
    const val CHANNEL_ID = "connection_alert"
    const val NOTIFICATION_ID = 102
    const val ACTION_REPOST = "de.finalcloud.app.action.REPOST_DISCONNECTED"
    const val ACTION_DISABLE = "de.finalcloud.app.action.DISABLE_DISCONNECTED_ALERT"
    const val DISCONNECT_GRACE_MS = 5_000L

    private const val FLAGS = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT

    /**
     * Pure eligibility check for the persistent disconnected alert.
     * Never shows when server setup is missing, session is expired, push or alert is disabled,
     * or the server connection is currently live.
     */
    fun shouldShow(
        hasSession: Boolean,
        sessionExpired: Boolean,
        pushEnabled: Boolean,
        alertEnabled: Boolean,
        connected: Boolean,
    ): Boolean = hasSession && !sessionExpired && pushEnabled && alertEnabled && !connected

    fun ensureChannel(context: Context) {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(
                CHANNEL_ID,
                "Disconnected from server",
                NotificationManager.IMPORTANCE_DEFAULT,
            ).apply {
                description = "Persistent alert shown while FinalCloud cannot reach your server"
            },
        )
    }

    fun show(context: Context, session: Session, noNetwork: Boolean, silent: Boolean = false) {
        val app = context.applicationContext as FinalCloud
        if (!shouldShow(
                hasSession = app.session.value === session,
                sessionExpired = session.expired.value,
                pushEnabled = app.pushEnabled.value,
                alertEnabled = app.offlineAlertEnabled.value,
                connected = session.connected.value,
            )
        ) {
            clear(context)
            return
        }
        val manager = context.getSystemService(NotificationManager::class.java)
        if (!manager.areNotificationsEnabled()) return
        ensureChannel(context)

        val host = session.api.origin.host
        val body = if (noNetwork) {
            "No network — waiting to reconnect to $host"
        } else {
            "Cannot reach $host — reconnecting…"
        }

        val openIntent = PendingIntent.getActivity(
            context,
            NOTIFICATION_ID,
            Intent(context, MainActivity::class.java).apply {
                action = Intent.ACTION_VIEW
                data = "finalcloud://settings".toUri()
                addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            },
            FLAGS,
        )

        // On Android 14+, non-foreground ongoing notifications can be swiped away;
        // repost silently if the server is still disconnected and alerts remain enabled.
        val repostIntent = PendingIntent.getBroadcast(
            context,
            NOTIFICATION_ID,
            Intent(context, PushActionReceiver::class.java).apply {
                action = ACTION_REPOST
                data = "finalcloud-action://repost-disconnected/${session.key}".toUri()
                putExtra("key", session.key)
                putExtra("no_network", noNetwork)
            },
            FLAGS,
        )

        val disableIntent = PendingIntent.getBroadcast(
            context,
            NOTIFICATION_ID + 1,
            Intent(context, PushActionReceiver::class.java).apply {
                action = ACTION_DISABLE
                data = "finalcloud-action://disable-disconnected/${session.key}".toUri()
                putExtra("key", session.key)
            },
            FLAGS,
        )

        val notification = NotificationCompat.Builder(context, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_finalcloud)
            .setContentTitle("Not connected to FinalCloud")
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setOngoing(true)
            .setAutoCancel(false)
            .setOnlyAlertOnce(true)
            .setSilent(silent)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setContentIntent(openIntent)
            .setDeleteIntent(repostIntent)
            .addAction(
                NotificationCompat.Action.Builder(0, "Disable", disableIntent)
                    .setAuthenticationRequired(true)
                    .build(),
            )
            .build()

        manager.notify(NOTIFICATION_ID, notification)
    }

    fun clear(context: Context) {
        context.getSystemService(NotificationManager::class.java).cancel(NOTIFICATION_ID)
    }
}
