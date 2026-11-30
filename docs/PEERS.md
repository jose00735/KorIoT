# Peers: hubs, family phones, shared devices and passwordless sign-in

Status: **being built**. Done in 0.11.0: `core/identity` (keys, certificates, envelopes, sealing), `core/grants` (grants, quotas, ledger, budgets), `core/lease` (the leadership rule), `core/actlog` (orders, results, hash-chained log, outbox) and the Android app 0.1 (Keystore keys, the core running on the phone; see [android/README.md](../android/README.md)). 0.12.0 adds the PC offering its hub to phones (Hubs › Let Phones Connect) and automatic stand-in: a paired phone works through the PC, takes over after 90 s without it, and hands back once the PC has answered for 2 minutes (`homeapp/share.go`, using `core/lease`). 0.13.0 (Android 0.3.0) adds the **message bus** (`core/bus`: an MQTT 3.1.1 broker on the active hub, per-person topic rights, relays bridged with every payload sealed with the home key), **People** (`core/people` and the People tab: invites by QR code, roles, permissions per device with hours, daily or weekly time limits enforced with the device's own countdown, ending sessions, the activity log), **joining by QR** (`koriot://join`, opened by the camera, the in-app scanner or a pasted link), and relay settings under Hubs. The fingerprint is no longer asked to open the app: on the phone it guards the People screen, invites, role changes and permissions. 0.15.0 (Android 0.5.0) adds the Setup Assistant and the three profiles below. 0.16.0 (Android 0.6.0) adds phones that reach devices for the hub (below) and the relay guide. 0.20.0 (Android 0.10.0): verbose diagnostics, family phones locked as members, and phone hubs copying app keys from the PC (below). 0.19.0 (Android 0.9.0): devices and hubs remember the Wi-Fi they were seen on, and phones away from a device's Wi-Fi ask before sending through the hub (below). 0.18.0 (Android 0.8.0): direct control on the device's Wi-Fi and per-person relay modes with the owner's approvals (below). 0.17.0 (Android 0.7.0): a relay login per family phone, made and deleted by the hub through the relay's API (below). 0.16.1 (Android 0.6.1): permissions reach family phones at once (the hub sends a `people` event when someone joins, leaves or gets new permissions; open streams check the person's current permissions on every event; the app reloads when it comes back to the screen). Next: phones using the bus (and relays) directly when away from home, then signed config patches. The Pi stays an option: its setup and firmware remain under Hubs, and which machine holds the main role stays the owner's choice. Builds on [ARCHITECTURE.md](ARCHITECTURE.md): the core, the plugins, `_koriot._tcp` pairing and the MQTT topic scheme.

## Profiles and the first start

