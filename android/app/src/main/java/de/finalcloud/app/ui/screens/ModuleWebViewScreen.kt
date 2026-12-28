package de.finalcloud.app.ui.screens

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Intent
import android.util.Log
import android.view.ViewGroup
import android.webkit.*
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Menu
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.net.toUri
import de.finalcloud.app.Session
import de.finalcloud.app.data.*
import de.finalcloud.app.ui.theme.*
import kotlinx.serialization.json.*
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

internal fun FinalCloudSkin.skinMessage(): String = buildJsonObject {
    put("type", "finalcloud:skin")
    put("scheme", if (light) "light" else "dark")
    putJsonObject("vars") {
        with(colors) {
            mapOf(
                "surface-base" to surfaceBase, "surface-bar" to surfaceBar, "surface-panel" to surfacePanel,
                "surface-raised" to surfaceRaised, "surface-hover" to surfaceHover, "surface-selected" to surfaceSelected,
                "border" to border, "border-strong" to borderStrong, "text" to text, "text-strong" to textStrong,
                "text-muted" to textMuted, "text-body" to textBody, "accent" to accent, "on-accent" to onAccent,
                "positive" to success, "warning" to warning, "danger" to danger, "info" to info, "ai" to ai,
            ).forEach { (name, value) -> put("--$name", value.cssHex()) }
            repeat(12) { put("--hue-$it", palette[it % palette.size].cssHex()) }
        }
    }
}.toString()

internal fun isAllowedWebViewResource(rawUrl: String, origin: HttpUrl): Boolean {
    val trimmed = rawUrl.trim()
    val lower = trimmed.lowercase()
    if (lower.startsWith("data:") || lower.startsWith("blob:") || lower.startsWith("about:")) {
        return true
    }
    return trimmed.toHttpUrlOrNull()?.sameOrigin(origin) == true
}

