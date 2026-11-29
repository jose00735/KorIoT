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

function stack(depth = 8) {
  if (!cfg.stacks) return undefined;
  try {
    const Log = Java.use("android.util.Log");
    const Ex = Java.use("java.lang.Exception");
    return Log.getStackTraceString(Ex.$new()).split("\n").slice(2, 2 + depth).map((l) => l.trim());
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
    return true;
  } catch (e) {
    emit({ type: "hook", ok: false, name, error: String(e) });
    return false;
  }
}

function unpin() {
  const okVerify = tryHook("TrustManagerImpl.verifyChain", () => {
    const TMI = Java.use("com.android.org.conscrypt.TrustManagerImpl");
    TMI.verifyChain.implementation = function (untrusted) {
      return untrusted;
    };
  });
  const okRecursive = tryHook("TrustManagerImpl.checkTrustedRecursive", () => {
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
  appTrustManagers();
  // Last resort only: swapping the app's trust manager for a bare one breaks
  // OkHttp's certificate checks (it can't rebuild the chain without Android's
  // own trust manager), which makes every request of Thing/Tuya apps fail.
  // Android's trust manager already accepts the Lab's CA (and the hooks above).
  if (!okVerify && !okRecursive) tryHook("SSLContext.init (trust-all)", () => {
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
      if (!signInputs || !signInputs.length) signInputs = ["a=koriot.check||time=1", "requestId=00000000-0000-4000-8000-000000000000||v=1.0"];
      for (const s of signInputs) {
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

// Hooks on the app's own classes need its class loader, which doesn't exist
// yet right after a spawn: run fn now if the app is up (attach), or as soon
// as Android has created the app (Application.attach), before its content
// providers and onCreate run.
function whenAppLoaded(name, fn) {
  let done = false;
  const run = (loader) => {
    if (done) return;
    done = true;
    try { fn(loader ? Java.ClassFactory.get(loader) : Java); } catch (e) { emit({ type: "hook", ok: false, name, error: String(e) }); }
  };
  try {
    const app = Java.use("android.app.ActivityThread").currentApplication();
    if (app) return run(app.getClassLoader());
  } catch (_) {}
  // after a spawn, Java.perform waits for the app's class loader, so it is
  // usually there already even though the app object isn't published yet
  try {
    if (Java.classFactory.loader !== null) return run(Java.classFactory.loader);
  } catch (_) {}
  tryHook("Application.attach (" + name + ")", () => {
    const A = Java.use("android.app.Application");
    const attach = A.attach.overload("android.content.Context");
    const prev = attach.implementation;
    attach.implementation = function (ctx) {
      if (prev) prev.call(this, ctx); else attach.call(this, ctx);
      run(ctx.getClassLoader());
    };
  });
}

// A method's return type, whichever way Frida spells it ("int" or "I").
const isType = (o, cls, sig) => o.returnType.className === cls || o.returnType.name === cls || o.returnType.name === sig;

// The emulator gets an IPv6 address but no IPv6 route through the Lab's
// tunnel, so connections to IPv6 answers time out (10 s each) before apps
// fall back to IPv4. Hand out the IPv4 answers only, when there are any.
function preferIPv4() {
  tryHook("InetAddress.getAllByName (IPv4 first)", () => {
    const IA = Java.use("java.net.InetAddress");
    const I4 = Java.use("java.net.Inet4Address");
    const o = IA.getAllByName.overload("java.lang.String");
    o.implementation = function (host) {
      const all = o.call(this, host);
      const v4 = [];
      for (let i = 0; i < all.length; i++) if (I4.class.isInstance(all[i])) v4.push(all[i]);
      if (!v4.length || v4.length === all.length) return all;
      return Java.array("java.net.InetAddress", v4);
    };
  });
}

// Neutralise methods by name on a class, if the class is there.
function stub(factory, cls, methods, ret) {
  let C;
  try { C = factory.use(cls); } catch (_) {
    emit({ type: "appcheck", what: "class missing", name: cls });
    return false;
  }
  for (const m of methods) {
    if (!C[m]) {
      emit({ type: "appcheck", what: "method missing", name: cls + "." + m });
      continue;
    }
    tryHook(cls.split(".").pop() + "." + m, () => {
      for (const o of C[m].overloads) {
        o.implementation = function () {
          if (typeof ret === "function") return ret.call(this, o, arguments);
          return isType(o, "boolean", "Z") ? (ret === undefined ? false : ret) : ret;
        };
      }
    });
  }
  return true;
}

// Apps built on Google Play services may refuse to start, or nag with an
// "update Google Play services" dialog, when the emulator's copy is older than
// they want: report it as up to date. The real services stay available.
function gms(f) {
  const ok = (o) => (isType(o, "int", "I") ? 0 : undefined);
  for (const c of ["GoogleApiAvailability", "GoogleApiAvailabilityLight", "GooglePlayServicesUtil", "GooglePlayServicesUtilLight"]) {
    stub(f, "com.google.android.gms.common." + c, ["isGooglePlayServicesAvailable"], ok);
  }
  for (const c of ["GoogleApiAvailability", "GooglePlayServicesUtil"]) {
    stub(f, "com.google.android.gms.common." + c, ["showErrorDialogFragment", "showErrorNotification"], false);
  }
}

// Google Play's automatic integrity protection ("pairip") checks the app's
// licence with the Play Store, which the emulator doesn't have, and shows
// "Something went wrong. Check that Google Play is enabled…". The app is the
// untouched one from your phone, where that check passes; skip it here.
// If the licence check still fails somewhere, it ends the app (which then
// restarts without Frida). Refuse exits that come from the licence code.
function noLicenceExit() {
  const Log = Java.use("android.util.Log");
  const Ex = Java.use("java.lang.Exception");
  const fromLicence = () => /pairip|licensecheck/.test(String(Log.getStackTraceString(Ex.$new())));
  tryHook("System.exit (licence)", () => {
    const S = Java.use("java.lang.System");
    S.exit.implementation = function (code) {
      if (fromLicence()) { emit({ type: "appcheck", what: "blocked exit", arg: "System.exit(" + code + ")", stack: stack() }); return; }
      return this.exit(code);
    };
  });
  tryHook("Process.killProcess (licence)", () => {
    const P = Java.use("android.os.Process");
    P.killProcess.implementation = function (pid) {
      if (fromLicence()) { emit({ type: "appcheck", what: "blocked exit", arg: "killProcess(" + pid + ")", stack: stack() }); return; }
      return this.killProcess(pid);
    };
  });
  tryHook("Activity.finishAffinity (licence)", () => {
    const A = Java.use("android.app.Activity");
    A.finishAffinity.implementation = function () {
      if (fromLicence()) { emit({ type: "appcheck", what: "blocked exit", arg: "finishAffinity", stack: stack() }); return; }
      return this.finishAffinity();
    };
  });
}

// The Thing/Tuya SDK pins its servers' certificates with OkHttp's
// CertificatePinner, renamed by the app's obfuscator. Find it through the
// SDK's own (unrenamed) ThingCertificatePinner.createPinner and make its
// checks pass, so the Lab's proxy certificate is accepted.
function thingPinner(f) {
  let TCP;
  try { TCP = f.use("com.thingclips.smart.android.network.http.pin.ThingCertificatePinner"); } catch (_) { return; }
  tryHook("ThingCertificatePinner → OkHttp pinner", () => {
    let pinCls = null;
    for (const m of TCP.class.getDeclaredMethods()) {
      if (String(m.getName()) === "createPinner") pinCls = String(m.getReturnType().getName());
    }
    if (!pinCls || pinCls === "void") throw new Error("createPinner not found");
    const CP = f.use(pinCls);
    let hooked = 0;
    for (const m of CP.class.getDeclaredMethods()) {
      const params = m.getParameterTypes();
      if (String(m.getReturnType().getName()) !== "void" || params.length !== 2 || String(params[0].getName()) !== "java.lang.String") continue;
      const name = String(m.getName());
      if (!CP[name]) continue;
      for (const o of CP[name].overloads) {
        if (o.argumentTypes.length !== 2 || o.argumentTypes[0].className !== "java.lang.String") continue;
        o.implementation = function (host) {
          emit({ type: "appcheck", what: "pinning skipped", arg: String(host) });
        };
        hooked++;
      }
    }
    if (!hooked) throw new Error("no pin check found in " + pinCls);
  });
}

// Network failures inside the app, with where they came from.
// Apps that pin inside their own X509TrustManager (eWeLink: "server's pinner
// is not equals to client's pinner") fail during the TLS handshake, before
// OkHttp's CertificatePinner ever runs. Android's own trust manager is
// already patched above; for any other trust manager the check still runs,
// but a failure is logged as "pinning skipped" and the connection goes on.
function appTrustManagers() {
  const own = (name) => /^(com\.android\.org\.conscrypt|org\.conscrypt|android\.|java\.|javax\.|sun\.)/.test(name);
  const told = new Set();
  const skipped = (where, cls, e) => {
    const key = where + "|" + cls;
    if (told.has(key)) return;
    told.add(key);
    emit({ type: "appcheck", what: "pinning skipped", name: cls, arg: where + ": " + String(e && e.message ? e.message : e).slice(0, 300) });
  };
  // Every handshake goes through here, whatever trust manager the app made.
  tryHook("Conscrypt Platform.checkServerTrusted (app trust managers)", () => {
    const P = Java.use("com.android.org.conscrypt.Platform");
    const os = P.checkServerTrusted.overloads;
    if (!os.length) throw new Error("no overloads");
    for (const o of os) {
      o.implementation = function () {
        let cls = "?";
        try { cls = String(arguments[0].getClass().getName()); } catch (_) {}
        try {
          return o.apply(this, arguments);
        } catch (e) {
          if (own(cls) && cls.indexOf("TrustManagerImpl") >= 0) throw e;
          skipped("handshake", cls, e);
        }
      };
    }
  });
  // Belt and braces (other TLS stacks, older Androids): patch the app's
  // trust manager classes themselves when they're handed to SSLContext.init.
  const patched = new Set();
  const patch = (tm) => {
    let k = tm.getClass();
    while (k) {
      const name = String(k.getName());
      if (own(name) || patched.has(name)) break;
      patched.add(name);
      try {
        const C = Java.ClassFactory.get(k.getClassLoader()).use(name);
        const ArrayList = Java.use("java.util.ArrayList");
        const Arrays = Java.use("java.util.Arrays");
        for (const o of (C.checkServerTrusted ? C.checkServerTrusted.overloads : [])) {
          const list = o.returnType && /List/.test(o.returnType.className || "");
          o.implementation = function () {
            try {
              return o.apply(this, arguments);
            } catch (e) {
              skipped("trust manager", name, e);
              return list ? ArrayList.$new(Arrays.asList(arguments[0])) : undefined;
            }
          };
        }
        emit({ type: "hook", ok: true, name: "trust manager " + name });
      } catch (e) {
        emit({ type: "hook", ok: false, name: "trust manager " + name, error: String(e) });
      }
      k = k.getSuperclass();
    }
  };
  tryHook("SSLContext.init (app trust managers)", () => {
    const SSLContext = Java.use("javax.net.ssl.SSLContext");
    const init = SSLContext.init.overload(
      "[Ljavax.net.ssl.KeyManager;", "[Ljavax.net.ssl.TrustManager;", "java.security.SecureRandom");
    init.implementation = function (km, tms, sr) {
      if (tms) for (let i = 0; i < tms.length; i++) { try { if (tms[i]) patch(tms[i]); } catch (_) {} }
      return init.call(this, km, tms, sr);
    };
  });
}

function netErrors() {
  const classes = ["javax.net.ssl.SSLPeerUnverifiedException", "javax.net.ssl.SSLHandshakeException",
    "java.net.UnknownHostException", "java.net.ConnectException", "java.net.SocketTimeoutException",
    "java.security.cert.CertificateException"];
  for (const cls of classes) {
    tryHook(cls.split(".").pop() + " (trace)", () => {
      const E = Java.use(cls);
      for (const o of E.$init.overloads) {
        o.implementation = function () {
          emit({ type: "appcheck", what: "network error", name: cls.split(".").pop(),
            arg: arguments.length ? String(arguments[0]).slice(0, 300) : "", stack: stack(cls.indexOf("Certificate") >= 0 ? 30 : 8) });
          return o.apply(this, arguments);
        };
      }
    });
  }
}

function pairip(f) {
  const checks = ["initializeLicenseCheck", "connectToLicensingService", "checkLicenseInternal",
    "startPaywallActivity", "startErrorDialogActivity", "handleError"];
  stub(f, "com.pairip.licensecheck.LicenseClient", checks, undefined);
  stub(f, "com.pairip.licensecheck3.LicenseClientV3", checks, undefined);
  for (const cls of ["com.pairip.licensecheck.LicenseActivity", "com.pairip.licensecheck3.LicenseActivity"]) {
    stub(f, cls, ["onStart"], function (o, args) {
      o.apply(this, args); // Android insists on the original onStart
      this.finish();
    });
  }
}

// What the app asks Android about itself and Google Play, whichever library
// does the asking (names inside the app may be obfuscated; Android's aren't).
// Each answer is logged as an "appcheck" event in frida.jsonl.
function appChecks() {
  const intentInfo = (i) => {
    if (!i) return null;
    const c = i.getComponent();
    return { action: i.getAction() ? String(i.getAction()) : null, package: i.getPackage() ? String(i.getPackage()) : null,
      component: c ? String(c.flattenToShortString()) : null };
  };
  tryHook("Activity.performCreate (trace)", () => {
    const A = Java.use("android.app.Activity");
    for (const o of A.performCreate.overloads) {
      o.implementation = function () {
        const name = String(this.getClass().getName());
        emit({ type: "appcheck", what: "activity", name, intent: intentInfo(this.getIntent()), stack: stack() });
        const r = o.apply(this, arguments);
        // Play's licence screen ("Something went wrong… Check that Google Play is enabled"): close it
        if (/^com\.pairip\.licensecheck/.test(name)) {
          emit({ type: "appcheck", what: "closed licence screen", name });
          this.finish();
        }
        return r;
      };
    }
  });
  tryHook("ContextImpl.bindService (trace)", () => {
    const C = Java.use("android.app.ContextImpl");
    for (const o of C.bindService.overloads) {
      o.implementation = function () {
        const r = o.apply(this, arguments);
        emit({ type: "appcheck", what: "bindService", intent: intentInfo(arguments[0]), result: r, stack: stack() });
        return r;
      };
    }
  });
  tryHook("PackageManager queries (trace)", () => {
    const P = Java.use("android.app.ApplicationPackageManager");
    const watch = (m) => {
      if (!P[m]) return;
      for (const o of P[m].overloads) {
        o.implementation = function () {
          const arg = arguments.length ? String(arguments[0]) : "";
          if ((m === "getPackageInfo" || m === "getApplicationInfo") && ROOT_PKGS.indexOf(arg) >= 0) {
            emit({ type: "appcheck", what: "root probe", arg: "app " + arg, result: "hidden" });
            throw Java.use("android.content.pm.PackageManager$NameNotFoundException").$new(arg);
          }
          let r, err = null, thrown = null;
          try { r = o.apply(this, arguments); } catch (e) { thrown = e; err = String(e); }
          if (/vending|gms|google|\.licensing/.test(arg) || m.indexOf("Install") >= 0) {
            emit({ type: "appcheck", what: m, arg, result: err ? "throws " + err.split("\n")[0] : r === null || r === undefined ? null : String(r).slice(0, 200), stack: stack() });
          }
          if (thrown) throw thrown; // the app's own NameNotFoundException handling still applies
          // the app came from the Play Store as far as it can tell
          if (m === "getInstallerPackageName") return "com.android.vending";
          return r;
        };
      }
    };
    ["getPackageInfo", "getApplicationInfo", "getInstallerPackageName", "getInstallSourceInfo", "getApplicationEnabledSetting", "resolveService", "queryIntentServices"].forEach(watch);
  });
}

// The emulator is rooted (that's how Frida and the certificate get in), and
// some apps refuse to run on a rooted phone. Hide the usual signs, in Java and
// in native code, and log every probe as a "root probe" app check.
const ROOT_PATH = /(\/su$|\/su\/|\/sbin\/.magisk|magisk|busybox|superuser|supersu|daemonsu|xposed|frida-server|re\.frida\.server)/i;
const ROOT_PKGS = ["com.topjohnwu.magisk", "eu.chainfire.supersu", "com.noshufou.android.su", "com.noshufou.android.su.elite",
  "com.koushikdutta.superuser", "com.thirdparty.superuser", "com.yellowes.su", "com.kingroot.kinguser", "com.kingo.root",
  "com.smedialink.oneclickroot", "com.zhiqupk.root.global", "com.alephzain.framaroot", "de.robv.android.xposed.installer",
  "com.saurik.substrate", "org.lsposed.manager", "io.github.vvb2060.magisk"];
const ROOT_PROPS = { "ro.debuggable": "0", "ro.secure": "1", "ro.build.tags": "release-keys", "ro.build.type": "user",
  "service.adb.root": "0", "ro.boot.verifiedbootstate": "green", "ro.boot.flash.locked": "1", "ro.boot.veritymode": "enforcing" };
const seenProbe = {};
function rootProbe(kind, target) {
  const k = kind + " " + target;
  if (seenProbe[k]) return;
  seenProbe[k] = true;
  emit({ type: "appcheck", what: "root probe", arg: k, result: "hidden" });
}
const isSuCommand = (cmd) => /(^|[\s\/;|&])(su|magisk|busybox)(\s|$)|which\s+su|\bmount\b.*\bsystem\b/.test(cmd);

function hideRootJava() {
  tryHook("Build.TAGS", () => {
    const B = Java.use("android.os.Build");
    if (String(B.TAGS.value) !== "release-keys") B.TAGS.value = "release-keys";
    if (String(B.TYPE.value) !== "user") B.TYPE.value = "user";
  });
  tryHook("File (root files)", () => {
    const F = Java.use("java.io.File");
    for (const m of ["exists", "canExecute", "canRead", "isFile", "isDirectory"]) {
      const o = F[m].overload();
      o.implementation = function () {
        const p = String(this.getAbsolutePath());
        if (ROOT_PATH.test(p)) { rootProbe("file", p); return false; }
        return o.call(this);
      };
    }
  });
  tryHook("Runtime.exec (su)", () => {
    const R = Java.use("java.lang.Runtime");
    const IOE = Java.use("java.io.IOException");
    for (const o of R.exec.overloads) {
      o.implementation = function () {
        const c = arguments[0];
        const cmd = typeof c === "string" ? c : c && c.length !== undefined ? Array.from(c).join(" ") : String(c);
        if (isSuCommand(cmd)) { rootProbe("command", cmd); throw IOE.$new("Cannot run program: not found"); }
        return o.apply(this, arguments);
      };
    }
  });
  tryHook("ProcessBuilder.start (su)", () => {
    const PB = Java.use("java.lang.ProcessBuilder");
    const IOE = Java.use("java.io.IOException");
    PB.start.implementation = function () {
      const cmd = String(this.command().toString()).replace(/[\[\],]/g, " ");
      if (isSuCommand(cmd)) { rootProbe("command", cmd.trim()); throw IOE.$new("Cannot run program: not found"); }
      return this.start();
    };
  });
  tryHook("SystemProperties.get (root props)", () => {
    const SP = Java.use("android.os.SystemProperties");
    for (const o of SP.get.overloads) {
      o.implementation = function () {
        const k = String(arguments[0]);
        if (Object.prototype.hasOwnProperty.call(ROOT_PROPS, k)) { rootProbe("property", k); return ROOT_PROPS[k]; }
        return o.apply(this, arguments);
      };
    }
  });
}

// Native code (C/C++ libraries in the app) checks the same files and
// properties through libc.
function hideRootNative() {
  let libc;
  try { libc = Process.getModuleByName("libc.so"); } catch (e) {
    emit({ type: "hook", ok: false, name: "libc (root files)", error: String(e) });
    return;
  }
  const pathFns = { access: 0, fopen: 0, stat: 0, lstat: 0, faccessat: 1, fstatat: 1, newfstatat: 1 };
  for (const [fn, idx] of Object.entries(pathFns)) {
    const addr = libc.findExportByName(fn);
    if (!addr) continue;
    tryHook("libc." + fn + " (root files)", () => {
      Interceptor.attach(addr, {
        onEnter(args) {
          const ptrArg = args[idx];
          if (ptrArg.isNull()) return;
          let p;
          try { p = ptrArg.readCString(); } catch (_) { return; }
          if (p && ROOT_PATH.test(p)) {
            rootProbe("file", p);
            this.fake = Memory.allocUtf8String("/nonexistent/koriot");
            args[idx] = this.fake;
          }
        },
      });
    });
  }
  const getprop = libc.findExportByName("__system_property_get");
  if (getprop) {
    tryHook("libc.__system_property_get (root props)", () => {
      Interceptor.attach(getprop, {
        onEnter(args) {
          this.key = args[0].readCString();
          this.out = args[1];
        },
        onLeave(ret) {
          if (this.key && Object.prototype.hasOwnProperty.call(ROOT_PROPS, this.key)) {
            rootProbe("property", this.key);
            this.out.writeUtf8String(ROOT_PROPS[this.key]);
            ret.replace(ROOT_PROPS[this.key].length);
          }
        },
      });
    });
  }
}

hideRootNative();

Java.perform(() => {
  unpin();
  crypto();
  hideRootJava();
  noLicenceExit();
  netErrors();
  preferIPv4();
  appChecks();
  whenAppLoaded("app checks", (f) => {
    emit({ type: "appcheck", what: "app class loader ready" });
    gms(f);
    pairip(f);
    thingPinner(f);
  });
  emit({ type: "ready" });
});
