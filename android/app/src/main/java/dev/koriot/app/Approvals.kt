package dev.koriot.app

import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.Build
import android.util.Log
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/**
 * Requests waiting for the owner (a family member's order the hub passes on
 * only once the owner allows it) become notifications with Allow and Deny,
 * on the owner's phone, even with the app closed. A family member's phone
 * gets a notification with the owner's answer.
 *
 * It listens to the core's own event stream (/api/home/events), which on a
 * phone working through the PC carries the PC's requests too.
 */
class Approvals(private val ctx: Context, private val port: Int, private val token: () -> String) {
    companion object {
        const val CHANNEL = "requests"
        const val ANSWER = "dev.koriot.app.ANSWER"
    }

    @Volatile private var running = false
    private val shown = HashSet<String>() // requests notified as waiting here (the owner)
    @Volatile private var owner = false     // this stream carries requests: the owner's phone

    fun start() {
        if (running) return
        running = true
        Thread({ loop() }, "kor-requests").apply { isDaemon = true; start() }
    }

    fun stop() { running = false }

    private fun loop() {
        while (running) {
            try {
                val c = URL("http://127.0.0.1:$port/api/home/events").openConnection() as HttpURLConnection
                c.setRequestProperty("Cookie", "koriot=${token()}")
                c.setRequestProperty("Accept", "text/event-stream")
                c.readTimeout = 60_000 // the stream sends a ping every 20 s
                c.inputStream.bufferedReader().useLines { lines ->
                    for (l in lines) {
                        if (!running) break
                        if (l.startsWith("data: ")) event(l.substring(6))
                    }
                }
            } catch (e: Exception) {
                Log.d("korrequests", "stream: ${e.message}")
            }
            if (running) Thread.sleep(5000)
        }
    }

    private fun event(json: String) {
        val e = try { JSONObject(json) } catch (_: Exception) { return }
        if (e.optString("type") != "approval") return
        val a = e.optJSONObject("data") ?: return
        val id = a.optString("id")
        val nm = ctx.getSystemService(NotificationManager::class.java)
        val nid = 1000 + (id.hashCode() and 0xffff)
        val device = a.optString("device_name")
        when (a.optString("status")) {
            "waiting" -> {
                owner = true
                synchronized(shown) { shown += id }
                val p = a.optJSONObject("params")
                val what = if (a.optString("capability") == "switch" && a.optString("action") == "set") {
                    if (p?.optBoolean("on") == true) es("encender $device", "turn on $device") else es("apagar $device", "turn off $device")
                } else "${a.optString("capability")}.${a.optString("action")} · $device"
                val n = builder()
                    .setContentTitle(es("${a.optString("name")} pide $what", "${a.optString("name")} asks to $what"))
                    .setContentText(es("Por el hub, porque su teléfono no lo controla directamente. Vence en 2 minutos.",
                        "Through the hub: their phone isn't controlling it directly. Expires in 2 minutes."))
                    .setContentIntent(open())
                    .addAction(Notification.Action.Builder(null, es("Denegar", "Deny"), answer(id, false, nid + 1)).build())
                    .addAction(Notification.Action.Builder(null, es("Permitir", "Allow"), answer(id, true, nid + 2)).build())
                    .apply { if (Build.VERSION.SDK_INT >= 26) setTimeoutAfter(120_000) }
                    .build()
                nm.notify(nid, n)
            }
            else -> {
                val mine = synchronized(shown) { shown.remove(id) }
                nm.cancel(nid)
                if (mine || owner) return // the owner answered (here or elsewhere): nothing more to say
                // a family member's phone: the owner's answer to its request
                val title = when (a.optString("status")) {
                    "allowed" -> if (a.optString("result").isEmpty()) es("Permitido: $device", "Allowed: $device")
                                 else "$device: ${a.optString("result")}"
                    "denied" -> es("El dueño no permitió $device", "The owner didn't allow $device")
                    else -> es("Sin respuesta del dueño: $device", "No answer from the owner: $device")
                }
                nm.notify(nid, builder().setContentTitle(title).setContentIntent(open()).setAutoCancel(true).build())
            }
        }
    }

    private fun builder(): Notification.Builder =
        (if (Build.VERSION.SDK_INT >= 26) Notification.Builder(ctx, CHANNEL) else Notification.Builder(ctx))
            .setSmallIcon(R.drawable.ic_stat)
            .setCategory(Notification.CATEGORY_MESSAGE)

    private fun open(): PendingIntent = PendingIntent.getActivity(ctx, 0, Intent(ctx, MainActivity::class.java),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

    private fun answer(id: String, allow: Boolean, code: Int): PendingIntent {
        val i = Intent(ctx, KorService::class.java).setAction(ANSWER).putExtra("id", id).putExtra("allow", allow)
        return PendingIntent.getService(ctx, code, i, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    /** Sends the owner's answer to the hub. */
    fun answer(id: String, allow: Boolean) {
        try {
            val c = URL("http://127.0.0.1:$port/api/home/approvals/$id").openConnection() as HttpURLConnection
            c.requestMethod = "POST"
            c.doOutput = true
            c.setRequestProperty("Cookie", "koriot=${token()}")
            c.setRequestProperty("X-KorIoT", "1")
            c.setRequestProperty("Content-Type", "application/json")
            c.outputStream.use { it.write("""{"allow":$allow}""".toByteArray()) }
            c.inputStream.close()
        } catch (e: Exception) {
            Log.w("korrequests", "answer: ${e.message}")
        }
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.cancel(1000 + (id.hashCode() and 0xffff))
        synchronized(shown) { shown.remove(id) }
    }
}
