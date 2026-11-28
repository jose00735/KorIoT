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

rpc.exports = {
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

Java.perform(() => {
  unpin();
  crypto();
  emit({ type: "ready" });
});
