package de.finalcloud.app

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.*
import androidx.lifecycle.repeatOnLifecycle
import de.finalcloud.app.data.*
import de.finalcloud.app.push.Destination
import de.finalcloud.app.ui.screens.*
import de.finalcloud.app.ui.theme.*
import de.finalcloud.app.widget.CalendarWidgetProvider
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.update

private sealed interface AppScreen {
    data object Mail : AppScreen
    data class WebApp(val module: Module) : AppScreen
    data object Approvals : AppScreen
    data object Settings : AppScreen
}

private data class BottomItem(
    val id: String,
    val label: String,
    val selected: Boolean,
    val badge: Int = 0,
    val icon: @Composable () -> Unit,
    val onClick: () -> Unit,
)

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
private fun ModuleGlyph(moduleId: String, iconName: String = "") {
    val key = iconName.lowercase().ifBlank { moduleId.substringAfter('.') }
    when (key) {
        "mail" -> Icon(Icons.Default.Email, null)
        "calendar" -> Icon(Icons.Default.DateRange, null)
        "desk", "headphones" -> Icon(painterResource(R.drawable.ic_nav_desk), null, Modifier.size(22.dp))
        "settings" -> Icon(Icons.Default.Settings, null)
        "approvals" -> Icon(Icons.Default.CheckCircle, null)
        else -> Icon(Icons.AutoMirrored.Filled.List, null)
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
        val connected by session.connected.collectAsStateWithLifecycle()
        val accounts by remember(session) { session.dao.accounts() }.collectAsStateWithLifecycle(emptyList())
        val lifecycle = LocalLifecycleOwner.current.lifecycle

        LaunchedEffect(lifecycle) {
            lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
                launch {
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
                        launch { CalendarWidgetProvider.requestRefresh(app) }
                    }
                }
            }
        }

        FinalCloudTheme(skin) {
            var screen by remember { mutableStateOf<AppScreen>(AppScreen.Mail) }
            var message by rememberSaveable { mutableStateOf<String?>(null) }
            var approval by rememberSaveable { mutableStateOf<String?>(null) }
            var settingsPage by remember { mutableStateOf<Module?>(null) }
            val scope = rememberCoroutineScope()
            val drawer = rememberDrawerState(DrawerValue.Closed)
            val approvals by session.approvals.collectAsStateWithLifecycle()
            val useDrawerOnly = skin.mobileNav == MobileNav.DRAWER
            val unreadMail = remember(accounts) { accounts.sumOf { it.unread } }
            val calendarMod = remember(modules.navigation) {
                modules.navigation.firstOrNull { it.id == "core.calendar" }
            }
            val deskMod = remember(modules.navigation) {
                modules.navigation.firstOrNull { it.id == "core.desk" }
            }
            val webApps = remember(modules.navigation) {
                modules.navigation.filterNot { it.id == "core.mail" }
            }

            fun navigate(target: AppScreen) {
                screen = target
                message = null
                approval = null
                settingsPage = null
                scope.launch { drawer.close() }
            }

            fun openMenu() {
                scope.launch { drawer.open() }
            }

            LaunchedEffect(destination) {
                when (destination) {
                    is Destination.Calendar -> {
                        val path = when {
                            destination.create -> "/m/core.calendar/ui/?create=1"
                            destination.date != null -> "/m/core.calendar/ui/?date=${destination.date}"
                            destination.id != null -> "/m/core.calendar/ui/?event=${destination.id}&item=${destination.id}"
                            else -> calendarMod?.path ?: "/m/core.calendar/ui/"
                        }
                        navigate(AppScreen.WebApp(Module("core.calendar", "Calendar", path, icon = "calendar")))
                    }
                    is Destination.Desk -> {
                        val path = if (destination.id != null) {
                            "/m/core.desk/ui/?item=${destination.id}"
                        } else {
                            deskMod?.path ?: "/m/core.desk/ui/"
                        }
                        navigate(AppScreen.WebApp(Module("core.desk", "Desk", path, icon = "headphones")))
                    }
                    is Destination.Mail -> {
                        navigate(AppScreen.Mail)
                        message = destination.id
                    }
                    is Destination.Approvals -> {
                        navigate(AppScreen.Approvals)
                        approval = destination.id
                    }
                    is Destination.Settings -> {
                        navigate(AppScreen.Settings)
                    }
                    null -> return@LaunchedEffect
                }
                consumed()
            }

            BackHandler(drawer.isOpen || settingsPage != null || message != null || screen != AppScreen.Mail) {
                when {
                    drawer.isOpen -> scope.launch { drawer.close() }
                    settingsPage != null -> settingsPage = null
                    message != null -> message = null
                    else -> navigate(AppScreen.Mail)
                }
            }

            val c = skin.colors
            val bottomItems = buildList {
                add(
                    BottomItem(
                        id = "mail",
                        label = "Mail",
                        selected = screen == AppScreen.Mail,
                        badge = unreadMail,
                        icon = { Icon(Icons.Default.Email, null) },
                        onClick = { navigate(AppScreen.Mail) },
                    )
                )
                calendarMod?.let { cal ->
                    add(
                        BottomItem(
                            id = "calendar",
                            label = cal.label,
                            selected = (screen as? AppScreen.WebApp)?.module?.id == "core.calendar",
                            icon = { Icon(Icons.Default.DateRange, null) },
                            onClick = { navigate(AppScreen.WebApp(cal)) },
                        )
                    )
                }
                deskMod?.let { desk ->
                    add(
                        BottomItem(
                            id = "desk",
                            label = desk.label,
                            selected = (screen as? AppScreen.WebApp)?.module?.id == "core.desk",
                            icon = { Icon(painterResource(R.drawable.ic_nav_desk), null, Modifier.size(22.dp)) },
                            onClick = { navigate(AppScreen.WebApp(desk)) },
                        )
                    )
                }
                if (calendarMod == null && deskMod == null) {
                    add(
                        BottomItem(
                            id = "approvals",
                            label = "Approvals",
                            selected = screen == AppScreen.Approvals,
                            badge = approvals.size,
                            icon = { Icon(Icons.Default.CheckCircle, null) },
                            onClick = { navigate(AppScreen.Approvals) },
                        )
                    )
                }
                add(
                    BottomItem(
                        id = "settings",
                        label = "Settings",
                        selected = screen == AppScreen.Settings,
                        icon = { Icon(Icons.Default.Settings, null) },
                        onClick = { navigate(AppScreen.Settings) },
                    )
                )
            }

            ModalNavigationDrawer(
                drawerState = drawer,
                gesturesEnabled = drawer.isOpen || useDrawerOnly,
                drawerContent = {
                    ModalDrawerSheet(drawerContainerColor = c.surfaceBar) {
                        Column(Modifier.fillMaxHeight().verticalScroll(rememberScrollState()).padding(vertical = 12.dp)) {
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(12.dp),
                            ) {
                                Icon(
                                    painter = painterResource(R.drawable.ic_finalcloud),
                                    contentDescription = null,
                                    tint = c.accent,
                                    modifier = Modifier.size(26.dp),
                                )
                                Column(Modifier.weight(1f)) {
                                    Text("FinalCloud", style = FinalCloudType.titleLg, color = c.textStrong)
                                    Text(
                                        session.api.origin.host,
                                        style = FinalCloudType.caption,
                                        color = c.textMuted,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                Box(
                                    Modifier.size(8.dp)
                                        .background(if (connected) c.success else c.warning, FinalCloudSpace.pill)
                                )
                            }
                            HorizontalDivider(Modifier.padding(bottom = 8.dp))
                            Text(
                                "Navigation",
                                Modifier.padding(horizontal = 20.dp, vertical = 6.dp),
                                style = FinalCloudType.caption,
                                color = c.textMuted,
                            )
                            NavigationDrawerItem(
                                label = { Text("Mail") },
                                selected = screen == AppScreen.Mail,
                                onClick = { navigate(AppScreen.Mail) },
                                icon = { Icon(Icons.Default.Email, null) },
                                badge = { if (unreadMail > 0) Text(unreadMail.toString()) },
                                modifier = Modifier.padding(NavigationDrawerItemDefaults.ItemPadding),
                            )
                            webApps.forEach { mod ->
                                val isSelected = (screen as? AppScreen.WebApp)?.module?.path == mod.path ||
                                    (screen as? AppScreen.WebApp)?.module?.id == mod.id
                                NavigationDrawerItem(
                                    label = { Text(mod.label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                    selected = isSelected,
                                    onClick = { navigate(AppScreen.WebApp(mod)) },
                                    icon = { ModuleGlyph(mod.id, mod.icon) },
                                    badge = {
                                        if (!mod.healthy) {
                                            Box(Modifier.size(8.dp).background(c.warning, FinalCloudSpace.pill))
                                        }
                                    },
                                    modifier = Modifier.padding(NavigationDrawerItemDefaults.ItemPadding),
                                )
                            }
                            NavigationDrawerItem(
                                label = { Text("Approvals") },
                                selected = screen == AppScreen.Approvals,
                                onClick = { navigate(AppScreen.Approvals) },
                                icon = { Icon(Icons.Default.CheckCircle, null) },
                                badge = {
                                    if (approvals.isNotEmpty()) {
                                        Badge(containerColor = c.warning, contentColor = c.onAccent) {
                                            Text(approvals.size.toString())
                                        }
                                    }
                                },
                                modifier = Modifier.padding(NavigationDrawerItemDefaults.ItemPadding),
                            )
                            HorizontalDivider(Modifier.padding(vertical = 8.dp))
                            NavigationDrawerItem(
                                label = { Text("Settings") },
                                selected = screen == AppScreen.Settings,
                                onClick = { navigate(AppScreen.Settings) },
                                icon = { Icon(Icons.Default.Settings, null) },
                                modifier = Modifier.padding(NavigationDrawerItemDefaults.ItemPadding),
                            )
                        }
                    }
                },
            ) {
                Scaffold(
                    modifier = Modifier.imePadding(),
                    containerColor = c.surfaceBase,
                    bottomBar = {
                        if (!useDrawerOnly) {
                            val pill = skin.mobileNav == MobileNav.PILL
                            val modifier = if (pill) Modifier.navigationBarsPadding().padding(12.dp)
                                .clip(FinalCloudSpace.pill) else Modifier.navigationBarsPadding()
                            NavigationBar(
                                modifier = modifier,
                                containerColor = c.surfaceBar,
                                windowInsets = WindowInsets(0),
                            ) {
                                bottomItems.forEach { item ->
                                    NavigationBarItem(
                                        selected = item.selected,
                                        onClick = item.onClick,
                                        icon = {
                                            if (item.badge > 0) {
                                                BadgedBox(badge = {
                                                    Badge(containerColor = c.accent, contentColor = c.onAccent) {
                                                        Text(if (item.badge > 99) "99+" else item.badge.toString())
                                                    }
                                                }) { item.icon() }
                                            } else {
                                                item.icon()
                                            }
                                        },
                                        label = {
                                            Text(
                                                item.label,
                                                style = FinalCloudType.caption,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        },
                                    )
                                }
                            }
                        }
                    },
                ) { padding ->
                    Column(Modifier.fillMaxSize().padding(padding)) {
                        if (offline || expired) {
                            TextButton({
                                if (expired) app.logout() else session.refresh.update { it + 1 }
                            }) {
                                Text(if (expired) "Session expired · Sign out" else "Offline · Retry")
                            }
                        }
                        when (val current = screen) {
                            AppScreen.Mail -> MailScreen(
                                session = session,
                                selected = message,
                                open = { message = it },
                                onOpenMenu = ::openMenu,
                                pendingApprovals = approvals.size,
                            )
                            is AppScreen.WebApp -> key(current.module.path) {
                                ModuleWebViewScreen(
                                    session = session,
                                    module = current.module,
                                    onOpenMenu = ::openMenu,
                                    pendingApprovals = approvals.size,
                                )
                            }
                            AppScreen.Approvals -> Column(Modifier.fillMaxSize()) {
                                Row(
                                    modifier = Modifier.fillMaxWidth().background(c.surfaceBar)
                                        .padding(horizontal = 4.dp, vertical = 4.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    MenuIconButton(::openMenu, approvals.size)
                                    Text("Approvals", Modifier.weight(1f).padding(horizontal = 4.dp), style = FinalCloudType.title)
                                    IconButton({ session.refresh.update { it + 1 } }) {
                                        Icon(Icons.Default.Refresh, contentDescription = "Refresh")
                                    }
                                }
                                ApprovalsScreen(session, approvals, approval)
                            }
                            AppScreen.Settings -> {
                                val sub = settingsPage
                                if (sub == null) {
                                    SettingsScreen(
                                        app = app,
                                        session = session,
                                        modules = modules,
                                        onOpenMenu = ::openMenu,
                                        pendingApprovals = approvals.size,
                                    ) { settingsPage = it }
                                } else {
                                    key(sub.path) {
                                        ModuleWebViewScreen(
                                            session = session,
                                            module = sub,
                                            backLabel = "Settings",
                                            onBack = { settingsPage = null },
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
