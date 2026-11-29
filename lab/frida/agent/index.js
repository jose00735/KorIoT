// KorIoT lab Frida agent.
//
// 1. Disables TLS certificate pinning so mitmproxy can see the traffic.
// 2. Logs symmetric crypto (Cipher, Mac, SecretKeySpec) with keys, IVs,
//    plaintext and ciphertext, so app-level encryption inside TLS is readable.
// 3. Optional helpers: list loaded classes / native exports that look like crypto.
//
// Frida 17 no longer bundles the Java bridge, so this file is compiled with
// frida-compile (see package.json): `npm install && npm run build`.

import Java from "frida-java-bridge";

const MAX = 4096;
const cfg = { stacks: true, classFilter: null, listNative: false };

function hex(bytes) {
  if (bytes === null || bytes === undefined) return null;
  const n = Math.min(bytes.length, MAX);
  let s = "";
  for (let i = 0; i < n; i++) s += ((bytes[i] & 0xff) + 0x100).toString(16).slice(1);
  return bytes.length > MAX ? s + `…(+${bytes.length - MAX})` : s;
}

function utf8(bytes) {
  if (!bytes) return null;
  try {
    const n = Math.min(bytes.length, MAX);
    let out = "";
    for (let i = 0; i < n; i++) {
      const c = bytes[i] & 0xff;
      if (c < 9 || (c > 13 && c < 32) || c > 126) return null; // not printable ASCII
      out += String.fromCharCode(c);
    }
    return out;
  } catch (_) {
    return null;
  }
}

function stack() {
  if (!cfg.stacks) return undefined;
  try {
    const Log = Java.use("android.util.Log");
    const Ex = Java.use("java.lang.Exception");
    return Log.getStackTraceString(Ex.$new()).split("\n").slice(2, 10).map((l) => l.trim());
  } catch (_) {
    return undefined;
  }
}

function emit(rec) {
  rec.ts_device = Date.now();
  send(rec);
}

function tryHook(name, fn) {
  try {
    fn();
    emit({ type: "hook", ok: true, name });
  } catch (e) {
    emit({ type: "hook", ok: false, name, error: String(e) });
  }
}

function unpin() {
  tryHook("TrustManagerImpl.verifyChain", () => {
    const TMI = Java.use("com.android.org.conscrypt.TrustManagerImpl");
    TMI.verifyChain.implementation = function (untrusted) {
      return untrusted;
    };
  });
  tryHook("TrustManagerImpl.checkTrustedRecursive", () => {
    const TMI = Java.use("com.android.org.conscrypt.TrustManagerImpl");
    const ArrayList = Java.use("java.util.ArrayList");
    TMI.checkTrustedRecursive.implementation = function () {
      return ArrayList.$new();
    };
  });
  tryHook("okhttp3.CertificatePinner", () => {
    const CP = Java.use("okhttp3.CertificatePinner");
    CP.check.overloads.forEach((o) => {
      o.implementation = function () {};
    });
    try {
      CP["check$okhttp"].implementation = function () {};
    } catch (_) {}
  });
  tryHook("SSLContext.init (trust-all)", () => {
    const X509TM = Java.use("javax.net.ssl.X509TrustManager");
    const TrustAll = Java.registerClass({
      name: "dev.koriot.TrustAll",
      implements: [X509TM],
      methods: {
        checkClientTrusted(chain, authType) {},
        checkServerTrusted(chain, authType) {},
        getAcceptedIssuers() {
          return [];
        },
      },
    });
    const SSLContext = Java.use("javax.net.ssl.SSLContext");
    const init = SSLContext.init.overload(
      "[Ljavax.net.ssl.KeyManager;", "[Ljavax.net.ssl.TrustManager;", "java.security.SecureRandom");
    init.implementation = function (km, tm, sr) {
      init.call(this, km, [TrustAll.$new()], sr);
    };
  });
  tryHook("WebViewClient.onReceivedSslError", () => {
    const W = Java.use("android.webkit.WebViewClient");
    W.onReceivedSslError.implementation = function (view, handler) {
      handler.proceed();
    };
  });
}

