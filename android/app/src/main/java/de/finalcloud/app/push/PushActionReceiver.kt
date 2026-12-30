package de.finalcloud.app.push

import android.app.KeyguardManager
import android.app.NotificationManager
import android.content.*
import android.os.PersistableBundle
import android.widget.Toast
import de.finalcloud.app.FinalCloud
import de.finalcloud.app.data.*
import kotlinx.coroutines.*

fun Context.copyPrivate(label: String, value: String) {
    val clip = ClipData.newPlainText(label, value)
    clip.description.extras = PersistableBundle().apply {
        putBoolean("android.content.extra.IS_SENSITIVE", true)
    }
    getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
    if (android.os.Build.VERSION.SDK_INT < 33) Toast.makeText(this, "$label copied", Toast.LENGTH_SHORT).show()
}

class PushActionReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val app = context.applicationContext as FinalCloud
        val session = app.session.value ?: return
        if (intent.getStringExtra("key") != session.key || session.expired.value) return
        if (intent.action == DisconnectedNotification.ACTION_REPOST) {
            if (DisconnectedNotification.shouldShow(
                    hasSession = true,
                    sessionExpired = session.expired.value,
                    pushEnabled = app.pushEnabled.value,
                    alertEnabled = app.offlineAlertEnabled.value,
                    connected = session.connected.value,
                )
            ) {
                DisconnectedNotification.show(
                    app,
                    session,
                    noNetwork = intent.getBooleanExtra("no_network", false),
                    silent = true,
                )
            }
            return
        }
        if (app.getSystemService(KeyguardManager::class.java).isDeviceLocked) return
        if (intent.action == DisconnectedNotification.ACTION_DISABLE) {
            app.setOfflineAlert(false)
            return
        }
        val id = intent.data?.lastPathSegment?.takeIf(::validId) ?: return
        val tag = intent.getStringExtra("tag") ?: return
        val pending = goAsync()
        CoroutineScope(Dispatchers.Main.immediate).launch {
            try {
                withTimeout(8500) {
                    when (intent.action) {
                        "read" -> session.patch(id, MailChange(read = true))
                        "archive" -> session.patch(id, MailChange(archived = true))
                        "approve", "reject" -> session.resolve(id, intent.action == "approve")
                        "copy" -> {
                            val code = intent.getStringExtra("code") ?: return@withTimeout
                            app.copyPrivate("Verification code", code)
                            return@withTimeout
                        }
                        else -> return@withTimeout
                    }
                    if (app.session.value === session) app.getSystemService(NotificationManager::class.java).cancel(tag, 1)
                }
            } catch (e: Exception) {
                if (e is HttpFailure && e.status == 401) session.expired.value = true
                Toast.makeText(app, "Action failed. Open FinalCloud to retry.", Toast.LENGTH_LONG).show()
            } finally {
                pending.finish()
            }
        }
    }
}
