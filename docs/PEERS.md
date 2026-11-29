# Peers: family phones, shared devices and passwordless sign-in

Status: **design** (nothing here is built yet). Builds on [ARCHITECTURE.md](ARCHITECTURE.md): the leader hub, the free MQTT broker, `_koriot._tcp` pairing and the owner/member/guest roles.

## What this is for

- Family members run KorIoT on their own Android phones and see **only the devices the master shares with them**, with the actions the master allows.
- Some devices live **at other places** (a relative's house, another rental property), reachable only from a phone or small hub there. That phone controls them locally and **publishes their state**, and the master's hub reads it.
- The master **edits the config of devices that aren't on his network** (rename, rules, keys, who may use them) and the change reaches the phone that hosts them.
- Everyone signs in **without a password**: a fingerprint on their own phone. A phone can also sign in the PC or another screen over Wi-Fi.
- The app greets each person by name ("Hola, Jose", "Hola, Ana").

Not goals: replacing the vendor apps for pairing devices to Wi-Fi; a public cloud service; letting partners manage other partners.

## Terms

| Term | Meaning |
|---|---|
| **Home** | One KorIoT installation: one owner, one set of users, any number of sites. |
| **Site** | A place with its own network: Casa, CasaYo, a relative's house. |
| **Peer** | Any KorIoT install with its own key: a phone, the PC, the Pi. |
| **Host** | The peer that can reach a device on a local route (LAN or Bluetooth) and executes its commands. Every device has exactly one host, plus optional standby hosts. |
| **Master** | The owner. Holds the home's root key, the only one that can change config and grants. |
| **Partner** | Any other user (role `member` or `guest`). Can use what they're granted; can host devices if the master makes their phone a host. |
| **Grant** | A signed permission: user + devices or rooms + allowed actions + optional hours + expiry. |
| **Relay** | The MQTT broker on the free VM. Untrusted: it carries sealed messages and never sees keys, state or commands in clear. |

## Picture

```mermaid
flowchart LR
  subgraph Casa["Site: Casa (master's network)"]
    PI["Pi hub — leader<br/>host of Casa devices<br/>aggregates all state"]
    MP["Master phone<br/>root key (Keystore, fingerprint)"]
    PC["PC — follower, dashboards"]
    D1["POWR3, VTA+ outlets, OZOM bulb"]
    PI <-->|"LAN routes"| D1
    MP <-->|"LAN: mDNS + mTLS"| PI
    PC <-->|"LAN"| PI
  end
  subgraph CasaYo["Site: CasaYo"]
    HP["Old Android phone, always plugged in<br/>host of CasaYo devices"]
    D2["Outlets, AC IR"]
    HP <-->|"LAN routes"| D2
  end
  subgraph Away["Anywhere"]
    FP["Partner phone<br/>(granted: 2 devices)"]
  end
  RELAY[("MQTT relay — free VM<br/>sees only sealed envelopes")]
  PI <-->|"sealed envelopes"| RELAY
  HP <-->|"sealed envelopes"| RELAY
  FP <-->|"sealed envelopes"| RELAY
  MP <-.->|"away from home"| RELAY
  FP -.->|"same Wi-Fi: direct"| HP
```

It is peer-to-peer in **trust** and on the **LAN**: no server holds authority or data, every peer checks signatures itself, and peers on the same network talk directly. Across the internet they meet on the relay, because phones on mobile data in Colombia sit behind carrier NAT (CGNAT) and can't accept incoming connections. Direct internet links (UDP hole punching) can come later as an optimisation; the relay always works.

## 1. Identity

Every peer creates its own keys on first run; they never leave it.

| Key | Where | Used for |
|---|---|---|
| **Peer signing key** (ECDSA P-256) | Android Keystore (StrongBox when available, else TEE). On the PC/Pi: a 0600 file, optionally DPAPI on Windows | Signing envelopes, proving "this is phone X" |
| **Peer agreement key** (ECDH P-256) | Same | Receiving sealed messages (config slices, site keys) |
| **User key** (ECDSA P-256) | Keystore, **requires fingerprint for every use** (`setUserAuthenticationRequired`, `BIOMETRIC_STRONG`) | Signing in, approving sensitive actions |
| **Home root key** (ECDSA P-256) | Master phone's Keystore, fingerprint-bound, plus a **paper recovery code** (see §2.5) | Signing config, grants, membership |

P-256 is chosen because Android Keystore supports it for both signing and key agreement on every Android version KorIoT targets, and Go's standard library has it (`crypto/ecdsa`, `crypto/ecdh`), so no extra dependencies.

**Peer ID** = first 16 bytes of SHA-256 of the signing public key, base32: `kp-7f3k…`. Short, self-certifying, can't be forged.

### Membership certificate

The master signs one small certificate per user and per phone:

```json
{
  "typ": "member", "home": "h-casa", "user": "u-ana", "name": "Ana",
  "role": "member", "peer": "kp-7f3k2…", "peer_key": "<P-256 public>", "user_key": "<P-256 public>",
  "host": false, "issued": 1796000000, "expires": 1827536000, "serial": 14,
  "sig": "<ES256 by the home root key>"
}
```

Any peer can verify any other peer offline with only the home's root public key, which every member receives when they join. The `name` is what the app greets them with.

## 2. Signing in without passwords

### 2.1 Why the fingerprint itself never travels

Android does not give apps fingerprint data. The sensor's templates stay inside the phone's secure hardware, and `BiometricPrompt` only answers "the enrolled person touched the sensor". This is the right design, not a limitation to work around: a password that leaks can be changed, a fingerprint can't. So KorIoT never sends a fingerprint anywhere. What the fingerprint does is **unlock the user key** in the secure hardware for one signature. What crosses Wi-Fi is that signature, which proves "Ana's phone, with Ana's finger, approved this one request", is useless to replay, and is worthless to someone who steals it. This is the same idea as passkeys.

### 2.2 Joining (once per phone)

1. The master opens **People › Invite**, types the person's name and picks a role and grants. The app shows a QR code: `koriot://join?home=h-casa&inv=<one-time 128-bit token>&root=<root key fingerprint>&addr=<LAN or relay>&exp=<10 min>`.
2. The partner scans it with KorIoT. Their phone creates its keys and sends a join request (name, public keys) sealed to the master, over the LAN or the relay.
3. The master's phone shows "Ana's phone (kp-7f3k) wants to join — fingerprint to approve". The master touches the sensor. The root key signs the membership certificate and the first grants.
4. The partner's phone receives its certificate, the home root public key and its config slice, and greets them by name.

Away from each other, the invite can be sent as a link over WhatsApp. It's still one-time and expires, and the master still approves the actual phone with a fingerprint, so a forwarded link alone gets nobody in.

### 2.3 Opening the app

The app opens to cached state with no prompt. A fingerprint is asked only when the user key is needed:
- the first command after the app was in the background for more than 15 minutes (a setting: always / 15 min / never for guests),
- every **sensitive action**: unlocking doors, changing config, approving a new member.

### 2.4 Signing in another screen with the phone (over Wi-Fi)

For the PC, a tablet on the wall, or a family member's second device:

1. The screen shows "Sign in with your phone", a QR code and its short peer ID. At the same time it advertises `_koriot-login._tcp` on the LAN.
2. The phone either scans the QR or sees the advertisement and shows "Sign in KorIoT on DESKTOP-94O as Jose?".
3. The user touches the fingerprint sensor. The phone signs `{challenge from the screen, screen's peer ID, user ID, time}` with the user key and sends it to the screen directly over mTLS on the LAN, or through the relay if they're apart.
4. The screen checks the signature against the user's certificate and opens a **session** for that user: an 8-hour token tied to the screen's own peer key, carrying the user's grants. "Hola, Jose".

Sessions are listed under **People › Sessions** and can be ended from the phone. Ending one, or revoking the user, makes every peer reject its token.

### 2.5 Recovery

The master phone holds the root key, so losing it must not lose the home.
- **Recovery code**: at setup the root key is wrapped with a key derived from a 24-word code (scrypt), and the wrapped copy is stored on the Pi and the PC. The 24 words are printed once and kept on paper. Recovery = install KorIoT on a new phone, enter the words, fingerprint-bind the root key again, and automatically revoke the lost phone's certificate.
- Optional **second owner device** (the PC): holds its own root-key share. Changing the root key needs both, or the recovery code.

## 3. Access: grants

```json
{
  "typ": "grant", "home": "h-casa", "id": "g-31", "user": "u-ana",
  "devices": ["d-ac-cuarto-b"], "rooms": ["Cuarto B"],
  "allow": ["switch.*", "climate.set", "energy.read"],
  "hours": {"days": [0,1,2,3,4,5,6], "from": "06:00", "to": "23:30"},
  "limits": {"max_on_min": 240},
  "expires": 1796604800, "serial": 31, "sig": "<ES256 by the home root key>"
}
```

- The **host enforces** every command: valid membership, a grant that covers the device and action at this hour, not revoked, not expired. A partner's own app also filters what it shows, but that's only presentation.
- **Partners never get vendor keys** (Tuya localKey, eWeLink devicekey) for devices they don't host. Their commands go to the host. A revoked partner therefore loses control immediately, rather than keeping a key that works forever on the LAN.
- **Short lives**: grants expire after 7 days and the master's hub renews them silently while they still stand. A partner offline for a long time with a revoked but cached grant loses access at expiry even if they never hear about the revocation.
- **Revocation list**: master-signed, versioned, small, retained on the relay and pushed on the LAN. Every peer checks it before accepting a command or session.
- Roles map to defaults: `member` = devices and rooms granted, scenes, energy; `guest` = switch only; `tenant` = one room, energy for that room (a natural fit for the pensions).

## 4. Config across sites

The config stays one versioned document (`core/store`), now **signed by the root key**. The master is the single writer, which removes merge conflicts. Partners can *propose* (a rename, a new rule); the master approves with a fingerprint.

### How the master edits a device at another site

1. The master edits "CasaYo AC" on his phone or the PC.
2. His app builds a **config patch**: base version, operations (JSON Patch), new version. It signs the patch with the root key (one fingerprint per batch of edits).
3. The patch goes to the Pi leader, which stores it, and to the device's **host** (the CasaYo phone), sealed to that host: directly if on the same LAN, otherwise via the relay. The relay keeps it as a retained message, so a host that was offline gets it when it comes back.
4. The host checks the signature and the base version, applies the patch, starts using the new settings (for example a new devicekey after a re-pair), and answers `ack {version}`. The master's app shows "Applied at CasaYo" or "Waiting for CasaYo (offline since 10:42)".

### Slices

No peer receives the whole config unless it's the master's own peer or the leader hub:
- A **host** gets the devices it hosts, with their vendor keys, plus the grants and memberships needed to check commands for them.
- A **partner** gets the names, rooms and capabilities of the devices they're granted, and no keys.

Each slice is sealed to the receiving peer's agreement key (ECDH P-256 → HKDF-SHA256 → AES-256-GCM), so a lost partner phone exposes nothing it shouldn't have had anyway.

## 5. Publishing state (lightweight)

A host publishes only **changes**, plus one retained snapshot so a newcomer is up to date instantly.

### Topics (extends the existing scheme)

```
koriot/<home>/site/<siteId>/peer/<peerId>/hello      retained: online, version, battery, LWT "offline"
koriot/<home>/dev/<deviceId>/state                    retained: sealed snapshot (full capability state)
koriot/<home>/dev/<deviceId>/delta                    sealed change: only the fields that changed
koriot/<home>/dev/<deviceId>/cmd                      sealed command (to the host)
koriot/<home>/dev/<deviceId>/ack                      sealed result (to the sender)
koriot/<home>/dev/<deviceId>/energy                   sealed batch: hourly kWh, minute summaries
koriot/<home>/cfg/<peerId>                            retained: sealed config slice / patch for that peer
koriot/<home>/revocations                             retained: signed revocation list
```

Topic names carry IDs only. Device names, state and commands are inside the sealed payload.

### Envelope

Every message, on the LAN or through the relay, uses one envelope:

```json
{"v":1,"t":"delta","from":"kp-7f3k…","to":"*","seq":48213,"ts":1796001234,
 "kid":"site-casayo-4","body":"<AES-256-GCM sealed, base64>","sig":"<ES256 by the sender's peer key>"}
```

- `seq` per sender is strictly increasing, so receivers drop replays and duplicates.
- State and deltas are sealed with the **site key** `kid`, a symmetric key shared with the members allowed to see that site. It's distributed sealed to each member's agreement key and rotated when someone loses access. Commands and acks are sealed to the specific recipient.
- A typical delta (`{"power_meter":{"watts":1048.2}}`) is about 300 bytes on the wire. A switch change is under 250 bytes.

### Rates

| What | When |
|---|---|
| Switch, mode, online/offline | immediately |
| Power readings | at most every 30 s, and only if they changed by 2% or more (the hub keeps the minute-resolution data locally) |
| Energy | one batch per hour (the POWR3 hourly kWh fits: 24 numbers per day) |
| Hello / heartbeat | every 5 min plus MQTT last-will for instant "offline" |

At these rates a busy site sends well under 1 MB a day, which is nothing for the free VM or for a phone's data plan.

### The master's hub reads it all

The Pi leader subscribes to `koriot/<home>/#`, opens what it holds keys for, merges remote devices into its own device list (marked with the site and its host), records their history, and runs automations across sites ("if CasaYo's power passes 3 kW, notify Jose"). The PC and the master phone read from the leader as today.

## 6. Transport

| Case | How |
|---|---|
| Same Wi-Fi | mDNS `_koriot._tcp` (TXT: peer ID, home ID), then HTTPS/WebSocket with **mutual TLS 1.3**. Each peer presents a self-signed certificate for its own peer key; each side checks the other's key against its membership certificate. No certificate authority, no passwords. |
| Different networks | MQTT 5 over TLS to the relay (the private CA from `cloud/broker/make-ca.sh`), QoS 1. Broker accounts are per peer, with topic ACLs limited to `koriot/<home>/#`. The broker is still treated as untrusted: payloads are sealed and signed end to end. |
| Later, optional | Direct UDP between peers via hole punching, with the relay as fallback, when real traffic shows the relay's latency matters. |

Latency target: a command from a partner phone away from home to a device at another site should take under 1 s through the relay.

## 7. Phones as hosts

A phone can host a site's devices, but Android limits background work:
- A **host phone** runs a foreground service with a persistent notification ("KorIoT is hosting 4 devices at CasaYo"), is excluded from battery optimisation, and should be plugged in. An old Android phone on a charger is the cheap host for a remote site.
- Better hosts, when available: the Pi (the same `korhub` binary), or an ESP32 node relaying TCP to a host elsewhere (as in ARCHITECTURE.md).
- **Partner phones** that only control devices keep no background connection. They connect when the app is open, and alerts use the relay with a low-frequency check (every 15 min via WorkManager) or the hub's notification channel. KorIoT doesn't use Firebase push, so it doesn't depend on Google.
- A **standby host** (another phone at the same site) takes over if the primary's heartbeat is missing for 2 minutes, using the same failover rule as the leader hub.

## 8. Threats and what stops them

| Threat | Defence |
|---|---|
| Someone reads the relay | Payloads are sealed; topics hold only random IDs. |
| Someone takes over the relay | They can drop or delay messages but not forge them (signatures) or replay them (`seq`, expiry). Peers on the same LAN keep working without it. |
| A partner phone is lost | It holds no vendor keys for devices it doesn't host. The master revokes it (one fingerprint) and its site keys rotate. Without the owner's fingerprint, the user key in the Keystore can't sign. |
| A host phone is lost | Revoke it, and **re-pair its devices** (new vendor keys) because it held them. The app lists exactly which devices need re-pairing. |
| A partner tries actions they weren't granted | The host checks the grant; the partner's app can't override it. |
| An invite link is forwarded | It's one-time, expires in 10 minutes, and the master still approves the specific phone with a fingerprint. |
| The master phone is lost | Recovery code (§2.5); the lost phone is revoked automatically on recovery. |
| Clock tricks | Grant expiry uses the host's clock, checked against the relay's time and the last seen `ts`; a host far out of sync refuses grant-limited actions until it resyncs. |

## 9. What changes in the code

| Where | Change |
|---|---|
| `core/identity` (new) | Peer keys, certificates, signatures, sealing (ECDH P-256 + HKDF + AES-GCM), envelope encode/verify, revocation list. Standard library only. |
| `core/grants` (new) | Grant model and the check `Allowed(member, grant set, device, action, time)`. Shared by every host. |
| `core/store` | Signed config, patches with base version, slices per peer, site IDs on devices, a `host` field per device. |
| `core/peer` (new) | LAN discovery and mTLS links; the relay client (MQTT 5); topic routing; per-sender `seq`; config ack tracking; the merging of remote devices into the hub. |
| `core/hub` | Remote devices as first-class devices (route `peer`), commands forwarded to the host, history from energy batches. |
| `core/api` | People: invite, approve, sessions, grants, revoke. "Sign in with phone" challenge endpoint. |
| `android/` | Keystore keys and `BiometricPrompt`; foreground host service; QR join and login; greeting by name; the grants editor (master only). |
| `desktop/` | "Sign in with your phone" screen; People section; site view. |
| `cloud/broker` | Per-peer broker accounts and topic ACLs. |

## 10. Order of work

1. **Identity and envelopes** (`core/identity`) with tests, plus `core/grants`.
2. **LAN peers**: two hubs on the same Wi-Fi, mTLS, membership, a partner controlling one granted device through the host.
3. **Android sign-in**: Keystore keys, fingerprint, join by QR, greeting, "sign in the PC with your phone".
4. **Relay**: sealed state, deltas and commands through the broker; remote devices appear in the master's hub.
5. **Remote config**: signed patches, slices, acks, re-pair flow.
6. **Phone hosts**: foreground service, standby host, failover.
7. **Recovery** and revocation polish; the sessions list.

## Open questions

- **Remote sites:** which ones will have a host, and will it be a phone, a Pi, or an ESP32 node?
- **Partners:** who are they, and do any need to control devices at a site where they aren't (for example a tenant's AC while they're out)?
- **Guest access** without installing the app, through a temporary web link served by the host, valid for some hours: wanted or not?
