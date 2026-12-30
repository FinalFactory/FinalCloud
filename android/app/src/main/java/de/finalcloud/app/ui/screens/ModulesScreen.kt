package de.finalcloud.app.ui.screens

import android.content.ActivityNotFoundException
import android.content.Intent
import android.os.PowerManager
import android.provider.Settings
import android.widget.Toast
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import de.finalcloud.app.*
import de.finalcloud.app.data.Module
import de.finalcloud.app.data.ModuleMenu
import de.finalcloud.app.ui.theme.*
import kotlinx.coroutines.flow.update

@Composable
fun SettingsScreen(
    app: FinalCloud,
    session: Session,
    modules: ModuleMenu,
    onOpenMenu: () -> Unit,
    pendingApprovals: Int,
    open: (Module) -> Unit,
) {
    val skin = LocalSkin.current
    val c = skin.colors
    val enabled by app.pushEnabled.collectAsState()
    val offlineAlert by app.offlineAlertEnabled.collectAsState()
    val expired by session.expired.collectAsState()
    val connected by session.connected.collectAsState()
    var confirm by remember { mutableStateOf(false) }
    val expanded = remember { mutableStateMapOf<String, Boolean>() }

    Column(Modifier.fillMaxSize()) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MenuIconButton(onOpenMenu, pendingApprovals)
            Text("Settings", Modifier.weight(1f).padding(horizontal = 4.dp), style = FinalCloudType.title)
            IconButton({ session.refresh.update { it + 1 } }) {
                Icon(Icons.Default.Refresh, contentDescription = "Refresh")
            }
        }
        HorizontalDivider()
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(16.dp),
            verticalArrangement = Arrangement.spacedBy(skin.gap),
        ) {
            item { Text("FinalCloud", style = FinalCloudType.titleSm, color = c.textMuted) }
            item {
                OutlinedCard(
                    onClick = { open(Module("core", "Core Settings", "/settings/account")) },
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    Row(Modifier.padding(skin.gap), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text("Core Settings", style = FinalCloudType.titleSm)
                            Text(
                                "Account, passkeys, appearance & module store",
                                style = FinalCloudType.meta,
                                color = c.textMuted,
                            )
                        }
                        Text("›", style = FinalCloudType.titleLg, color = c.accent)
                    }
                }
            }
            if (modules.settings.isNotEmpty()) {
                item {
                    Text(
                        "Module Settings",
                        Modifier.padding(top = 4.dp),
                        style = FinalCloudType.titleSm,
                        color = c.textMuted,
                    )
                }
                items(modules.settings, key = { it.path }) { module ->
                    if (module.items.isNotEmpty()) {
                        val isOpen = expanded[module.id] ?: true
                        OutlinedCard(modifier = Modifier.fillMaxWidth()) {
                            Column {
                                Surface(
                                    onClick = { expanded[module.id] = !isOpen },
                                    color = c.surfacePanel,
                                ) {
                                    Row(
                                        Modifier.fillMaxWidth().padding(skin.gap),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Column(Modifier.weight(1f)) {
                                            Text(module.label, style = FinalCloudType.titleSm)
                                            Text(
                                                if (!module.healthy) "Check availability" else "${module.items.size} sections",
                                                style = FinalCloudType.meta,
                                                color = if (!module.healthy) c.warning else c.textMuted,
                                            )
                                        }
                                        Icon(
                                            if (isOpen) Icons.Default.KeyboardArrowUp else Icons.Default.KeyboardArrowDown,
                                            contentDescription = if (isOpen) "Collapse" else "Expand",
                                            tint = c.textMuted,
                                        )
                                    }
                                }
                                if (isOpen) {
                                    module.items.forEach { sub ->
                                        HorizontalDivider()
                                        Surface(
                                            onClick = {
                                                open(
                                                    Module(
                                                        id = module.id,
                                                        label = "${module.label} · ${sub.label}",
                                                        path = sub.path,
                                                        healthy = module.healthy,
                                                    )
                                                )
                                            },
                                            color = c.surfaceRaised,
                                        ) {
                                            Row(
                                                Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                Text(sub.label, Modifier.weight(1f), style = FinalCloudType.body)
                                                Text("›", style = FinalCloudType.title, color = c.accent)
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    } else {
                        OutlinedCard(onClick = { open(module) }, modifier = Modifier.fillMaxWidth()) {
                            Row(Modifier.padding(skin.gap), verticalAlignment = Alignment.CenterVertically) {
                                Column(Modifier.weight(1f)) {
                                    Text(module.label, style = FinalCloudType.titleSm)
                                    val description = when {
                                        !module.healthy -> "Check availability"
                                        module.id == "core.mail" -> "Accounts, providers and rules"
                                        module.id == "core.calendar" -> "Calendars and ICS import/export"
                                        else -> module.id
                                    }
                                    Text(
                                        description,
                                        style = FinalCloudType.meta,
                                        color = if (!module.healthy) c.warning else c.textMuted,
                                    )
                                }
                                Text("›", style = FinalCloudType.titleLg, color = c.accent)
                            }
                        }
                    }
                }
            }
            item {
                HorizontalDivider(Modifier.padding(top = 4.dp))
                Text(session.api.origin.host, Modifier.padding(top = 12.dp), style = FinalCloudType.titleSm)
                Row(
                    Modifier.fillMaxWidth().padding(top = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Text("Private push", style = FinalCloudType.titleSm)
                        val (status, tone) = when {
                            expired -> "Session expired" to c.danger
                            !enabled -> "Off" to c.textMuted
                            connected -> "WebSocket live" to c.success
                            else -> "Reconnecting…" to c.warning
                        }
                        Surface(shape = FinalCloudSpace.pill, color = tone.copy(alpha = .14f)) {
                            Text(
                                "●  $status",
                                Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                                color = tone,
                                style = FinalCloudType.caption,
                            )
                        }
                    }
                    Switch(enabled, app::setPush, enabled = !expired)
                }
                Row(
                    Modifier.fillMaxWidth().padding(top = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f).padding(end = 12.dp)) {
                        Text("Disconnected alert", style = FinalCloudType.titleSm)
                        Text(
                            "Persistent notification while unreachable — clears automatically when reconnected",
                            style = FinalCloudType.meta,
                            color = c.textMuted,
                        )
                    }
                    Switch(offlineAlert, app::setOfflineAlert, enabled = enabled && !expired)
                }
                if (enabled && !app.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(app.packageName)) {
                    Text(
                        "If alerts arrive late, allow unrestricted battery use for FinalCloud.",
                        Modifier.padding(top = 8.dp),
                        style = FinalCloudType.meta,
                        color = c.textMuted,
                    )
                    val intent = Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    TextButton({
                        try {
                            app.startActivity(intent)
                        } catch (_: ActivityNotFoundException) {
                            Toast.makeText(app, "Open Battery in system settings.", Toast.LENGTH_LONG).show()
                        }
                    }) { Text("Battery settings") }
                }
                TextButton({ confirm = true }) { Text("Sign out", color = c.danger) }
            }
        }
    }
    if (confirm) {
        AlertDialog(
            onDismissRequest = { confirm = false },
            title = { Text("Sign out?") },
            text = { Text("This clears cached mail and stops push on this device.") },
            confirmButton = { TextButton(app::logout) { Text("Sign out") } },
            dismissButton = { TextButton({ confirm = false }) { Text("Cancel") } },
        )
    }
}
