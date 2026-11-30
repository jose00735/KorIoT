package dev.koriot.app

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Base64
import android.webkit.JavascriptInterface
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_STRONG
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import java.security.SecureRandom

/**
 * The KorIoT app: the same Home as the Windows app (Mavericks skin), served
 * by the core running on this phone. The fingerprint is asked only for
 * People: inviting, changing roles and permissions.
 */
class MainActivity : AppCompatActivity() {
    private lateinit var web: WebView
    private lateinit var cover: TextView
    private var rootView: FrameLayout? = null
    private val main = Handler(Looper.getMainLooper())
    private val prefs by lazy { getSharedPreferences("koriot", MODE_PRIVATE) }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        web = WebView(this)
        web.settings.javaScriptEnabled = true
        web.settings.domStorageEnabled = true
        web.settings.useWideViewPort = true
        web.settings.loadWithOverviewMode = true
        web.webChromeClient = WebChromeClient()
        web.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, req: WebResourceRequest): Boolean =
                req.url.host != "127.0.0.1" // keep the app on its own core
            override fun onPageFinished(view: WebView, url: String) { pageReady = true; deliverJoin() }
        }
        web.addJavascriptInterface(Bridge(), "KorAndroid")
        cover = TextView(this).apply {
            textSize = 18f
            gravity = android.view.Gravity.CENTER
            text = "KorIoT"
            setBackgroundColor(0xFFECECEC.toInt())
        }
        val root = FrameLayout(this).apply {
            setBackgroundColor(0xFFD6D6D6.toInt()) // the toolbar's grey behind the status bar
            addView(web); addView(cover)
        }
        // Android 15 draws apps under the status and navigation bars: keep the UI clear of them
        ViewCompat.setOnApplyWindowInsetsListener(root) { v, insets ->
            val b = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout())
            val ime = insets.getInsets(WindowInsetsCompat.Type.ime())
            v.setPadding(b.left, b.top, b.right, maxOf(b.bottom, ime.bottom))
            WindowInsetsCompat.CONSUMED
        }
        setContentView(root)
        // smooth: the WebView on its own GPU layer, and the screen's fastest refresh rate (90/120 Hz)
        web.setLayerType(android.view.View.LAYER_TYPE_HARDWARE, null)
        fastestRefresh()
        ViewCompat.requestApplyInsets(root)
        rootView = root
        // notifications, "Nearby devices" for Bluetooth speakers, and location:
        // Android shows the Wi-Fi's name (to know which devices are on this
        // Wi-Fi) only to apps with it
        val ask = mutableListOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
        if (Build.VERSION.SDK_INT >= 33) ask += Manifest.permission.POST_NOTIFICATIONS
        if (Build.VERSION.SDK_INT >= 31) ask += Manifest.permission.BLUETOOTH_CONNECT
        ask.removeAll { ContextCompat.checkSelfPermission(this, it) == PackageManager.PERMISSION_GRANTED }
        if (ask.isNotEmpty()) requestPermissions(ask.toTypedArray(), 1)
        KorService.start(this)
        joinLink = intent?.dataString?.takeIf { it.startsWith("koriot://join") }
        opened() // the fingerprint guards People, roles and permissions, not the app itself
    }

    /** Asks for the display mode with the highest refresh rate at the current resolution. */
    private fun fastestRefresh() {
        try {
            @Suppress("DEPRECATION")
            val d = (if (Build.VERSION.SDK_INT >= 30) display else windowManager.defaultDisplay) ?: return
            val cur = d.mode
            val best = d.supportedModes.filter { it.physicalWidth == cur.physicalWidth && it.physicalHeight == cur.physicalHeight }
                .maxByOrNull { it.refreshRate } ?: return
            if (best.modeId != window.attributes.preferredDisplayModeId) {
                window.attributes = window.attributes.apply { preferredDisplayModeId = best.modeId }
            }
        } catch (_: Exception) {}
    }

    // Volume up, down, up within 2 seconds opens the verbose panel (every
    // profile). The keys still change the volume.
    private val volKeys = ArrayDeque<Pair<Int, Long>>()

    override fun dispatchKeyEvent(event: android.view.KeyEvent): Boolean {
        val code = event.keyCode
        if (event.action == android.view.KeyEvent.ACTION_DOWN && event.repeatCount == 0 &&
            (code == android.view.KeyEvent.KEYCODE_VOLUME_UP || code == android.view.KeyEvent.KEYCODE_VOLUME_DOWN)) {
            val now = android.os.SystemClock.uptimeMillis()
            volKeys.addLast(code to now)
            while (volKeys.size > 3) volKeys.removeFirst()
            val seq = volKeys.map { it.first }
            if (volKeys.size == 3 && now - volKeys.first().second <= 2000 &&
                seq == listOf(android.view.KeyEvent.KEYCODE_VOLUME_UP, android.view.KeyEvent.KEYCODE_VOLUME_DOWN, android.view.KeyEvent.KEYCODE_VOLUME_UP)) {
                volKeys.clear()
                if (::web.isInitialized) web.evaluateJavascript("window.korVerbose && window.korVerbose()", null)
            }
        }
        return super.dispatchKeyEvent(event)
    }

    override fun onResume() {
        super.onResume()
        // back from the camera or another app: the status bar must not cover the toolbar
        rootView?.let { ViewCompat.requestApplyInsets(it) }
        // the screen may have slept for hours: show what the hub has now
        if (::web.isInitialized) web.evaluateJavascript("window.korResume && window.korResume()", null)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        intent.dataString?.takeIf { it.startsWith("koriot://join") }?.let { joinLink = it; deliverJoin() }
    }

    /** A koriot://join invite (from the camera, a chat, or the in-app scanner) goes to the web UI. */
    private var joinLink: String? = null
    private var pageReady = false
    private fun deliverJoin() {
        val l = joinLink ?: return
        if (!pageReady) return
        joinLink = null
        web.evaluateJavascript("window.korJoinLink && window.korJoinLink(${jsq(l)})", null)
    }

    private val scan = registerForActivityResult(ScanContract()) { r ->
        val t = r.contents ?: return@registerForActivityResult
        if (t.startsWith("koriot://join")) { joinLink = t; deliverJoin() }
        else Toast.makeText(this, "That isn't a KorIoT invite", Toast.LENGTH_LONG).show()
    }

    private fun opened() {
        cover.text = "Starting your home…"
        waitForCore(0)
    }

    private fun waitForCore(tries: Int) {
        Thread {
            val up = KorService.up()
            main.post {
                when {
                    up -> {
                        if (web.url == null) web.loadUrl("http://127.0.0.1:${KorService.PORT}/?t=${KorService.token(this)}")
                        cover.visibility = android.view.View.GONE
                    }
                    tries < 60 -> main.postDelayed({ waitForCore(tries + 1) }, 500)
                    else -> cover.text = "The KorIoT core didn't start.\nRestart the app."
                }
            }
        }.start()
    }

    @Deprecated("back goes back inside the app first")
    override fun onBackPressed() {
        if (web.canGoBack()) web.goBack() else super.onBackPressed()
    }

    /** What the shared web UI can ask the phone for (window.KorAndroid). */
    inner class Bridge {
        @JavascriptInterface fun userName(): String = prefs.getString("name", "") ?: ""
        @JavascriptInterface fun setUserName(n: String) { prefs.edit().putString("name", n.trim().take(40)).apply() }
        @JavascriptInterface fun peerId(): String = Identity.peerId()
        @JavascriptInterface fun peerKey(): String = Identity.b64(Identity.peerPublic())
        @JavascriptInterface fun userKey(): String = Identity.userPublic()?.let { Identity.b64(it) } ?: ""
        /** Saves a file in Downloads (a sealed log capture); answers where it went, or "" on failure. */
        @JavascriptInterface fun saveDownload(name: String, b64: String, mime: String): String = try {
            val bytes = Base64.decode(b64, Base64.DEFAULT)
            val safe = name.replace(Regex("[^A-Za-z0-9._-]"), "_")
            if (Build.VERSION.SDK_INT >= 29) {
                val values = android.content.ContentValues().apply {
                    put(android.provider.MediaStore.Downloads.DISPLAY_NAME, safe)
                    put(android.provider.MediaStore.Downloads.MIME_TYPE, mime.ifBlank { "application/octet-stream" })
                }
                val uri = contentResolver.insert(android.provider.MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                    ?: throw IllegalStateException("no Downloads")
                contentResolver.openOutputStream(uri)!!.use { it.write(bytes) }
                "Downloads/$safe"
            } else {
                val dir = getExternalFilesDir(android.os.Environment.DIRECTORY_DOWNLOADS)!!
                java.io.File(dir, safe).writeBytes(bytes)
                java.io.File(dir, safe).absolutePath
            }
        } catch (e: Exception) { "" }

        @JavascriptInterface fun deviceName(): String =
            (Build.MODEL.takeIf { it.startsWith(Build.MANUFACTURER, true) } ?: "${Build.MANUFACTURER.replaceFirstChar { it.uppercase() }} ${Build.MODEL}").take(40)
        /** Opens the camera to scan an invite QR code. */
        @JavascriptInterface fun scanInvite() {
            main.post {
                scan.launch(ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE).setPrompt("Scan the KorIoT invite").setBeepEnabled(false).setOrientationLocked(false))
            }
        }

        /**
         * Signs a challenge with the user key after a fingerprint (signing in
         * the PC or the Pi with the phone). The answer arrives in
         * window.korSigned(id, signatureBase64url or "", error).
         */
        @JavascriptInterface fun signWithFinger(id: String, challengeB64: String) {
            main.post {
                if (BiometricManager.from(this@MainActivity).canAuthenticate(BIOMETRIC_STRONG) != BiometricManager.BIOMETRIC_SUCCESS) {
                    reply(id, "", "add a fingerprint in the phone's settings first"); return@post
                }
                val sig = Identity.userSignature() ?: run { Identity.resetUserKey(); Identity.userSignature() } // a new fingerprint invalidates the key
                if (sig == null) { reply(id, "", "the fingerprint key couldn't be made on this phone"); return@post }
                val data = Base64.decode(challengeB64, Base64.URL_SAFE or Base64.NO_PADDING)
                BiometricPrompt(this@MainActivity, ContextCompat.getMainExecutor(this@MainActivity),
                    object : BiometricPrompt.AuthenticationCallback() {
                        override fun onAuthenticationSucceeded(r: BiometricPrompt.AuthenticationResult) {
                            val s = r.cryptoObject!!.signature!!
                            s.update(data)
                            reply(id, Identity.b64(Identity.derToRaw(s.sign())), "")
                        }
                        override fun onAuthenticationError(code: Int, msg: CharSequence) = reply(id, "", msg.toString())
                    }).authenticate(
                    BiometricPrompt.PromptInfo.Builder().setTitle("Approve with your fingerprint")
                        .setNegativeButtonText("Cancel").setAllowedAuthenticators(BIOMETRIC_STRONG).build(),
                    BiometricPrompt.CryptoObject(sig))
            }
        }

        private fun reply(id: String, sig: String, err: String) {
            val js = "window.korSigned && window.korSigned(${q(id)}, ${q(sig)}, ${q(err)})"
            main.post { web.evaluateJavascript(js, null) }
        }

        private fun q(s: String) = jsq(s)
    }

    private fun jsq(s: String) = "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""

    @Suppress("unused")
    private fun nonce(): String = ByteArray(16).also { SecureRandom().nextBytes(it) }.let { Identity.b64(it) }
}
