package de.finalcloud.app

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.*
import androidx.lifecycle.repeatOnLifecycle
import de.finalcloud.app.data.*
import de.finalcloud.app.push.Destination
import de.finalcloud.app.ui.screens.*
import de.finalcloud.app.ui.theme.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.update

private enum class Tab { Mail, Approvals, Modules }

suspend fun attempt(failure: (Exception) -> Unit, block: suspend () -> Unit) {
    try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        failure(e)
    }
}

@Composable
fun FinalCloudApp(app: FinalCloud, session: Session?, destination: Destination?, pairing: Pairing? = null, consumed: () -> Unit) {
    if (session == null) {
        FinalCloudTheme(remember { FinalCloudSkin() }) { LoginScreen(app, pairing) }
        return
    }
    key(session.key) {
        var skin by remember { mutableStateOf(FinalCloudSkin()) }
        var modules by remember { mutableStateOf(ModuleMenu()) }
        var offline by remember { mutableStateOf(false) }
        val expired by session.expired.collectAsStateWithLifecycle()
        val lifecycle = LocalLifecycleOwner.current.lifecycle
        LaunchedEffect(lifecycle) {
            lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
                launch {
                    // Core currently omits some remote resolution and skin events.
                    while (isActive) {
                        delay(60_000)
                        session.refresh.update { it + 1 }
                    }
                }
                session.refresh.collect {
                    delay(200)
                    coroutineScope {
                        launch {
                            attempt({
                                offline = true
                                if (it is HttpFailure && it.status == 401) session.expired.value = true
                            }) {
                                val manifest = session.api.manifest()
                                skin = SkinParser.parse(manifest)
                                modules = moduleMenu(manifest, session.api.origin)
                                offline = false
                            }
                        }
                        launch { attempt({ offline = true }) { session.approvals() } }
                        launch { attempt({}) { session.dao.replaceAccounts(session.api.accounts()) } }
                    }
                }
            }
        }
        FinalCloudTheme(skin) {
            var tab by rememberSaveable { mutableStateOf(Tab.Mail) }
            var message by rememberSaveable { mutableStateOf<String?>(null) }
            var approval by rememberSaveable { mutableStateOf<String?>(null) }
            var module by remember { mutableStateOf<Module?>(null) }
            val scope = rememberCoroutineScope()
            val drawer = rememberDrawerState(DrawerValue.Closed)
            val approvals by session.approvals.collectAsStateWithLifecycle()
            val useDrawer = skin.mobileNav == MobileNav.DRAWER
            fun select(item: Tab) {
                tab = item
                message = null
                module = null
                approval = null
                scope.launch { drawer.close() }
            }
            LaunchedEffect(destination) {
                when (destination) {
                    is Destination.Calendar -> {
                        select(Tab.Modules)
                        module = Module("core.calendar", "Calendar",
                            "/m/core.calendar/ui/?event=${destination.id}&item=${destination.id}")
                    }
                    is Destination.Desk -> {
                        select(Tab.Modules)
                        module = Module("core.desk", "Desk",
                            "/m/core.desk/ui/?item=${destination.id}")
                    }
                    is Destination.Mail -> { select(Tab.Mail); message = destination.id }
                    is Destination.Approvals -> { select(Tab.Approvals); approval = destination.id }
                    null -> return@LaunchedEffect
                }
                consumed()
            }
            BackHandler(message != null || module != null || tab != Tab.Mail) {
                select(if (module != null) Tab.Modules else Tab.Mail)
            }
            fun label(item: Tab) = if (item == Tab.Approvals && approvals.isNotEmpty())
                "Approvals (${approvals.size})" else item.name
            ModalNavigationDrawer(drawerState = drawer, gesturesEnabled = useDrawer && drawer.isOpen,
                drawerContent = {
                    ModalDrawerSheet {
                        Text("FinalCloud", Modifier.padding(20.dp), style = FinalCloudType.titleLg)
                        Tab.entries.forEach { item ->
                            NavigationDrawerItem({ Text(label(item)) }, tab == item, { select(item) })
                        }
                    }
                }) {
                Scaffold(modifier = Modifier.imePadding(), containerColor = skin.colors.surfaceBase,
                    bottomBar = {
                        if (!useDrawer) {
                            val pill = skin.mobileNav == MobileNav.PILL
                            val modifier = if (pill) Modifier.navigationBarsPadding().padding(12.dp)
                                .clip(FinalCloudSpace.pill) else Modifier.navigationBarsPadding()
                            NavigationBar(modifier, containerColor = skin.colors.surfaceBar,
                                windowInsets = WindowInsets(0)) {
                                Tab.entries.forEach { item ->
                                    val icon = when (item) {
                                        Tab.Mail -> Icons.Default.Email
                                        Tab.Approvals -> Icons.Default.CheckCircle
                                        Tab.Modules -> Icons.AutoMirrored.Filled.List
                                    }
                                    NavigationBarItem(tab == item, { select(item) }, { Icon(icon, null) },
                                        label = { Text(label(item), style = FinalCloudType.caption, maxLines = 1) })
                                }
                            }
                        }
                    }) { padding ->
                    Column(Modifier.fillMaxSize().padding(padding)) {
                        if (useDrawer) Row(verticalAlignment = Alignment.CenterVertically) {
                            IconButton({ scope.launch { drawer.open() } }) { Icon(Icons.Default.Menu, "Navigation") }
                            Text(label(tab), style = FinalCloudType.title)
                        }
                        if (offline || expired) TextButton({
                            if (expired) app.logout() else session.refresh.update { it + 1 }
                        }) { Text(if (expired) "Session expired · Sign out" else "Offline · Retry") }
                        when (tab) {
                            Tab.Mail -> MailScreen(session, message, { message = it })
                            Tab.Approvals -> ApprovalsScreen(session, approvals, approval)
                            Tab.Modules -> {
                                val active = module
                                if (active == null) ModulesScreen(app, session, modules) { module = it }
                                else key(active.path) {
                                    ModuleWebViewScreen(session, active) { module = null }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
