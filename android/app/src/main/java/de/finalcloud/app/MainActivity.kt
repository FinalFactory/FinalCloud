package de.finalcloud.app

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.*
import androidx.lifecycle.compose.LifecycleResumeEffect
import de.finalcloud.app.push.*
import de.finalcloud.app.data.Pairing

class MainActivity : ComponentActivity() {
    private var pairing by mutableStateOf<Pairing?>(null)
    private var destination by mutableStateOf<Destination?>(null)
    private val requestNotifications = registerForActivityResult(ActivityResultContracts.RequestPermission()) { allowed ->
        (application as FinalCloud).setPush(allowed)
        if (!allowed) Toast.makeText(this,
            "Private push is off. Allow notifications in Android settings for mail and approval alerts.",
            Toast.LENGTH_LONG).show()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val app = application as FinalCloud
        if (savedInstanceState == null || intent.scheme == "finalcloud-pair") handleLink(intent)
        setContent {
            val session by app.session.collectAsState()
            val enabled by app.pushEnabled.collectAsState()
            LifecycleResumeEffect(session, enabled) {
                if (session?.expired?.value == false && enabled) {
                    if (Build.VERSION.SDK_INT >= 33 &&
                        checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                        requestNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
                    } else {
                        startForegroundService(Intent(this@MainActivity, FinalCloudPushService::class.java))
                    }
                }
                onPauseOrDispose {}
            }
            LaunchedEffect(session) {
                if (session != null && pairing != null) {
                    pairing = null
                    intent.data = null
                }
            }
            FinalCloudApp(app, session, destination, pairing) { destination = null }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleLink(intent)
    }

    private fun handleLink(intent: Intent) {
        if (intent.scheme == "finalcloud-pair") {
            val link = Pairing.parse(intent.dataString)
            when {
                link == null -> Toast.makeText(this, "Invalid pairing link", Toast.LENGTH_LONG).show()
                (application as FinalCloud).session.value != null ->
                    Toast.makeText(this, "Sign out before pairing another account.", Toast.LENGTH_LONG).show()
                else -> {
                    destination = null
                    pairing = link
                    return
                }
            }
            intent.data = null
        } else {
            pairing = null
            destination = DeepLinkParser.parse(intent.dataString)
        }
    }
}