@SuppressLint("SetJavaScriptEnabled")
@Composable
fun ModuleWebViewScreen(
    session: Session,
    module: Module,
    backLabel: String? = null,
    onBack: (() -> Unit)? = null,
    onOpenMenu: (() -> Unit)? = null,
    pendingApprovals: Int = 0,
) {
    val origin = session.api.origin
    val url = origin.moduleUrl(module.path)
    val skin = LocalSkin.current
    val c = skin.colors
    var errorText by remember(module.path) { mutableStateOf<String?>(null) }
    var progress by remember(module.path) { mutableIntStateOf(0) }
    var reloadNonce by remember(module.path) { mutableIntStateOf(0) }
    var webView by remember { mutableStateOf<WebView?>(null) }
    var canGoBack by remember { mutableStateOf(false) }
    var external by remember { mutableStateOf<HttpUrl?>(null) }
    var jsAlert by remember { mutableStateOf<Pair<String, JsResult>?>(null) }
    var jsConfirm by remember { mutableStateOf<Pair<String, JsResult>?>(null) }
    val context = LocalContext.current
    val tokens by rememberUpdatedState(skin.skinMessage())

    fun applySkin(view: WebView) {
        if (view.url?.toHttpUrlOrNull()?.sameOrigin(origin) == true) {
            view.evaluateJavascript("window.postMessage($tokens, window.location.origin)", null)
        }
    }

    LaunchedEffect(tokens) { webView?.let(::applySkin) }
    BackHandler(enabled = canGoBack) { webView?.goBack() }

    Column(Modifier.fillMaxSize()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .background(c.surfaceBar)
                .padding(horizontal = 4.dp, vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (onBack != null) {
                IconButton(onClick = onBack) {
                    Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = backLabel ?: "Back")
                }
            } else if (onOpenMenu != null) {
                MenuIconButton(onOpenMenu, pendingApprovals)
            }
            Text(
                text = module.label,
                modifier = Modifier.weight(1f).padding(horizontal = 4.dp),
                style = FinalCloudType.title,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            IconButton(onClick = {
                errorText = null
                progress = 10
                val view = webView
                if (view != null) {
                    val cm = CookieManager.getInstance()
                    cm.setAcceptCookie(true)
                    cm.setCookie(origin.toString(), session.cookie) {
                        cm.flush()
                        if (webView === view) {
                            view.clearCache(false)
                            view.reload()
                        }
                    }
                } else {
                    reloadNonce++
                }
            }) {
                Icon(Icons.Default.Refresh, contentDescription = "Reload")
            }
        }
        if (progress in 1..99 && errorText == null) {
            LinearProgressIndicator(
                progress = { progress / 100f },
                modifier = Modifier.fillMaxWidth().height(2.dp),
                color = c.accent,
                trackColor = c.surfaceBar,
            )
        }
        if (url == null) {
            Box(Modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
                Text("Invalid module address", color = c.danger, style = FinalCloudType.body)
            }
            return
        }
        val err = errorText
        if (err != null) {
            Column(
                modifier = Modifier.fillMaxSize().padding(24.dp),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text("Could not open ${module.label}", style = FinalCloudType.title, color = c.textStrong)
                Spacer(Modifier.height(6.dp))
                Text(err, style = FinalCloudType.meta, color = c.textMuted)
                Spacer(Modifier.height(16.dp))
                ActionButton({
                    errorText = null
                    progress = 0
                    reloadNonce++
                }) {
                    Text("Retry")
                }
            }
            return
        }

        external?.let { link ->
            AlertDialog(
                onDismissRequest = { external = null },
                title = { Text("Open in browser?") },
                text = { Text(link.toString()) },
                confirmButton = {
                    TextButton({
                        external = null
                        try {
                            context.startActivity(Intent(Intent.ACTION_VIEW, link.toString().toUri()))
                        } catch (_: ActivityNotFoundException) {
                            Toast.makeText(context, "No browser installed", Toast.LENGTH_SHORT).show()
                        }
                    }) { Text("Open in browser") }
                },
                dismissButton = { TextButton({ external = null }) { Text("Cancel") } },
            )
        }
        jsAlert?.let { (msg, res) ->
            AlertDialog(
                onDismissRequest = { res.cancel(); jsAlert = null },
                title = { Text(module.label) },
                text = { Text(msg) },
                confirmButton = { TextButton({ res.confirm(); jsAlert = null }) { Text("OK") } },
            )
        }
        jsConfirm?.let { (msg, res) ->
            AlertDialog(
                onDismissRequest = { res.cancel(); jsConfirm = null },
                title = { Text(module.label) },
                text = { Text(msg) },
                confirmButton = { TextButton({ res.confirm(); jsConfirm = null }) { Text("Confirm") } },
                dismissButton = { TextButton({ res.cancel(); jsConfirm = null }) { Text("Cancel") } },
            )
        }

        key(url.toString(), reloadNonce) {
            AndroidView(
                modifier = Modifier.weight(1f).fillMaxWidth(),
                factory = { ctx ->
                    WebView(ctx).apply {
                        layoutParams = ViewGroup.LayoutParams(
                            ViewGroup.LayoutParams.MATCH_PARENT,
                            ViewGroup.LayoutParams.MATCH_PARENT,
                        )
                        webView = this
                        var authRetried = false
                        setBackgroundColor(android.graphics.Color.TRANSPARENT)
                        settings.apply {
                            allowFileAccess = false
                            allowContentAccess = false
                            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                            javaScriptEnabled = true
                            domStorageEnabled = true
                            cacheMode = WebSettings.LOAD_NO_CACHE
                        }
                        webChromeClient = object : WebChromeClient() {
                            override fun onProgressChanged(view: WebView?, newProgress: Int) {
                                progress = newProgress
                            }
                            override fun onConsoleMessage(consoleMessage: ConsoleMessage?): Boolean {
                                if (consoleMessage != null && consoleMessage.messageLevel() == ConsoleMessage.MessageLevel.ERROR) {
                                    Log.w("ModuleWebView", "${module.id}: ${consoleMessage.message()} (${consoleMessage.sourceId()}:${consoleMessage.lineNumber()})")
                                }
                                return false
                            }
                            override fun onJsAlert(
                                view: WebView?,
                                url: String?,
                                message: String?,
                                result: JsResult,
                            ): Boolean {
                                jsAlert = (message.orEmpty()) to result
                                return true
                            }
                            override fun onJsConfirm(
                                view: WebView?,
                                url: String?,
                                message: String?,
                                result: JsResult,
                            ): Boolean {
                                jsConfirm = (message.orEmpty()) to result
                                return true
                            }
                        }
                        webViewClient = object : WebViewClient() {
                            override fun onPageFinished(view: WebView, loadedUrl: String) {
                                progress = 100
                                applySkin(view)
                            }
                            override fun doUpdateVisitedHistory(view: WebView, visitedUrl: String?, isReload: Boolean) {
                                canGoBack = view.canGoBack()
                            }
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                                val target = request.url.toString()
                                if (target.toHttpUrlOrNull()?.sameOrigin(origin) == true) return false
                                if (request.isForMainFrame) {
                                    external = target.toHttpUrlOrNull()
                                        ?.takeIf { it.isHttps && it.username.isEmpty() && it.password.isEmpty() }
                                }
                                return true
                            }
                            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                                val target = request.url.toString()
                                return if (isAllowedWebViewResource(target, origin)) null
                                else WebResourceResponse("text/plain", "UTF-8", null)
                            }
                            override fun onReceivedError(view: WebView, request: WebResourceRequest, failure: WebResourceError) {
                                if (request.isForMainFrame) {
                                    errorText = failure.description?.toString()?.takeIf(String::isNotBlank)
                                        ?: "Connection error (${failure.errorCode})"
                                }
                            }
                            override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
                                if (response.statusCode == 401 && request.url.toString().toHttpUrlOrNull()?.sameOrigin(origin) == true) {
                                    if (!authRetried) {
                                        authRetried = true
                                        val cm = CookieManager.getInstance()
                                        cm.setAcceptCookie(true)
                                        cm.setCookie(origin.toString(), session.cookie) {
                                            cm.flush()
                                            if (webView === view) {
                                                view.loadUrl(url.toString(), mapOf("Authorization" to "Bearer ${session.token}"))
                                            }
                                        }
                                    } else {
                                        session.expired.value = true
                                        errorText = "Session expired or unauthorized (HTTP 401)"
                                    }
                                    return
                                }
                                if (request.isForMainFrame && response.statusCode >= 400) {
                                    errorText = "Server returned HTTP ${response.statusCode}"
                                }
                            }
                        }
                        val cm = CookieManager.getInstance()
                        cm.setAcceptCookie(true)
                        cm.setAcceptThirdPartyCookies(this, false)
                        val authHeaders = mapOf("Authorization" to "Bearer ${session.token}")
                        cm.setCookie(origin.toString(), session.cookie) {
                            cm.flush()
                            if (webView === this) {
                                loadUrl(url.toString(), authHeaders)
                            }
                        }
                    }
                },
                onRelease = {
                    jsAlert?.second?.cancel()
                    jsAlert = null
                    jsConfirm?.second?.cancel()
                    jsConfirm = null
                    if (webView === it) webView = null
                    canGoBack = false
                    it.stopLoading()
                    it.destroy()
                },
            )
        }
    }
}

@Composable
fun MenuIconButton(onClick: () -> Unit, pendingApprovals: Int = 0) {
    val c = LocalSkin.current.colors
    IconButton(onClick = onClick) {
        BadgedBox(
            badge = {
                if (pendingApprovals > 0) {
                    Badge(containerColor = c.warning)
                }
            },
        ) {
            Icon(Icons.Default.Menu, contentDescription = "Menu")
        }
    }
}