The Setup Assistant (the Mac's first-start look) decides once what the app is for; `setup.json` keeps it.

| Profile | Where | What it shows |
|---|---|---|
| **PC hub** | the Windows app | Everything: devices, energy, automations, People, Hubs, the consoles and the Lab. Opens the log captures family phones send (Home › Open a Family Log Capture…). |
| **Phone or Pi hub** | the Android app running the home (or the Pi) | Everything but the Lab. |
| **Family member, tenant, guest** | the Android app joined with an invite | Spanish by default. Only the devices the hub shares; automations read only; no Lab, no consoles, no Hubs or People, no adding devices or app accounts. The Action menu has Scan the Network (this phone's Wi-Fi, nothing gets added), Settings (name, language, leave the home) and Capture Logs. |

**Capture Logs** replaces the consoles for members: it records what the app asks the hub, what the hub answers, events and errors, then saves a `.korlog` file in Downloads **sealed to the hub's key** (ECDH P-256 + AES-GCM, `core/identity`). The hub's public key comes with the invite (`hub_key` in the join answer); only that hub opens the file.

## What this is for

- Family members run KorIoT on their own Android phones and see **only the devices the master shares with them**, with the actions the master allows.
- **Every order goes through MQTT**, even between phones on the same Wi-Fi, and every peer reads it. A phone with direct access then talks to the device itself on the device's network; otherwise the hub carries the order out. The main hub keeps the log: who, what, when, by which route, and the result.
- The master can **limit use over time**: a number of minutes per day or per week, per person or shared, enforced even when every hub is down.
- Some devices live **at other places** (a relative's house, another rental). A phone or small hub there controls them locally and publishes their state; the main hub reads it.
- The master **edits the config of devices that aren't on his network**, and the change reaches the peers that use them.
- **Hubs have categories.** Today the PC is the main hub and the master's phone takes over when the PC is off. The role can be handed over, and later the Raspberry Pi becomes the main hub.
- Everyone signs in **without a password**, with the fingerprint on their own phone. A phone can also sign in the PC or the Pi's web page over Wi-Fi. The app greets each person by name ("Hola, Jose").
- **One look everywhere**: the Pi's web interface and the Android app use the same Mavericks skin as the desktop app.

Not goals: replacing the vendor apps for pairing devices to Wi-Fi; a paid cloud service; letting partners manage other partners.

## Terms

| Term | Meaning |
|---|---|
| **Home** | One KorIoT installation: one master, its users, any number of sites. |
| **Site** | A place with its own network: Casa, CasaYo, a relative's house. |
| **Peer** | Any KorIoT install with its own keys: a phone, the PC, the Pi, a wall tablet. |
| **Hub** | A peer that can lead: runs automations, keeps the log and history, answers the others. |
| **Active hub** | The one hub leading right now. Exactly one per home at a time. |
| **Master** | The owner. Holds the home's root key; the only one who can change config, people and grants. |
| **Partner** | Any other user (role `member`, `guest` or `tenant`). Uses what they're granted. |
| **Grant** | A signed permission: user + devices or rooms + allowed actions + optional hours + expiry + whether they may go direct. |
| **Bus** | MQTT: the local broker inside the active hub at home, bridged to the cloud relays. Every order and result travels on it (§8). |
| **Relay** | A free MQTT broker on the internet (§7). Untrusted: it carries sealed, signed messages and never sees keys, state or commands in clear. |

## Picture

```mermaid
flowchart LR
  subgraph Casa["Site: Casa"]
    PC["PC — main hub (active)<br/>log, automations, history"]
    MP["Master phone — standby hub<br/>root key (fingerprint)"]
    PI["Raspberry Pi — future main hub<br/>web UI, same skin"]
    D1["POWR3, VTA+ outlets, OZOM bulb"]
    MP -->|"passive: through the active hub"| PC
    PC <-->|"LAN routes"| D1
    PI -.->|"later: takes the main role"| PC
  end
  subgraph CasaYo["Site: CasaYo"]
    FP["Partner phone (direct grant)"]
    D2["Outlets, AC"]
    FP -->|"direct: LAN route"| D2
  end
  LB[("Local broker<br/>inside the active hub")]
  RELAY[("Cloud relays: free MQTT brokers<br/>sealed envelopes only")]
  PC --- LB
  MP <-->|"orders, state, lease (at home)"| LB
  LB <-->|"bridge: koriot/home/#"| RELAY
  FP <-->|"orders and results"| RELAY
  MP <-.->|"away from home"| RELAY
```

It is peer-to-peer in **trust** and on the **LAN**: no server holds authority or data, every peer checks signatures itself, and peers on the same network talk directly. Across the internet they meet on the relay, because phones on mobile data in Colombia sit behind carrier NAT (CGNAT) and can't accept incoming connections.

## Phones that reach devices for the hub (hosted devices)

A family member's or tenant's phone near devices (in their room, in another house) reports what it sees and carries out the owner's orders for them. Done in 0.16.0 (`core/bus/hosted.go`, `core/bus/agent.go`, `homeapp/host.go`):

- **Nearby reports:** every phone working through a hub publishes, every 5 minutes and on each reconnection, the Tuya devices on its Wi-Fi and its paired Bluetooth devices (with the plugin that drives each). The owner sees them in Scan the Network (“Near Ana's phone”) and in Add Device.
- **Hosting:** a device's config can name a `host` phone. The hub then reaches it through the driver `hosted`: raw writes go to the phone over the bus, the phone runs the device's own driver (Tuya, the Samsung speaker over Bluetooth, …) and sends the raw state back. For the hub it is just another device: grants, time limits, automations and the activity log work the same.
- **Topics** under `koriot/<home>/host/<phone>/`: `config` (retained, the devices with their keys), `nearby` (retained), `alive` (every minute), `dev/<id>/write`, `dev/<id>/done`, `dev/<id>/raw`, `dev/<id>/online` (retained). Every payload is sealed with that phone's own **host key** (AES-256-GCM), made by the hub and given to the phone over the home network (`GET /hosting`); on the home bus a family phone may only use its own host topics. Through the relays the same sealed payloads pass as they are, so a relay never sees device keys or orders.
- **At home** the phone uses the hub's bus directly; **away** (or in another house) it uses the relays, with the relay login it got from the hub. The hub marks a phone's devices offline after 3 minutes without hearing from it.
- Joining with an invite still needs the hub's Wi-Fi once (the invite turns on Let Phones Connect by itself).
- **Relay logins (0.17.0):** the hub's relay login never leaves the hub (the owner's own phones excepted). With the relay's API key (EMQX: Deployment API Key, App ID + secret; Hubs › Relays › API Key… or the relay guide), the hub makes one login per family phone (`koriot-<phone id>`) whose rules allow only `koriot/<home>/host/<phone id>/#` and deny everything else, and hands that login out in `GET /hosting`. Removing the person or ending the phone's sessions deletes the login and its rules on the relay (`HubBus.Reconcile`, also run at start). The first time a key works, the hub gives its own login a new random password, so the login family phones received before 0.17 stops working. A relay without an API key is not given to family phones at all. Phones ask the hub for their hosting again every 5 minutes and reconnect when the relays, logins, port or key changed (`core/bus/relayapi.go`, `core/bus/relaylogins.go`).

## Direct control and relay modes (0.18.0)

Each person's Permissions sheet decides two things:

- **On the device's Wi-Fi (direct):** with *direct* ticked, the hub sends that person's phones the devices they may control themselves, with their local keys, allowed actions and hours (`koriot/<home>/host/<phone>/direct`, retained, sealed with the phone's host key, valid 24 h). It sends them every 10 minutes, on every change of people or devices, and when a relay (re)connects. The whole home gets the list of who may act directly on what, without keys (`koriot/<home>/direct`, retained; sealed with the home key on the relays). A phone tries its direct devices first: it connects with the device's own driver, reads the state, sends the order and disconnects (`bus.RunDirect`), then reports the order and result to the hub (`host/<phone>/direct/done`), which checks the permission and adds it to the activity log as `exec: self`, route `direct-lan`. Reports made while the hub is away wait in the phone's outbox. If the device doesn't answer within 2.5 s (the phone isn't on its network), the order goes to the hub, and the phone doesn't try that device directly again for a minute. Devices with a time limit always go through the hub. Unticking *direct* (or removing the person) sends an empty list at once; an unreachable phone drops its list after 24 h. Keys already on a phone still work on the device until it is re-paired.
- **Where each device is (0.19.0):** the hub notes the Wi-Fi (name and access point, plus subnet) on which each device was reached: its own network for the devices it reaches itself, a phone's network for the devices that phone found (nearby reports) or controlled directly. Up to six networks per device are kept (mesh nodes count separately) in `networks.json`; they come with each device (`networks`) and in each phone's direct list. The hub also knows its own network (`/hub` → `net`). Windows reads it with `netsh wlan show interfaces` (Windows 11 shows the name only with location services on), Linux with `iwgetid`, Android through the app's bridge (`<token> wifi`; the name and access point need the location permission). Before trying a direct device a phone compares its Wi-Fi with those networks (`wifinet.Place`): same access point or same Wi-Fi name → it tries; mobile data, or a named Wi-Fi that isn't one of them, or an address outside its subnet → it doesn't try, and the app says at once *“AC isn't on this Wi-Fi: it was last seen on CasaYo-5G; this phone is on Oficina”* with **Send Through the Hub**, **Ask the Owner** or just OK, by the person's relay mode. A device that doesn't answer on a network where it should be gets the same question (not a silent relay). Bluetooth devices are always tried.
- **Through the hub or another phone (relay):** `allow` (default, and what grants made earlier mean), `ask` or `deny`. With `ask`, the hub holds the order and the owner's screens show *“Ana asks to turn on AC”* with Allow / Deny; the order runs on Allow and is dropped after 2 minutes without an answer (`people/approvals.go`, `GET /approvals`, `POST /approvals/{id}`, event `approval`). The person's phone sees *Waiting for the owner to allow it…* and then the answer. Since 0.19.1 a request shows on its own layer above any open sheet, in any section, with a *n requests waiting* badge in the status bar; the Windows app also shows a Windows notification (from its notification-area icon) and blinks its taskbar button; Android phones get a notification with **Allow** and **Deny** even with the app closed (the owner's phone, also when it works through the PC), and a family member's phone gets one with the answer. With `deny`, only direct control works.

## Diagnostics, member phones and app keys (0.20.0)

- **Verbose** (`core/verbose`): every KorIoT records three bounded streams (1,500 lines each): **Broker** (bus connections, logins, subscriptions, each message's topic and size, never its content), **Internal** (hosting, direct control and its Wi-Fi verdicts, permission checks, requests waiting for the owner) and **Hub link** (each request between a phone and its hub with status and timing, the live event stream and which requests it carried; on the hub, what each family phone asked). Recording can be turned off and on (`verbose.json`). The panel shows each stream live and downloads all three as a zip (`broker.log`, `process.log`, `hub.log`). On the PC it's in **Hubs › Diagnostics › Verbose**; on every phone, press **Volume up, down, up** within 2 seconds. A family member's zip is sealed to the hub (`.korlog`, kind `verbose/1`) and opens on the PC (Open a Family Log Capture…); Capture Logs also carries the three streams.
- **A family member's phone stays one:** joining a home as a member writes `member.lock`. The phone can't be set up as a hub, paired with a PC as the owner's phone, or switched to running a home; after leaving, the Setup Assistant only offers joining with an invite, and the offline notice no longer offers to take over. Clearing the app's data (Android: Settings › Apps › KorIoT › Storage) is the only way to start fresh.
- **App keys for phone hubs:** the Android app shows nothing about the Lab. To sign in to VTA+ or OZOM a phone running the home gets the app profile from a hub that has it (the hubs it's paired with as the owner's phone, the active one first): over the local network (`GET /appkeys/{vendor}`, owner only) or, when away, over the message bus on its own host topics (`host/<phone>/appkeys/req` → `res`, sealed with its host key; family phones are refused).

## 1. Hubs and roles

### Categories

| Category | Can lead? | Today | Later |
|---|---|---|---|
| `main` | yes, first choice | **PC** | **Raspberry Pi** |
| `standby` | yes, when no main is alive | **Master phone** | PC, master phone |
| `peer` | no | family phones | family phones |
| `display` | no, read-only | — | wall tablet, TV |
| `node` | no, radio only | — | ESP32 (BLE, IR, LAN relay) |

The category list and priorities live in the signed config, for example `hubs: [{peer: PC, category: main, priority: 100}, {peer: master phone, category: standby, priority: 50}]`. Changing them, including "make the Pi the main hub", is a config change the master signs with a fingerprint.

### Active and passive

- The **active hub** runs automations, keeps the activity log and energy history, renews grants, merges state from every site, and serves the UI to displays.
- A **passive hub** (the phone while the PC is on) keeps a replica of the config, the log and recent state, and **posts its orders with `exec: hub`**, so the active hub carries them out. It doesn't run automations, so nothing fires twice.
- **Peers** (family phones) are never hubs. They act directly on devices when their grant allows (§4) and report to the active hub.

### The lease

Leadership is a **lease**, a small signed record:

```json
{"t":"lease","holder":"kp-pc…","epoch":42,"expires":1796001330,"sig":"<holder's peer key>"}
```

- The active hub renews it every 30 s, valid for 90 s. It's sent on the LAN (mDNS and the open links) and kept as a retained message on the relay.
- A standby that sees no valid lease for 90 s on **both** the LAN and the relay takes over: it publishes `epoch + 1` and starts automations. Every log entry and forwarded command carries the epoch, and peers follow the highest epoch they've seen. A hub that wakes up holding an older epoch steps down at once. This "fencing" stops two hubs from leading at the same time.
- **Hand-back:** when a hub with higher priority comes back (the PC turns on), it first catches up: it pulls the log, the history and the state it missed from the current holder. Once it has been healthy for 2 minutes, it asks for the lease. The holder flushes its outbox and hands over with `epoch + 1`. The phone goes back to passive with no gap in the log.
- **Manual exchange:** the master can move the role at any time ("Make the phone the main hub for the weekend"). It's one signed message with a fingerprint, and the same hand-over runs.
- **Split brain:** if the PC and the phone lose both the LAN and the relay between them (home internet down while the phone is away), each may think it leads. When they reconnect, the logs merge by `(peer, seq)`, nothing is lost, and the higher epoch wins. Scheduled automations record "done by epoch N at T", so a schedule that already fired isn't repeated.

### The master is not the same as the main hub

**Authority** (people, grants, config) belongs to the master's root key on the master's phone. **Operation** belongs to the active hub. The master signs each hub a **hub certificate** that lets it sign routine things itself: grant renewals, log checkpoints and leases, but not new members or config changes. So the PC can run the home with the master's phone far away, and a stolen PC can't add people.

### Moving to the Raspberry Pi

For now the PC stays the main hub. The Pi's setup (Hubs › Set up a Raspberry Pi) and its `korhub` firmware stay in the app so the owner can choose later which machine takes the main role; nothing moves by itself.

1. Install `korhub` on the Pi from the desktop's Hubs section (as today). It joins as a `standby` peer and replicates config, log and history.
2. The master signs the change "Pi = `main` 100, PC = `standby` 60, phone = `standby` 50".
3. The Pi catches up and takes the lease through the normal hand-over. The PC becomes passive, for dashboards and the Lab.

## 2. Identity

Every peer creates its own keys on first run. They never leave it.

| Key | Where | Used for |
|---|---|---|
| **Peer signing key** (ECDSA P-256) | Android Keystore (StrongBox when available, else TEE). On the PC: a file protected with Windows DPAPI. On the Pi: a 0600 file | Signing envelopes, leases, activity records |
| **Peer agreement key** (ECDH P-256) | Same | Receiving sealed messages (config slices, site keys, device keys) |
| **User key** (ECDSA P-256) | Keystore, **needs the fingerprint for every use** (`setUserAuthenticationRequired`, `BIOMETRIC_STRONG`) | Signing in, approving sensitive actions |
| **Home root key** (ECDSA P-256) | Master phone's Keystore, fingerprint-bound, plus a **paper recovery code** (§3.5) | Signing config, grants, membership, hub certificates |

P-256 because Android Keystore supports it for both signing and key agreement on every Android version KorIoT targets, and Go's standard library has it (`crypto/ecdsa`, `crypto/ecdh`), so there are no extra dependencies.

**Peer ID** = first 16 bytes of SHA-256 of the signing public key, base32: `kp-7f3k…`. Short, self-certifying, can't be forged.

### Membership certificate

```json
{
  "typ": "member", "home": "h-casa", "user": "u-ana", "name": "Ana",
  "role": "member", "peer": "kp-7f3k2…", "peer_key": "<P-256 public>", "user_key": "<P-256 public>",
  "category": "peer", "issued": 1796000000, "expires": 1827536000, "serial": 14,
  "sig": "<ES256 by the home root key>"
}
```

Any peer can verify any other offline, with only the home's root public key. The `name` is what the app greets them with.

## 3. Signing in without passwords

### 3.1 Why the fingerprint itself never travels

Android does not give apps fingerprint data. The sensor's templates stay inside the phone's secure hardware, and `BiometricPrompt` only answers "the enrolled person touched the sensor". That is the right design: a leaked password can be changed, a leaked fingerprint can't. So the fingerprint **unlocks the user key** in the secure hardware for one signature. What crosses Wi-Fi is that signature: it proves "Ana's phone, with Ana's finger, approved this one request", can't be replayed, and is worthless to anyone who copies it. It's the same idea as passkeys.

### 3.2 Joining (once per phone)

1. The master opens **People › Invite**, types the person's name and picks a role and grants. The app shows a QR code: `koriot://join?home=h-casa&inv=<one-time 128-bit token>&root=<root key fingerprint>&addr=<LAN or relay>&exp=<10 min>`.
2. The partner scans it with KorIoT. Their phone creates its keys and sends a join request (name, public keys) sealed to the master, over the LAN or the relay.
3. The master's phone shows "Ana's phone (kp-7f3k) wants to join — fingerprint to approve". The root key signs the membership certificate and the first grants.
4. The partner's phone receives its certificate, the home root public key and its config slice, and greets them by name.

The invite can also go as a WhatsApp link. It's one-time and expires, and the master still approves the actual phone with a fingerprint, so a forwarded link alone gets nobody in.

### 3.3 Opening the app

The app opens straight to the home, with no fingerprint. The fingerprint is asked only where the owner manages people: opening **People**, inviting someone, changing a role, and saving permissions (one fingerprint covers five minutes of such changes). Later, the same prompt will guard unlocking doors.

### 3.4 Signing in the PC or the Pi's web page with the phone

1. The screen shows "Sign in with your phone", a QR code and its short ID, and advertises `_koriot-login._tcp` on the LAN.
2. The phone scans the QR or sees the advertisement and shows "Sign in KorIoT on koriot.local as Jose?".
3. A fingerprint touch makes the phone sign `{screen's challenge, screen ID, user ID, time}` with the user key and send it to the screen directly over the LAN (or through the relay).
4. The screen checks the signature against the user's certificate and opens an 8-hour **session** with that user's grants: "Hola, Jose".

Sessions are listed under **People › Sessions** and can be ended from the phone; revoking a user ends all of theirs.

### 3.5 Recovery

- **Recovery code**: at setup, the root key is wrapped with a key derived from a 24-word code (scrypt), and the wrapped copy is kept on every hub. The words are printed once and kept on paper. Recovery means: a new phone, the 24 words, the fingerprint. The lost phone is revoked automatically.
- Optional **second owner device**: the PC holds a share. Changing the root key then needs both, or the recovery code.

## 4. Who can do what: grants

```json
{
  "typ": "grant", "home": "h-casa", "id": "g-31", "user": "u-ana",
  "devices": ["d-ac-cuarto-b"], "rooms": ["Cuarto B"],
  "allow": ["switch.*", "climate.set", "energy.read"],
  "hours": {"days": [0,1,2,3,4,5,6], "from": "06:00", "to": "23:30"},
  "limits": {"max_on_min": 240},
  "quota": {"per": "day", "minutes": 180, "shared": false},
  "direct": true,
  "expires": 1796604800, "serial": 31, "sig": "<ES256 by the home root key>"
}
```

### Direct control (the default for family)

With `direct: true`, the partner's phone receives the device's local key (Tuya localKey, eWeLink devicekey), sealed to that phone. It then **talks to the device itself** on a local route, exactly like the vendor app, with no hub in the middle. This is the fastest way, and it works with every hub off.

What that means, plainly:
- **The phone's own app enforces the grant** (hours, actions, limits), because the device can't. A tampered app could ignore the hours. That's acceptable for family, not for tenants or guests.
- **Revoking a direct peer means re-pairing** the devices it had keys for, because a device key can't be taken back. The app lists exactly which devices and walks through it.
- Away from the device's network, a direct peer goes through the **active hub** or the device's host (via the relay), and the grant is enforced there.

### Through a hub (tenants, guests)

With `direct: false`, the phone never gets the device key. Its commands go to the active hub (or the site's host), which checks the grant before acting. Revocation takes effect immediately, with no re-pairing. This is the right setting for tenants and guests.

### Time limits (quotas)

A grant can limit how long something may be on, per day or per week:

```json
"quota": {"per": "day", "minutes": 180, "shared": false, "reset": "00:00", "warn": [10, 2], "ask_more": true}
```

- `per`: `day` or `week` (weeks start Monday, at `reset` local time).
- `shared: false`: each person has their own allowance. `shared: true`: one pool for everyone with a quota on that device (for example 6 hours of AC a day for a whole room, whoever turns it on).
- **The ledger:** the active hub counts usage from the order and result messages on the bus (§5) and the device's real on/off state. On-time is charged to whoever turned the device on; if it was turned on at the device or from the vendor app, it's charged to "unattributed" and doesn't spend anyone's allowance. The ledger is replicated to standby hubs, so a hand-over doesn't reset anyone's count.
- **Budget tokens:** before a phone turns on a device under quota, it needs a signed **budget** from the active hub: `{user, device, remaining_min, valid_until (5 min)}`. The phone posts the order with the budget attached. With no hub reachable there's no budget, so a quota'd device can't be turned on by that person. Use without a quota isn't affected.
- **The device switches itself off:** whoever carries out the order (the phone, or the hub) also writes the remaining minutes into the device's **own countdown** in the same command: the Tuya countdown data point, or an eWeLink delay timer. The device turns off on time even if every hub is down or the phone's app was tampered with. If the hub sees a quota'd device turn on without a countdown, it sets one itself.
- **Warnings and more time:** notices at 10 and 2 minutes left. With `ask_more`, the person can ask for extra time; the master approves with a fingerprint, which issues a one-off top-up for that day.
- **Visible to everyone:** the app shows each person their remaining time ("AC: 1 h 20 min left today"), and the master sees everyone's use on the device page.
- Quotas combine with `hours` and `limits.max_on_min`: all three must allow the action.

### Revoking and ending sessions

Two separate actions under **People**:

- **End sessions:** signs a person out of the PC, the Pi's web page or their phone, without changing what they're allowed to do. They sign in again with their fingerprint.
- **Revoke:** removes the person or one of their phones. It's published at once on the bus as a retained message. Every hub refuses their orders from that moment. Their phone, when online, ends its session, deletes its settings slice and any device keys, and shows "Your access was removed". If they had **direct** grants, the app lists the devices to re-pair, because a copied device key would still work until then. Without direct grants, nothing else is needed.

### Common rules

- **Short lives**: grants expire after 7 days and the active hub renews them silently while they still stand, so a revoked peer that stays offline still loses access at expiry.
- **Revocation list**: master-signed, versioned, small, retained on the relay and pushed on the LAN; every peer checks it.
- **Role defaults**: `member` = granted devices and rooms, scenes, energy, direct; `guest` = switch only, through a hub; `tenant` = one room and its energy, through a hub.

## 5. Orders and the activity log

Every order is a message on the bus (§8), even when the phone and the device are on the same Wi-Fi. Every hub and every peer with access to that device reads it.

**1. The order** is posted on `koriot/<home>/dev/<deviceId>/cmd`:

```json
{"t":"cmd","id":"kp-7f3k…/1093","peer":"kp-7f3k…","user":"u-ana","ts":1796001234,"epoch":42,
 "device":"d-ac-cuarto-b","cap":"switch","action":"set","params":{"on":true},
 "exec":"self","budget":"<signed budget, when the grant has a quota>","sig":"<ES256 by the peer key>"}
```

`exec` says who carries it out:
- `self`: the sender has a **direct** grant and is on the device's network. It posts the order, then talks to the device itself.
- `hub`: everyone else (away from home, tenants, guests). The active hub, or the site's host, checks the grant and carries it out.

**2. The result** is posted by whoever carried it out on `…/res`, with the same `id`:

```json
{"t":"res","id":"kp-7f3k…/1093","by":"kp-7f3k…","route":"direct-lan","result":"ok",
 "state_after":{"switch":{"on":true}},"countdown_min":120,"ts":1796001235,"sig":"<ES256>"}
```

The order and its result together are the activity record: who, what, when, how, and what happened.

- **Outbox**: a phone keeps its orders and results locally until the active hub confirms them. If the broker can't be reached at all, a direct phone may still act and sends its outbox later with the original timestamps. Quota'd devices are the exception, since they need a budget.
- **Hubs never carry out `exec: self` orders**, so nothing happens twice. If a `self` order gets no result within 10 s, the hub logs it as failed. It doesn't retry it.
- **The log**: the active hub appends records in arrival order, deduplicates by `(peer, seq)`, and chains them (each entry holds the hash of the previous one), so a removed or edited entry is detectable. Passive hubs replicate it. It's browsable by person, device and site, and exportable to CSV.
- **Changes nobody reported**: when a hub sees a device's state change (Tuya status push, eWeLink LAN announcement) with no matching record within 10 s, it logs "changed at the device or from the vendor app". That covers the physical button, the vendor app and automations inside the device.
- Commands sent through a hub are logged by the hub itself, with the requesting user.

## 6. Config across sites

The config stays one versioned document (`core/store`), now **signed by the root key**. The master is the single writer, so there are no merge conflicts. Partners can *propose* (a rename, a new rule); the master approves with a fingerprint.

**Editing a device that isn't on the master's network:**
1. The master edits "CasaYo AC" on his phone or the PC.
2. The app builds a **config patch** (base version, JSON Patch operations, new version) and signs it with the root key (one fingerprint per batch of edits).
3. The active hub stores it and publishes it **sealed to each affected peer**, on the LAN or as a retained message on the relay, so a peer that was offline gets it when it comes back.
4. Each peer checks the signature and the base version, applies the patch (for example a new devicekey after a re-pair), and answers `ack {version}`. The master sees "Applied on Ana's phone" or "Waiting for Ana's phone (offline since 10:42)".

**Slices:** only hubs receive the whole config. A peer gets what it's granted: names, rooms and capabilities, plus device keys only for its direct grants. Each slice is sealed to the receiving peer's agreement key (ECDH P-256 → HKDF-SHA256 → AES-256-GCM).

## 7. What goes through the cloud, and where it can be free

### What is published

"Everyone" means **members of the home**. Everything is sealed (AES-256-GCM with a site key, or with the recipient's key) and signed, and topic names hold only IDs. The relay sees sizes and timing, never content.

| Topic | Retained | What | Who can open it |
|---|---|---|---|
| `koriot/<home>/lease` | yes | who leads, epoch, expiry | every member |
| `koriot/<home>/peer/<peerId>/hello` | yes, last-will "offline" | online, app version, category, battery | every member |
| `koriot/<home>/dev/<deviceId>/state` | yes | full state snapshot | members granted that device |
| `koriot/<home>/dev/<deviceId>/delta` | no | only the fields that changed | members granted that device |
| `koriot/<home>/dev/<deviceId>/cmd` | no | every order, from any peer, at home or away | hubs and peers granted that device |
| `koriot/<home>/dev/<deviceId>/res` | no | the result of each order | hubs and peers granted that device |
| `koriot/<home>/user/<userId>/budget` | yes | remaining quota time and budget tokens | that user, hubs |
| `koriot/<home>/user/<userId>/session` | no | "end sessions" | that user's peers and screens |
| `koriot/<home>/dev/<deviceId>/energy` | no | hourly kWh batches | hubs |
| `koriot/<home>/cfg/<peerId>` | yes | that peer's config slice or patch | that peer |
| `koriot/<home>/revocations` | yes | the revocation list (signed, not sealed) | everyone |

Not published: history beyond the hourly energy batches (it stays on the hubs), vendor keys in clear, passwords.

**Rates:** orders and their results, and switch, mode or online changes, go out at once. Power readings go out at most every 30 s, and only if they changed by 2% or more. Energy goes out once an hour, and `hello` every 5 minutes. A typical delta is about 300 bytes, so a busy site stays well under 1 MB a day, around 30 MB a month.

### Where it can run for free

| Option | Free allowance | Fits? |
|---|---|---|
| **EMQX Serverless** (free, recommended) | 1 million session minutes, 1 GB and 1 million rule actions a month, about 23 clients online 24/7; no credit card. Over quota (with the spend limit at 0) the deployment stops until next month | Yes: the hub and the phones that host devices stay connected; other phones connect only while the app is open. |
| **Oracle Cloud Always Free VM** with Mosquitto (second relay) | Two always-free AMD VMs with 1/8 OCPU and 1 GB RAM each, plus some Arm capacity. Mosquitto idles at a few MB | Yes, with full control: retained messages kept forever, own accounts and topic ACLs, the private CA from `cloud/broker/make-ca.sh`. Downsides: some users report free-only tenancies disabled or terminated without warning, and Oracle cut the free Arm limits in 2026. Use the Micro VM and keep a backup of its setup. |
| **HiveMQ Cloud** | No free plan for new brokers any more: HiveMQ stopped creating Serverless brokers, retires existing ones on 31 December 2026, and Starter is a 15-day trial, then about US$0.34 an hour plus messages | No, for a home. The relay guide still covers it for people who already have a broker. |

**Plan:** **EMQX Serverless** is the relay the app's guide sets up (Hubs › Relays › Set Up a Relay Step by Step): free every month, with the spend limit at 0 it can't charge. An Oracle Micro VM with Mosquitto can be a **second relay**. Hubs publish to every relay and peers try them in order, so the home keeps working if one provider fails or changes its terms. Free-tier terms change: check them again before setting up.

## 8. Transport

### The bus: always MQTT

Orders, results, state, leases, budgets and config all travel as MQTT messages, and every peer always reads the topics it's allowed to. To keep that working when the home internet is down, and fast at home, there are two layers:

- **Local broker:** the active hub runs an MQTT broker inside the KorIoT core (an embedded Go broker, so nothing else to install). It listens on the home network over TLS and is announced by mDNS (`_koriot-mqtt._tcp`) and named in the lease. Phones at home connect to it, so an order reaches the hub and other phones in milliseconds and works without internet.
- **Cloud relays:** the local broker **bridges** `koriot/<home>/#` both ways to the free cloud relays (§7). Phones away from home connect to the relays. Every message is identical on both sides, and the `(peer, seq)` in each envelope stops a bridged message from being processed twice.
- **Hand-over:** standby hubs run a broker too, idle. When a standby takes the lease, its broker becomes the local one; phones follow the lease to it and reconnect within seconds. Retained topics are already replicated through the bridge.
- **Phones choose by place:** on the home Wi-Fi (seen by mDNS), the local broker; anywhere else, the relays in order. A phone at another site (CasaYo) uses the relays, or that site's host broker if it has one.

| Link | How |
|---|---|
| Phone ↔ broker | MQTT 5 over TLS, QoS 1. One account per peer, allowed only `koriot/<home>/#`. Payloads sealed and signed end to end, so neither broker needs to be trusted. |
| Phone ↔ device | The plugin's local route (Tuya TCP 6668, eWeLink LAN 8081, Bluetooth), with the same Go drivers as the hub compiled into the Android app. Used for `exec: self` orders. |
| Peer ↔ peer, same Wi-Fi | HTTPS with **mutual TLS 1.3** (self-signed certificates checked against membership), only for things that aren't messages: joining, "sign in with your phone", and a hub catching up on history after being off. |
| Later, optional | Direct UDP between peers (hole punching), if the relays' latency ever matters. |

Every message on the LAN or the relay uses one envelope:

```json
{"v":1,"t":"delta","from":"kp-7f3k…","to":"*","seq":48213,"ts":1796001234,"epoch":42,
 "kid":"site-casayo-4","body":"<AES-256-GCM sealed, base64>","sig":"<ES256 by the sender's peer key>"}
```

`seq` is strictly increasing per sender, so replays and duplicates are dropped. Site keys (`kid`) are shared with the members allowed to see that site and rotate when someone loses access.

## 9. One interface, three shells

The desktop UI is already a web app (`desktop/ui`: HTML, CSS and JavaScript in the Mavericks skin, shown in WebView2). It becomes the **single UI**, moved to `web/` and shared:

| Shell | How it shows the UI | Extras only it has |
|---|---|---|
| **Desktop** (Windows) | WebView2, as today | The Lab (emulator, Frida, captures), building and deploying the Pi |
| **Raspberry Pi** | `korhub` embeds the same files and serves them at `https://koriot.local:8710` with the hub's self-signed certificate. Any browser on the LAN gets the full interface; sign-in is "Sign in with your phone" (§3.4) | Nothing extra: no Lab, no build tools |
| **Android** | A WebView with the same files, plus a small Kotlin bridge | Keystore and `BiometricPrompt`, the QR scanner, Bluetooth, the background service for standby duty, notifications |

The UI asks the core what the current shell can do (`GET /caps`: lab, biometrics, bluetooth, …) and shows or hides sections, so there's one codebase and one look. Touch layout comes from responsive CSS: below 700 px wide, the sidebar becomes a bottom tab bar.

## 10. Android specifics

- **Standby hub duty:** while the master's phone is standby or active, it runs a foreground service with a notification ("KorIoT: standby for the PC" / "KorIoT is running your home"), excluded from battery optimisation. As the active hub it should be on a charger. As passive it only keeps the LAN link and the relay subscription, which costs little.
- **Family phones** read the bus while the app is open. In the background they keep the MQTT connection only on the home Wi-Fi (to the local broker, which costs little), and away from home check every 15 minutes with WorkManager, so remaining-time warnings and alerts still arrive. KorIoT doesn't use Firebase push, so it doesn't depend on Google. Fewer always-on connections also keep the relays inside their free connection and session limits.
- **A phone hosting a remote site** (an old phone on a charger) runs like a standby hub, but only for that site's devices, and publishes their state.

## 11. Threats and defences

| Threat | Defence |
|---|---|
| Someone reads the relay | Payloads are sealed; topics hold only random IDs. |
| Someone controls the relay | They can drop or delay messages but not forge them (signatures) or replay them (`seq`, epoch, expiry). The LAN keeps working without it; the second relay covers outages. |
| Two hubs lead at once | Lease with epochs (fencing); logs merge by `(peer, seq)`; schedules remember who ran them. |
| A partner phone with **direct** grants is lost | Revoke it (one fingerprint) and re-pair the listed devices; site keys rotate. |
| A partner phone **without** direct grants is lost | Revoke it; nothing to re-pair. |
| A partner tries actions they weren't granted | Through a hub: refused. Direct: their own app refuses, which is why direct is only for trusted family. |
| Someone tries to get around a quota | The device's own countdown turns it off on time; the hub sets one if it's missing; without a valid budget the order is refused by hubs and by honest apps. |
| The home internet is down | The local broker keeps orders, results and state flowing on the LAN; the bridge catches the relays up when the internet returns. |
| An invite link is forwarded | One-time, expires in 10 minutes, and the master approves the specific phone with a fingerprint. |
| The PC (main hub) is stolen | Its hub certificate can't add people or change config. Revoke it, and promote the phone or the Pi. |
| The master's phone is lost | Recovery code (§3.5); the lost phone is revoked on recovery. |

## 12. What changes in the code

| Where | Change |
|---|---|
| `core/identity` (new) | Peer keys, certificates, signatures, sealing (ECDH P-256 + HKDF + AES-GCM), envelopes, revocation list. Standard library only. |
| `core/grants` (new) | Grant model and the check `Allowed(member, grants, device, action, time)`, used by the app (direct) and by hubs. |
| `core/lease` (new) | Hub categories, priorities, lease, epoch, hand-over, catch-up. Replaces today's `leader`/`standby` flag in `core/hub`. |
| `core/actlog` (new) | Orders and results as the activity record, outbox, hash-chained log, dedupe, "changed at the device" detection. |
| `core/quota` (new) | Ledger, budget tokens, countdown writes, warnings, top-ups. |
| `core/bus` (new) | Embedded MQTT broker for the active hub (a Go library such as mochi-mqtt, MIT licensed), mDNS announcement, the bridge to the cloud relays, broker hand-over with the lease. |
| `core/store` | Signed config, patches, slices, sites, hub list, relay list. |
| `core/peer` (new) | The MQTT client (local broker or relays, chosen by place), topic routing, mTLS links for joining, sign-in and catch-up. |
| `core/api` | People: invite, approve, sessions, grants, revoke. Hubs: promote, hand over. Phone sign-in. `GET /caps`. |
| `web/` (moved from `desktop/ui`) | The single UI; responsive layout; capability-driven sections. |
| `core/cmd/korhub` | Serves `web/`. |
| `android/` | WebView shell, Kotlin bridge (Keystore, biometrics, BLE, QR), foreground service, Go core via gomobile. |
| `cloud/broker` | Per-peer accounts, topic ACLs, daily re-publish of retained topics for the 3-day-retention relay. |

## 13. Order of work

1. **Identity and envelopes**, plus grants, with tests.
2. **The bus**: embedded broker on the active hub, orders and results, the activity log and outbox; **lease and hand-over** between the PC and the phone.
3. **Android shell**: the shared web UI in a WebView, fingerprint sign-in, join by QR, greeting, direct device control with the existing drivers.
4. **Relays**: the bridge from the local broker to EMQX Serverless (or Oracle Mosquitto); phones away from home.
5. **Quotas**: ledger, budgets, device countdowns, warnings, "ask for more time".
6. **Remote config**: signed patches, slices, acks, the re-pair flow.
7. **Pi as main hub**: the web UI served by `korhub`, "Sign in with your phone", and moving the main role to the Pi.
8. **Recovery**, sessions list, revocation polish.

## Open questions

- Which family members get **direct** grants, and which (tenants, guests) should go through a hub?
- Should the phone take over **automatically** when the PC is off, or ask first ("The PC is off. Take over the home?")?
- Should **guests** get a temporary web link served by the Pi, valid for some hours, without installing the app?
