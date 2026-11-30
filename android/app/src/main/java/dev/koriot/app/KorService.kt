package dev.koriot.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import java.io.File
import java.net.InetSocketAddress
import java.net.Socket
import java.security.SecureRandom

/**
 * Runs the KorIoT core (libkorphone.so, the Go hub built for Android) in the
 * background, so the phone keeps controlling devices, recording energy and
 * standing by for the PC's hub while the app is closed.
 */
class KorService : Service() {
    companion object {
        const val PORT = 8710
        private const val CHANNEL = "hub"
        @Volatile var running = false

        fun token(ctx: Context): String {
            val p = ctx.getSharedPreferences("koriot", MODE_PRIVATE)
            p.getString("token", null)?.let { return it }
            val b = ByteArray(24).also { SecureRandom().nextBytes(it) }
            val t = b.joinToString("") { "%02x".format(it) }
            p.edit().putString("token", t).apply()
            return t
        }

        fun start(ctx: Context) {
            val i = Intent(ctx, KorService::class.java)
            if (Build.VERSION.SDK_INT >= 26) ctx.startForegroundService(i) else ctx.startService(i)
        }

        fun up(): Boolean = try {
            Socket().use { it.connect(InetSocketAddress("127.0.0.1", PORT), 300); true }
        } catch (e: Exception) { false }
    }

    private var proc: Process? = null
    private var thread: Thread? = null
    private var multicast: WifiManager.MulticastLock? = null
    private var wake: PowerManager.WakeLock? = null
    private var bt: BtBridge? = null
    private val approvals by lazy { Approvals(this, PORT) { token(this) } }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (Build.VERSION.SDK_INT >= 26) {
            val nm = getSystemService(NotificationManager::class.java)
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "KorIoT hub", NotificationManager.IMPORTANCE_LOW))
            nm.createNotificationChannel(NotificationChannel(Approvals.CHANNEL, es("Solicitudes", "Requests"), NotificationManager.IMPORTANCE_HIGH))
        }
        // Allow or Deny tapped on a request's notification
        if (intent?.action == Approvals.ANSWER) {
            val id = intent.getStringExtra("id") ?: ""
            val allow = intent.getBooleanExtra("allow", false)
            Thread { approvals.answer(id, allow) }.start()
        }
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val n = (if (Build.VERSION.SDK_INT >= 26) Notification.Builder(this, CHANNEL) else Notification.Builder(this))
            .setSmallIcon(R.drawable.ic_stat)
            .setContentTitle("KorIoT is running your home")
            .setContentText("Controlling devices and keeping energy history on this phone")
            .setContentIntent(open)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= 34) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        else startForeground(1, n)
        if (thread == null) {
            // devices announce themselves by multicast (eWeLink mDNS, Tuya broadcasts):
            // Android drops those packets unless an app holds this lock
            multicast = (applicationContext.getSystemService(WIFI_SERVICE) as WifiManager)
                .createMulticastLock("koriot").apply { setReferenceCounted(false); acquire() }
            wake = (getSystemService(POWER_SERVICE) as PowerManager)
                .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "koriot:hub").apply { setReferenceCounted(false) }
            bt = try { BtBridge(this).apply { start() } } catch (e: Exception) { Log.w("korphone", "no Bluetooth bridge", e); null }
            thread = Thread({ supervise() }, "korphone").apply { start() }
            approvals.start()
        }
        return START_STICKY
    }

    private fun dnsServers(): String {
        val cm = getSystemService(CONNECTIVITY_SERVICE) as ConnectivityManager
        val lp = cm.getLinkProperties(cm.activeNetwork) ?: return ""
        return lp.dnsServers.joinToString(",") { it.hostAddress ?: "" }
    }

    /** Starts the core and restarts it if it stops (with a growing pause). */
    private fun supervise() {
        val bin = File(applicationInfo.nativeLibraryDir, "libkorphone.so")
        val data = File(filesDir, "core").apply { mkdirs() }
        var pause = 1000L
        running = true
        while (running) {
            try {
                val pb = ProcessBuilder(bin.absolutePath, "-data", data.absolutePath, "-addr", "127.0.0.1:$PORT",
                    "-token", token(this), "-dns", dnsServers())
                pb.redirectErrorStream(true)
                pb.environment()["HOME"] = filesDir.absolutePath
                pb.environment()["TMPDIR"] = cacheDir.absolutePath
                bt?.let { pb.environment()["KORIOT_BT_BRIDGE"] = it.address; pb.environment()["KORIOT_BT_TOKEN"] = it.token }
                val p = pb.start()
                proc = p
                val started = System.currentTimeMillis()
                p.inputStream.bufferedReader().forEachLine { Log.i("korphone", it) }
                val code = p.waitFor()
                Log.w("korphone", "core stopped ($code)")
                if (System.currentTimeMillis() - started > 60_000) pause = 1000L
            } catch (e: Exception) {
                Log.e("korphone", "core failed to start", e)
            }
            if (!running) break
            Thread.sleep(pause)
            pause = (pause * 2).coerceAtMost(60_000L)
        }
    }

    override fun onDestroy() {
        running = false
        approvals.stop()
        proc?.destroy()
        bt?.stop()
        multicast?.release()
        wake?.release()
        super.onDestroy()
    }
}

/** Spanish when the phone is in Spanish. */
fun es(spanish: String, english: String): String =
    if (java.util.Locale.getDefault().language == "es") spanish else english
