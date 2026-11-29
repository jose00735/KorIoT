package dev.koriot.app

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.math.BigInteger
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec

/**
 * This phone's keys, kept in the Android Keystore (secure hardware when the
 * phone has it). They never leave the phone:
 *  - the peer key signs what this phone sends (orders, results, leases);
 *  - the user key needs the fingerprint for every signature: signing in
 *    here, signing in the PC or the Pi with the phone, approving changes.
 * The same P-256 keys and peer IDs as core/identity in Go.
 */
object Identity {
    private const val PEER = "koriot-peer"
    private const val USER = "koriot-user"
    private val ks: KeyStore by lazy { KeyStore.getInstance("AndroidKeyStore").apply { load(null) } }

    private fun ensure(alias: String, needsFinger: Boolean) {
        if (ks.containsAlias(alias)) return
        val b = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN or KeyProperties.PURPOSE_VERIFY)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256)
        if (needsFinger) {
            b.setUserAuthenticationRequired(true)
            if (Build.VERSION.SDK_INT >= 30) {
                b.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
            }
            if (Build.VERSION.SDK_INT >= 24) b.setInvalidatedByBiometricEnrollment(true)
        }
        val g = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore")
        try {
            if (Build.VERSION.SDK_INT >= 28) b.setIsStrongBoxBacked(true)
            g.initialize(b.build())
            g.generateKeyPair()
        } catch (e: Exception) { // no StrongBox: the TEE is fine
            if (Build.VERSION.SDK_INT >= 28) b.setIsStrongBoxBacked(false)
            g.initialize(b.build())
            g.generateKeyPair()
        }
    }

    /** Uncompressed P-256 point (65 bytes), the format Go uses. */
    private fun point(alias: String): ByteArray {
        val pk = ks.getCertificate(alias).publicKey as ECPublicKey
        fun fixed(v: BigInteger): ByteArray {
            val b = v.toByteArray()
            return when {
                b.size == 32 -> b
                b.size > 32 -> b.copyOfRange(b.size - 32, b.size)
                else -> ByteArray(32 - b.size) + b
            }
        }
        return byteArrayOf(4) + fixed(pk.w.affineX) + fixed(pk.w.affineY)
    }

    fun peerPublic(): ByteArray { ensure(PEER, false); return point(PEER) }

    fun userPublic(): ByteArray? = try { ensure(USER, true); point(USER) } catch (e: Exception) { null }

    /** kp-… : the first 10 bytes of SHA-256 of the public key, base32 lowercase. */
    fun peerId(): String {
        val h = MessageDigest.getInstance("SHA-256").digest(peerPublic()).copyOf(10)
        return "kp-" + base32(h).lowercase()
    }

    /** Signature for the user key, to be unlocked by BiometricPrompt. */
    fun userSignature(): Signature? = try {
        ensure(USER, true)
        Signature.getInstance("SHA256withECDSA").apply { initSign(ks.getKey(USER, null) as PrivateKey) }
    } catch (e: Exception) {
        null // no fingerprint enrolled, or the key was invalidated by a new fingerprint
    }

    fun resetUserKey() { if (ks.containsAlias(USER)) ks.deleteEntry(USER) }

    /** Signs with the peer key (no fingerprint): envelopes, results. */
    fun signPeer(data: ByteArray): ByteArray {
        ensure(PEER, false)
        val s = Signature.getInstance("SHA256withECDSA")
        s.initSign(ks.getKey(PEER, null) as PrivateKey)
        s.update(data)
        return derToRaw(s.sign())
    }

    /** Java gives DER; Go's identity package wants r||s (64 bytes). */
    fun derToRaw(der: ByteArray): ByteArray {
        var i = 2
        if (der[1].toInt() and 0x80 != 0) i += der[1].toInt() and 0x7f
        fun int(): ByteArray {
            i++ // 0x02
            val n = der[i++].toInt()
            val v = der.copyOfRange(i, i + n); i += n
            return when {
                v.size == 32 -> v
                v.size > 32 -> v.copyOfRange(v.size - 32, v.size)
                else -> ByteArray(32 - v.size) + v
            }
        }
        return int() + int()
    }

    fun b64(b: ByteArray): String = Base64.encodeToString(b, Base64.URL_SAFE or Base64.NO_PADDING or Base64.NO_WRAP)

    private fun base32(b: ByteArray): String {
        val abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
        val sb = StringBuilder()
        var buf = 0
        var bits = 0
        for (x in b) {
            buf = (buf shl 8) or (x.toInt() and 0xff); bits += 8
            while (bits >= 5) { sb.append(abc[(buf shr (bits - 5)) and 31]); bits -= 5 }
        }
        if (bits > 0) sb.append(abc[(buf shl (5 - bits)) and 31])
        return sb.toString()
    }
}
