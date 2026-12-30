@file:Suppress("DEPRECATION")

package de.finalcloud.app

import android.app.Application
import android.app.NotificationManager
import android.content.Intent
import android.content.SharedPreferences
import android.util.Log
import android.webkit.CookieManager
import android.webkit.WebStorage
import androidx.core.content.edit
import androidx.room.Room
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey
import android.net.ConnectivityManager
import de.finalcloud.app.data.*
import de.finalcloud.app.push.DisconnectedNotification
import de.finalcloud.app.push.FinalCloudPushService
import de.finalcloud.app.widget.CalendarWidgetProvider
import java.io.File
import java.security.KeyStore
import java.util.UUID
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.*

class FinalCloud : Application() {
    private val pushIntent by lazy { Intent(this, FinalCloudPushService::class.java) }
    private var stored: SharedPreferences? = null
    private val prefs get() = stored ?: openPreferences().also { stored = it }
    private fun openPreferences() =
        EncryptedSharedPreferences.create(this, "session",
            MasterKey.Builder(this).setKeyScheme(MasterKey.KeyScheme.AES256_GCM).build(),
            EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
            EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM)

    val session = MutableStateFlow<Session?>(null)
    val pushEnabled = MutableStateFlow(false)
    val offlineAlertEnabled = MutableStateFlow(true)

    private fun resetEncryptedStorage() {
        stored = null
        runCatching { deleteSharedPreferences("session") }
        runCatching {
            KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
                .deleteEntry(MasterKey.DEFAULT_MASTER_KEY_ALIAS)
        }
    }

    override fun onCreate() {
        super.onCreate()
        runCatching {
            pushEnabled.value = prefs.getBoolean("push", true)
            offlineAlertEnabled.value = prefs.getBoolean("offline_alert", true)
            prefs.getString("token", null)?.let { token ->
                session.value = Session(this, requireNotNull(prefs.getString("url", null)), token,
                    requireNotNull(prefs.getString("user", null)), requireNotNull(prefs.getString("key", null)))
            }
        }.onFailure {
            Log.w("FinalCloud", "Encrypted session store reset on startup", it)
            // A restored keyset may no longer be readable by this device's Keystore.
            session.value = null
            pushEnabled.value = false
            offlineAlertEnabled.value = true
            resetEncryptedStorage()
            runCatching { CookieManager.getInstance().removeAllCookies(null) }
        }
    }

    suspend fun login(url: String, username: String, password: String, device: String) {
        val origin = serverOrigin(url)
        val result = FinalCloudApi(origin).login(username.trim(), password, device.trim())
        saveSession(origin, result)
    }

    suspend fun pair(url: String, code: String, device: String) {
        val origin = serverOrigin(url)
        val result = FinalCloudApi(origin).pair(requireNotNull(Pairing.normalize(code)), device.trim())
        saveSession(origin, result)
    }

    private suspend fun saveSession(origin: okhttp3.HttpUrl, result: JsonObject) {
        val token = result.string("token")?.takeIf { it.matches(Regex("[A-Za-z0-9._~+/=-]+")) }
            ?: error("Server response missing valid session token")
        val user = result.obj("user")?.string("id")?.takeIf { it.isNotBlank() }
            ?: error("Server response missing user id")
        val key = UUID.randomUUID().toString()
        withContext(Dispatchers.IO) {
            fun write() {
                prefs.edit(commit = true) {
                    putBoolean("push", pushEnabled.value)
                    putBoolean("offline_alert", offlineAlertEnabled.value)
                    putString("url", origin.toString())
                    putString("token", token)
                    putString("user", user)
                    putString("key", key)
                }
            }
            try {
                write()
            } catch (first: Exception) {
                Log.w("FinalCloud", "Retrying session save after Keystore reset", first)
                resetEncryptedStorage()
                write()
            }
        }
        session.value = Session(this, origin.toString(), token, user, key)
        CalendarWidgetProvider.requestRefresh(this)
    }

    fun setPush(enabled: Boolean) {
        prefs.edit { putBoolean("push", enabled) }
        pushEnabled.value = enabled
        if (!enabled) {
            stopService(pushIntent)
            DisconnectedNotification.clear(this)
        }
    }

    fun setOfflineAlert(enabled: Boolean) {
        prefs.edit { putBoolean("offline_alert", enabled) }
        offlineAlertEnabled.value = enabled
        if (!enabled) {
            DisconnectedNotification.clear(this)
        } else {
            val active = session.value
            if (active != null && !active.connected.value && !active.expired.value && pushEnabled.value) {
                val noNetwork = getSystemService(ConnectivityManager::class.java).activeNetwork == null
                DisconnectedNotification.show(this, active, noNetwork = noNetwork)
            }
        }
    }

    fun logout() {
        val old = session.value ?: return
        session.value = null
        stopService(pushIntent)
        DisconnectedNotification.clear(this)
        prefs.edit {
            clear()
            putBoolean("push", pushEnabled.value)
            putBoolean("offline_alert", offlineAlertEnabled.value)
        }
        getSystemService(NotificationManager::class.java).cancelAll()
        CookieManager.getInstance().removeAllCookies(null)
        WebStorage.getInstance().deleteAllData()
        CalendarWidgetProvider.clearCacheAndRefresh(this)
        CoroutineScope(Dispatchers.IO).launch {
            old.close()
            runCatching { old.api.logout() }
        }
    }
}

class Session(private val app: FinalCloud, url: String, val token: String, val user: String, val key: String) {
    val api = FinalCloudApi(serverOrigin(url), token)
    val attachments = File(app.cacheDir, "attachments/$key")
    val cookie = "finalcloud_session=$token; Secure; HttpOnly; SameSite=Lax; Path=/"
    private val db = Room.databaseBuilder(app, FinalCloudDatabase::class.java, "mail-$key.db")
        .fallbackToDestructiveMigration(dropAllTables = true)
        .build()
    val dao = db.mail()
    val refresh = MutableStateFlow(0)
    val approvals = MutableStateFlow<List<Approval>>(emptyList())
    val expired = MutableStateFlow(false)
    val connected = MutableStateFlow(false)
    private val mailLock = Mutex()
    private val approvalLock = Mutex()

    suspend fun sync(account: String?, folder: MailFolder, term: String) = mailLock.withLock {
        val rows = api.messages(account, folder, term)
        dao.upsert(rows)
        rows.map { it.id }
    }

    suspend fun detail(id: String) = mailLock.withLock {
        val (message, body) = api.detail(id, dao.isDeleted(id) == true)
        dao.saveDetail(message, body)
        message
    }

    suspend fun patch(id: String, change: MailChange) = mailLock.withLock {
        api.patch(id, change)
        val effectiveRead = if (change.spam == true) true else change.read
        val effectiveArchived = if (change.spam == true) false else change.archived
        dao.flags(id, effectiveRead, effectiveArchived, change.starred, change.deleted, change.spam)
        if (change.spam == true) {
            dao.senderOf(id)?.takeIf(String::isNotBlank)?.let { dao.markSenderSpam(it) }
        }
        refresh.update { it + 1 }
    }

    suspend fun approvals() = approvalLock.withLock {
        approvals.value = api.approvals().filter { it.status == "pending" }
    }

    suspend fun resolve(id: String, approve: Boolean) = approvalLock.withLock {
        api.resolve(id, approve)
        approvals.value = approvals.value.filterNot { it.id == id }
        app.getSystemService(NotificationManager::class.java).cancel("approval/$id", 1)
    }

    suspend fun close() = mailLock.withLock {
        attachments.deleteRecursively()
        db.close()
        app.deleteDatabase("mail-$key.db")
    }
}
