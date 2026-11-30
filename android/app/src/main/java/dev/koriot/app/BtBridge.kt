package dev.koriot.app

import android.annotation.SuppressLint
import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothSocket
import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.wifi.WifiManager
import android.util.Log
import org.json.JSONArray
import org.json.JSONObject
import java.io.InputStream
import java.io.OutputStream
import java.net.Inet4Address
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.security.SecureRandom
import java.util.UUID

/**
 * Bluetooth for the Go core: Android doesn't let a plain process open
 * Bluetooth sockets, so the core asks this bridge on 127.0.0.1 instead.
 *
 *   "<token> connect <MAC> <channel>\n" → "ok\n", then the RFCOMM bytes both ways
 *   "<token> paired\n"                  → "ok [{"name":…,"mac":…}]\n"
 *   "<token> wifi\n"                    → "ok {"wifi":true,"ssid":…,"bssid":…,"ip":…,"prefix":24}\n"
 *
 * Errors answer "err <message>\n". The token keeps other apps out.
 */
class BtBridge(private val ctx: Context) {
    companion object {
        val SPP: UUID = UUID.fromString("00001101-0000-1000-8000-00805f9b34fb")
    }

    val token: String = ByteArray(16).also { SecureRandom().nextBytes(it) }.joinToString("") { "%02x".format(it) }
    private val server = ServerSocket(0, 8, InetAddress.getByName("127.0.0.1"))
    val address: String get() = "127.0.0.1:${server.localPort}"

    private val adapter: BluetoothAdapter? =
        (ctx.getSystemService(Context.BLUETOOTH_SERVICE) as? BluetoothManager)?.adapter

    fun start() {
        Thread({
            while (!server.isClosed) {
                val c = try { server.accept() } catch (e: Exception) { break }
                Thread({ serve(c) }, "kor-bt").start()
            }
        }, "kor-bt-accept").apply { isDaemon = true; start() }
    }

    fun stop() = try { server.close() } catch (_: Exception) {}

    private fun readLine(i: InputStream): String {
        val sb = StringBuilder()
        while (sb.length < 200) {
            val b = i.read()
            if (b < 0 || b == '\n'.code) break
            sb.append(b.toChar())
        }
        return sb.toString().trim()
    }

    @SuppressLint("MissingPermission") // asked for by MainActivity; failures answer "err"
    private fun serve(c: Socket) {
        c.use { sock ->
            val inp = sock.getInputStream()
            val out = sock.getOutputStream()
            val parts = readLine(inp).split(" ")
            fun answer(s: String) { out.write((s + "\n").toByteArray()); out.flush() }
            if (parts.size < 2 || parts[0] != token) { answer("err not allowed"); return }
            if (parts[1] == "wifi") {
                try { answer("ok ${wifiInfo()}") } catch (e: Exception) { answer("err ${e.message}") }
                return
            }
            val bt = adapter
            if (bt == null) { answer("err this phone has no Bluetooth"); return }
            try {
                if (!bt.isEnabled) { answer("err Bluetooth is off on this phone"); return }
                when (parts[1]) {
                    "paired" -> {
                        val arr = JSONArray()
                        for (d in bt.bondedDevices) {
                            // isConnected() is hidden API; when it's missing the device is just listed
                            val on = try { d.javaClass.getMethod("isConnected").invoke(d) as? Boolean ?: false } catch (e: Exception) { false }
                            arr.put(JSONObject().put("name", d.name ?: "").put("mac", d.address).put("connected", on))
                        }
                        answer("ok $arr")
                    }
                    "connect" -> {
                        if (parts.size < 3) { answer("err which device?"); return }
                        val dev = bt.getRemoteDevice(parts[2].uppercase())
                        bt.cancelDiscovery()
                        val ch = parts.getOrNull(3)?.toIntOrNull() ?: 0
                        val bs: BluetoothSocket = if (ch > 0) {
                            // createRfcommSocket(channel) is hidden API; fall back to the service UUID
                            try {
                                dev.javaClass.getMethod("createRfcommSocket", Int::class.javaPrimitiveType).invoke(dev, ch) as BluetoothSocket
                            } catch (e: Exception) { dev.createRfcommSocketToServiceRecord(SPP) }
                        } else dev.createRfcommSocketToServiceRecord(SPP)
                        try { bs.connect() } catch (e: Exception) {
                            try { bs.close() } catch (_: Exception) {}
                            answer("err ${e.message ?: "no answer"}"); return
                        }
                        answer("ok")
                        pipe(bs, sock)
                    }
                    else -> answer("err unknown request")
                }
            } catch (e: SecurityException) {
                answer("err KorIoT needs the Nearby devices permission: open the app once and allow it")
            } catch (e: Exception) {
                Log.w("korbt", "bridge", e)
                try { answer("err ${e.message}") } catch (_: Exception) {}
            }
        }
    }

    /**
     * The network the phone is on: Wi-Fi name and access point (they need the
     * location permission, and location turned on), and the subnet.
     */
    @Suppress("DEPRECATION")
    private fun wifiInfo(): JSONObject {
        val o = JSONObject()
        val cm = ctx.getSystemService(ConnectivityManager::class.java) ?: return o
        val net = cm.activeNetwork
        val caps = cm.getNetworkCapabilities(net)
        val onWifi = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true
        o.put("wifi", onWifi)
        o.put("cellular", caps?.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) == true)
        if (!onWifi) return o
        cm.getLinkProperties(net)?.linkAddresses?.firstOrNull { it.address is Inet4Address }?.let {
            o.put("ip", it.address.hostAddress).put("prefix", it.prefixLength)
        }
        try {
            val wi = ctx.applicationContext.getSystemService(WifiManager::class.java)?.connectionInfo
            var ssid = wi?.ssid?.trim('"') ?: ""
            if (ssid == "<unknown ssid>") ssid = ""
            var bssid = wi?.bssid ?: ""
            if (bssid == "02:00:00:00:00:00") bssid = ""
            o.put("ssid", ssid).put("bssid", bssid)
        } catch (_: SecurityException) {}
        return o
    }

    private fun pipe(bs: BluetoothSocket, sock: Socket) {
        val a = Thread { copy(bs.inputStream, sock.getOutputStream()); try { sock.close() } catch (_: Exception) {} }
        a.start()
        copy(sock.getInputStream(), bs.outputStream)
        try { bs.close() } catch (_: Exception) {}
        a.join(2000)
    }

    private fun copy(i: InputStream, o: OutputStream) {
        val buf = ByteArray(1024)
        try {
            while (true) {
                val n = i.read(buf)
                if (n < 0) break
                o.write(buf, 0, n); o.flush()
            }
        } catch (_: Exception) {}
    }
}
