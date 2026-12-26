package de.finalcloud.app.push

import android.app.NotificationManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import de.finalcloud.app.FinalCloud

class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED && intent.action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        val app = context.applicationContext as FinalCloud
        if (app.session.value == null || !app.pushEnabled.value ||
            !app.getSystemService(NotificationManager::class.java).areNotificationsEnabled()) return
        try {
            app.startForegroundService(Intent(app, FinalCloudPushService::class.java))
        } catch (e: IllegalStateException) {
            // Background launches may be restricted. MainActivity retries on resume.
            Log.w("FinalCloud", "Push start deferred until next launch", e)
        }
    }
}