function crypto() {
  const keys = new Map(); // identity hash -> {algo, key}

  tryHook("SecretKeySpec.<init>", () => {
    const SKS = Java.use("javax.crypto.spec.SecretKeySpec");
    SKS.$init.overload("[B", "java.lang.String").implementation = function (key, algo) {
      emit({ type: "crypto", op: "SecretKeySpec", algo, key: hex(key), key_text: utf8(key), stack: stack() });
      return this.$init(key, algo);
    };
  });

  tryHook("Cipher.init", () => {
    const Cipher = Java.use("javax.crypto.Cipher");
    Cipher.init.overloads.forEach((o) => {
      o.implementation = function () {
        const mode = arguments[0];
        const key = arguments[1];
        let iv = null;
        try {
          const params = arguments[2];
          if (params && params.$className && params.$className.indexOf("IvParameterSpec") >= 0) {
            iv = hex(Java.cast(params, Java.use("javax.crypto.spec.IvParameterSpec")).getIV());
          } else if (params && params.$className && params.$className.indexOf("GCMParameterSpec") >= 0) {
            iv = hex(Java.cast(params, Java.use("javax.crypto.spec.GCMParameterSpec")).getIV());
          }
        } catch (_) {}
        let kbytes = null;
        try {
          kbytes = key.getEncoded();
        } catch (_) {}
        keys.set(this.hashCode(), { algo: this.getAlgorithm(), key: hex(kbytes), iv, mode });
        emit({ type: "crypto", op: "Cipher.init", algo: this.getAlgorithm(),
               mode: mode === 1 ? "encrypt" : mode === 2 ? "decrypt" : String(mode),
               key: hex(kbytes), key_text: utf8(kbytes), iv });
        return o.apply(this, arguments);
      };
    });
  });

  tryHook("Cipher.doFinal", () => {
    const Cipher = Java.use("javax.crypto.Cipher");
    Cipher.doFinal.overloads.forEach((o) => {
      o.implementation = function () {
        const out = o.apply(this, arguments);
        const input = arguments.length > 0 && arguments[0] && arguments[0].length !== undefined ? arguments[0] : null;
        const meta = keys.get(this.hashCode()) || {};
        const isBytes = out && out.length !== undefined;
        emit({ type: "crypto", op: "Cipher.doFinal", algo: this.getAlgorithm(), mode: meta.mode === 1 ? "encrypt" : "decrypt",
               key: meta.key, iv: meta.iv, input: hex(input), input_text: utf8(input),
               output: isBytes ? hex(out) : null, output_text: isBytes ? utf8(out) : null, stack: stack() });
        return out;
      };
    });
  });

  tryHook("Mac.doFinal", () => {
    const Mac = Java.use("javax.crypto.Mac");
    const macKeys = new Map();
    Mac.init.overload("java.security.Key").implementation = function (key) {
      let k = null;
      try {
        k = key.getEncoded();
      } catch (_) {}
      macKeys.set(this.hashCode(), { key: hex(k), key_text: utf8(k) });
      return this.init(key);
    };
    Mac.doFinal.overload("[B").implementation = function (input) {
      const out = this.doFinal(input);
      emit({ type: "crypto", op: "Mac.doFinal", algo: this.getAlgorithm(), ...(macKeys.get(this.hashCode()) || {}),
             input: hex(input), input_text: utf8(input), output: hex(out), stack: stack() });
      return out;
    };
  });
}

function listClasses(filter) {
  const re = new RegExp(filter, "i");
  const found = [];
  Java.enumerateLoadedClasses({
    onMatch(name) {
      if (re.test(name)) found.push(name);
    },
    onComplete() {
      emit({ type: "classes", filter, classes: found.slice(0, 2000) });
    },
  });
}

function listNative() {
  const re = /(aes|encrypt|decrypt|hmac|sha256|md5|cipher|sign)/i;
  const hits = [];
  for (const m of Process.enumerateModules()) {
    if (!/\.so$/.test(m.name) || m.path.indexOf("/system/") === 0 || m.path.indexOf("/apex/") === 0) continue;
    try {
      for (const e of m.enumerateExports()) if (re.test(e.name)) hits.push({ module: m.name, name: e.name, type: e.type });
    } catch (_) {}
  }
  emit({ type: "native", exports: hits.slice(0, 3000) });
}

// Reads what an app needs to talk to its own cloud, for writing a compatible
// client: app id/secret (Tuya/ThingClips SDK), the APK signing certificate,
// where the secret sits in memory (the native signer combines it with other
// parts into its HMAC key), and the app's own answers for sample inputs.
// doCommandNative returns Object: a String or a byte[].
function javaValue(r) {
  if (r === null || r === undefined) return null;
  const cls = r.$className || "";
  if (cls.startsWith("[")) {
    const A = Java.use("java.lang.reflect.Array");
    const n = A.getLength(r), b = [];
    for (let i = 0; i < n; i++) b.push(A.getByte(r, i));
    return { hex: hex(b), text: utf8(b) };
  }
  return r.toString();
}

