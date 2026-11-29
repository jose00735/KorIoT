package dev.koriot.app

import android.Manifest
import android.annotation.SuppressLint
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
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.app.AppCompatActivity
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_STRONG
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import java.security.SecureRandom

/**
 * The KorIoT app: unlock with the fingerprint, then the same Home as the
 * Windows app (Mavericks skin), served by the core running on this phone.
 */
class MainActivity : AppCompatActivity() {
    private lateinit var web: WebView
    private lateinit var cover: TextView
    private val main = Handler(Looper.getMainLooper())
    private val prefs by lazy { getSharedPreferences("koriot", MODE_PRIVATE) }
    private var unlockedAt = 0L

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
        }
        web.addJavascriptInterface(Bridge(), "KorAndroid")
        cover = TextView(this).apply {
            textSize = 18f
            gravity = android.view.Gravity.CENTER
            text = "KorIoT"
            setBackgroundColor(0xFFECECEC.toInt())
        }
        setContentView(FrameLayout(this).apply { addView(web); addView(cover) })
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 1)
        }
        KorService.start(this)
        if (prefs.getString("name", null).isNullOrBlank()) askName { unlock() } else unlock()
    }

    override fun onResume() {
        super.onResume()
        // back after 15 minutes away: fingerprint again
        if (unlockedAt != 0L && System.currentTimeMillis() - unlockedAt > 15 * 60_000) {
            cover.visibility = android.view.View.VISIBLE
            unlock()
        }
    }

    private fun askName(then: () -> Unit) {
        val input = EditText(this).apply { hint = "Your name" }
        AlertDialog.Builder(this)
            .setTitle("Welcome to KorIoT")
            .setMessage("What should KorIoT call you?")
            .setView(input)
            .setCancelable(false)
            .setPositiveButton("Continue") { _, _ ->
                prefs.edit().putString("name", input.text.toString().trim().ifEmpty { "there" }).apply()
                then()
            }.show()
    }

    /** Fingerprint unlock: the fingerprint opens the user key, which signs a fresh challenge. */
    private fun unlock() {
        val can = BiometricManager.from(this).canAuthenticate(BIOMETRIC_STRONG)
        val sig = Identity.userSignature()
        if (can != BiometricManager.BIOMETRIC_SUCCESS || sig == null) {
            if (can == BiometricManager.BIOMETRIC_SUCCESS) Identity.resetUserKey() // invalidated by a new fingerprint
            Toast.makeText(this, "Add a fingerprint in the phone's settings to protect KorIoT", Toast.LENGTH_LONG).show()
            opened()
            return
        }
        val prompt = BiometricPrompt(this, ContextCompat.getMainExecutor(this), object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                val s = result.cryptoObject?.signature
                try {
                    s?.update(("unlock:" + System.currentTimeMillis()).toByteArray())
                    s?.sign()
                    opened()
                } catch (e: Exception) {
                    Toast.makeText(this@MainActivity, "Couldn't unlock: ${e.message}", Toast.LENGTH_LONG).show()
                }
            }
            override fun onAuthenticationError(code: Int, msg: CharSequence) {
                cover.text = "KorIoT is locked.\nTap to unlock."
                cover.setOnClickListener { unlock() }
            }
        })
        prompt.authenticate(
            BiometricPrompt.PromptInfo.Builder()
                .setTitle("Unlock KorIoT")
                .setSubtitle("Hola, ${prefs.getString("name", "")}")
                .setNegativeButtonText("Cancel")
                .setAllowedAuthenticators(BIOMETRIC_STRONG)
                .build(),
            BiometricPrompt.CryptoObject(sig))
    }

    private fun opened() {
        unlockedAt = System.currentTimeMillis()
        Toast.makeText(this, "Hola, ${prefs.getString("name", "")}", Toast.LENGTH_SHORT).show()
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
        @JavascriptInterface fun peerId(): String = Identity.peerId()
        @JavascriptInterface fun peerKey(): String = Identity.b64(Identity.peerPublic())
        @JavascriptInterface fun userKey(): String = Identity.userPublic()?.let { Identity.b64(it) } ?: ""

        /**
         * Signs a challenge with the user key after a fingerprint (signing in
         * the PC or the Pi with the phone). The answer arrives in
         * window.korSigned(id, signatureBase64url or "", error).
         */
        @JavascriptInterface fun signWithFinger(id: String, challengeB64: String) {
            main.post {
                val sig = Identity.userSignature()
                if (sig == null) { reply(id, "", "no fingerprint key on this phone"); return@post }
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

        private fun q(s: String) = "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""
    }

    @Suppress("unused")
    private fun nonce(): String = ByteArray(16).also { SecureRandom().nextBytes(it) }.let { Identity.b64(it) }
}
