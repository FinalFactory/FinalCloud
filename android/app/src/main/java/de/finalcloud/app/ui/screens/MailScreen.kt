package de.finalcloud.app.ui.screens

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.text.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import de.finalcloud.app.*
import de.finalcloud.app.data.*
import de.finalcloud.app.ui.theme.*
import java.time.*
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.update

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MailScreen(
    session: Session,
    selected: String?,
    open: (String?) -> Unit,
    onOpenMenu: (() -> Unit)? = null,
    pendingApprovals: Int = 0,
) {
    val accounts by remember(session) { session.dao.accounts() }.collectAsStateWithLifecycle(emptyList())
    val refresh by session.refresh.collectAsStateWithLifecycle()
    var account by rememberSaveable { mutableStateOf<String?>(null) }
    var folder by rememberSaveable { mutableStateOf(MailFolder.Inbox) }
    var query by rememberSaveable { mutableStateOf("") }
    var composing by remember { mutableStateOf(false) }
    var pickingAccount by remember { mutableStateOf(false) }
    val skin = LocalSkin.current
    val c = skin.colors
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    val term = query.trim()
    var remote by remember(account, folder, term) { mutableStateOf(emptyList<String>()) }
    var loading by remember { mutableStateOf(false) }
    val rows by remember(account, folder, term, remote) {
        session.dao.search(account, folder.view, term, remote)
    }.collectAsStateWithLifecycle(emptyList())
    LaunchedEffect(account, folder, term, refresh) {
        delay(if (term.isEmpty()) 150 else 350)
        loading = true
        error = null
        attempt({ error = "Mail unavailable · Showing cached results" }) {
            remote = session.sync(account, folder, term)
        }
        loading = false
    }
    LaunchedEffect(selected) { composing = false }
    if (selected != null) {
        key(selected) { MailDetailScreen(session, selected, accounts, { open(null) }) }
        return
    }
    Column(Modifier.fillMaxSize()) {
        Column(Modifier.background(c.surfaceBar).padding(horizontal = 8.dp, vertical = 6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                if (onOpenMenu != null) {
                    MenuIconButton(onOpenMenu, pendingApprovals)
                }
                OutlinedTextField(query, { query = it }, Modifier.weight(1f), singleLine = true,
                    placeholder = { Text("Search mail") }, leadingIcon = { Icon(Icons.Default.Search, null) },
                    trailingIcon = if (query.isEmpty()) null else ({
                        IconButton({ query = "" }) { Icon(Icons.Default.Close, "Clear search") }
                    }), shape = MaterialTheme.shapes.medium)
                Spacer(Modifier.width(4.dp))
                FilledIconButton({ composing = true }, Modifier.size(48.dp), shape = MaterialTheme.shapes.medium) {
                    Icon(Icons.Default.Edit, "New email")
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                TextButton({ pickingAccount = true }, Modifier.weight(1f)) {
                    Text(accounts.find { it.id == account }?.address ?: "All ${accounts.size} accounts",
                        Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Icon(Icons.Default.ArrowDropDown, null)
                }
                var expanded by remember { mutableStateOf(false) }
                Box {
                    TextButton({ expanded = true }) {
                        Text(folder.title)
                        Icon(Icons.Default.ArrowDropDown, null)
                    }
                    DropdownMenu(expanded, { expanded = false }) {
                        MailFolder.entries.forEach { item ->
                            DropdownMenuItem({ Text(item.title) }, { folder = item; expanded = false })
                        }
                    }
                }
                IconButton({ session.refresh.update { it + 1 } }) { Icon(Icons.Default.Refresh, "Sync") }
            }
        }
        error?.let { Text(it, Modifier.padding(12.dp), color = c.warning, style = FinalCloudType.meta) }
        key(account, folder, term) {
            PullToRefreshBox(isRefreshing = loading, onRefresh = { session.refresh.update { it + 1 } },
                modifier = Modifier.fillMaxSize()) {
                LazyColumn(Modifier.fillMaxSize()) {
                    if (rows.isEmpty() && !loading) item {
                        Text(if (term.isEmpty()) "No messages" else "No matches for “$term”",
                            Modifier.padding(20.dp), color = c.textMuted)
                    }
                    items(rows, key = { it.id }) { mail ->
                        val accountColor = color(mail.accountColor) ?: color(accounts.find { it.id == mail.accountId }?.color)
                            ?: c.palette[Math.floorMod(mail.accountId.hashCode(), c.palette.size)]
                        MailRow(mail, accountColor, term, { open(mail.id) }) { left ->
                            scope.launch {
                                attempt({ error = "Change failed · Try again when connected" }) {
                                    val change = when {
                                        !left -> MailChange(read = !mail.read)
                                        mail.deleted -> MailChange(deleted = false)
                                        mail.spam -> MailChange(spam = false)
                                        else -> MailChange(archived = !mail.archived)
                                    }
                                    session.patch(mail.id, change)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
    if (pickingAccount) {
        ModalBottomSheet(onDismissRequest = { pickingAccount = false }, containerColor = c.surfacePanel) {
            Text("Accounts", Modifier.padding(horizontal = 20.dp, vertical = 8.dp), style = FinalCloudType.titleLg)
            LazyColumn(Modifier.navigationBarsPadding().padding(bottom = 16.dp)) {
                item {
                    NavigationDrawerItem(
                        label = { Text("All accounts (${accounts.size})") },
                        selected = account == null,
                        onClick = { account = null; pickingAccount = false },
                        modifier = Modifier.padding(horizontal = 12.dp),
                    )
                }
                items(accounts, key = { it.id }) { item ->
                    NavigationDrawerItem(
                        label = { Text(item.address, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                        selected = account == item.id,
                        onClick = { account = item.id; pickingAccount = false },
                        icon = { Text("●", color = color(item.color) ?: c.accent) },
                        badge = { if (item.unread > 0) Text(item.unread.toString()) },
                        modifier = Modifier.padding(horizontal = 12.dp),
                    )
                }
            }
        }
    }
    if (composing) ComposeSheet(session, accounts, account, null, null) { composing = false }
}

@Composable
private fun MailRow(mail: MailEntity, tint: Color, term: String, open: () -> Unit, swipe: (Boolean) -> Unit) {
    val skin = LocalSkin.current
    val c = skin.colors
    val background = if (mail.read) c.surfaceBar else c.surfacePanel
    val latest by rememberUpdatedState(swipe)
    val state = rememberSwipeToDismissBoxState(confirmValueChange = {
        if (it != SwipeToDismissBoxValue.Settled) latest(it == SwipeToDismissBoxValue.EndToStart)
        false // The database, after PATCH succeeds, owns the row lifetime.
    })
    fun highlight(value: String) = buildAnnotatedString {
        append(value)
        var index = if (term.isBlank()) -1 else value.indexOf(term, ignoreCase = true)
        while (index >= 0) {
            addStyle(SpanStyle(c.markText, background = c.markBg, fontWeight = FontWeight.Bold),
                index, index + term.length)
            index = value.indexOf(term, index + term.length, ignoreCase = true)
        }
    }
    SwipeToDismissBox(state, backgroundContent = {
        val left = state.dismissDirection == SwipeToDismissBoxValue.EndToStart
        Box(Modifier.fillMaxSize().background(c.accentWash).padding(20.dp),
            contentAlignment = if (left) Alignment.CenterEnd else Alignment.CenterStart) {
            Text(if (left) (if (mail.archived || mail.deleted || mail.spam) "Restore" else "Archive")
                else (if (mail.read) "Mark unread" else "Mark read"), color = c.accent)
        }
    }) {
        Column(Modifier.fillMaxWidth().background(background).clickable(onClick = open)
            .padding(horizontal = 16.dp, vertical = skin.gap), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (!mail.read) Box(Modifier.size(8.dp).background(c.accent, FinalCloudSpace.pill))
                Text(highlight(mail.name.ifBlank { mail.sender }), Modifier.weight(1f), maxLines = 1,
                    overflow = TextOverflow.Ellipsis, style = FinalCloudType.reading,
                    color = if (mail.read) c.textBody else c.textStrong,
                    fontWeight = if (mail.read) FontWeight.Normal else FontWeight.Bold)
                if (mail.starred) Icon(Icons.Default.Star, "Starred", tint = c.warning, modifier = Modifier.size(18.dp))
                Text(remember(mail.received) { dateLabel(mail.received) }, style = FinalCloudType.caption, color = c.textMuted)
            }
            Text(highlight(mail.subject.ifBlank { "(No subject)" }), maxLines = 1, overflow = TextOverflow.Ellipsis,
                style = FinalCloudType.body, fontWeight = if (mail.read) FontWeight.Normal else FontWeight.SemiBold)
            Text(highlight(mail.snippet), maxLines = 1, overflow = TextOverflow.Ellipsis,
                style = FinalCloudType.meta, color = c.textSubtle)
            val pill = FinalCloudSpace.pill
            Row(Modifier.background(lerp(background, tint, c.tintFill), pill)
                .border(1.dp, lerp(background, tint, c.tintBorder), pill).padding(horizontal = 8.dp, vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.size(7.dp).background(tint, pill))
                Text(highlight("To: ${mail.accountEmail}"), Modifier.padding(start = 5.dp), style = FinalCloudType.caption,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            LabelChips(mail.labels)
        }
    }
    HorizontalDivider()
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun LabelChips(labels: List<String>) {
    if (labels.isEmpty()) return
    val c = LocalSkin.current.colors
    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        labels.distinct().forEach { label ->
            val tone = c.palette[Math.floorMod(label.hashCode(), c.palette.size)]
            Surface(shape = FinalCloudSpace.pill, color = tone.copy(alpha = c.tintFill)) {
                Text(label, Modifier.padding(horizontal = 8.dp, vertical = 3.dp), style = FinalCloudType.caption)
            }
        }
    }
}

private fun dateLabel(value: String) = runCatching {
    val local = Instant.parse(value).atZone(ZoneId.systemDefault())
    local.format(DateTimeFormatter.ofPattern(if (local.toLocalDate() == LocalDate.now()) "HH:mm" else "MMM d"))
}.getOrDefault(value.take(10))