function secrets(samples, signInputs) {
  const out = { samples: [], signs: [], certs: [], memory: [] };
  Java.perform(() => {
    const str = (s) => Java.use("java.lang.String").$new(s);
    try {
      const NW = Java.use("com.thingclips.smart.android.network.ThingSmartNetWork");
      out.appId = NW.mAppId.value;
      out.appSecret = NW.mAppSecret.value;
      out.mD = NW.mD.value;
    } catch (e) { out.error = "ThingSmartNetWork: " + e; }
    try {
      const ctx = Java.use("android.app.ActivityThread").currentApplication().getApplicationContext();
      const info = ctx.getPackageManager().getPackageInfo(ctx.getPackageName(), 0x40);
      out.package = String(ctx.getPackageName());
      out.versionName = String(info.versionName.value);
      const sigs = info.signatures.value;
      const MD = Java.use("java.security.MessageDigest");
      for (let i = 0; i < sigs.length; i++) {
        const der = sigs[i].toByteArray();
        out.certs.push({ sha256: hex(MD.getInstance("SHA-256").digest(der)), sha1: hex(MD.getInstance("SHA-1").digest(der)), md5: hex(MD.getInstance("MD5").digest(der)) });
      }
      const NS = Java.use("com.thingclips.sdk.network.ThingNetworkSecurity");
      for (const [rid, ecode] of samples || []) {
        try {
          const k = NS.getEncryptoKey(rid, ecode === null ? null : ecode);
          out.samples.push({ requestId: rid, ecode, key: hex(k), key_text: utf8(k) });
        } catch (e) { out.samples.push({ requestId: rid, ecode, error: String(e) }); }
      }
      for (const s of signInputs || []) {
        try {
          const r = NS.doCommandNative(ctx, 1, str(s).getBytes(), null, out.mD === true);
          out.signs.push({ input: s, sign: javaValue(r) });
        } catch (e) { out.signs.push({ input: s, error: String(e) }); }
      }
    } catch (e) { out.error = (out.error || "") + " context: " + e; }
  });
  if (out.appSecret) { // native copies of the secret, with what surrounds them
    const pat = Array.from(out.appSecret).map((c) => c.charCodeAt(0).toString(16).padStart(2, "0")).join(" ");
    for (const r of Process.enumerateRanges({ protection: "rw-", coalesce: true })) {
      if (out.memory.length >= 40) break;
      let hits = [];
      try { hits = Memory.scanSync(r.base, r.size, pat); } catch (_) { continue; }
      for (const h of hits.slice(0, 10)) {
        const from = h.address.sub(Math.min(200, h.address.sub(r.base).toInt32()));
        let bytes = null;
        try { bytes = new Uint8Array(from.readByteArray(Math.min(300, r.base.add(r.size).sub(from).toInt32()))); } catch (_) { continue; }
        let txt = "";
        for (const b of bytes) txt += b >= 32 && b < 127 ? String.fromCharCode(b) : "·";
        out.memory.push({ module: (Process.findModuleByAddress(h.address) || {}).name || "heap", text: txt });
      }
    }
  }
  return out;
}

rpc.exports = {
  secrets(samples, signInputs) {
    return secrets(samples, signInputs);
  },
  configure(opts) {
    Object.assign(cfg, opts || {});
  },
  classes(filter) {
    Java.perform(() => listClasses(filter));
  },
  native() {
    listNative();
  },
};

// Apps built on Google Play services refuse to start (or nag with an
// "update Google Play services" dialog) when the emulator's copy is older
// than they want. Report it as up to date and keep the dialogs away; the
// emulator still has the real services for what the app actually calls.
function gms(attempt = 0) {
  const results = [
    ["com.google.android.gms.common.GoogleApiAvailability", ["isGooglePlayServicesAvailable"], 0],
    ["com.google.android.gms.common.GoogleApiAvailabilityLight", ["isGooglePlayServicesAvailable"], 0],
    ["com.google.android.gms.common.GooglePlayServicesUtil", ["isGooglePlayServicesAvailable"], 0],
    ["com.google.android.gms.common.GooglePlayServicesUtilLight", ["isGooglePlayServicesAvailable"], 0],
    ["com.google.android.gms.common.GoogleApiAvailability", ["showErrorDialogFragment", "showErrorNotification"], "skip"],
    ["com.google.android.gms.common.GooglePlayServicesUtil", ["showErrorDialogFragment", "showErrorNotification"], "skip"],
  ];
  let missing = 0;
  for (const [cls, methods, ret] of results) {
    let C;
    try { C = Java.use(cls); } catch (_) { missing++; continue; }
    for (const m of methods) {
      if (!C[m]) continue;
      tryHook(cls.split(".").pop() + "." + m, () => {
        for (const o of C[m].overloads) {
          o.implementation = function () {
            const t = o.returnType.name;
            if (ret === "skip") return t === "boolean" ? false : undefined;
            return ret;
          };
        }
      });
    }
  }
  // the app's own classes may not be loadable yet right after a spawn
  if (missing === results.length && attempt < 20) setTimeout(() => Java.perform(() => gms(attempt + 1)), 500);
}

Java.perform(() => {
  unpin();
  crypto();
  gms();
  emit({ type: "ready" });
});
