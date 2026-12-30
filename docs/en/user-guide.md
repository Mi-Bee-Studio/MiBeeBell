# MiBeeBell (蜂铃) User Guide
[中文](../user-guide.md) | **English**

> Applies to v0.3.x · Installation, configuration and everyday-use instructions for end users. Developer-side docs (architecture / pipeline / API contracts) are indexed under [docs/](..).

MiBeeBell is a self-hosted unified alert notification center: your various systems (cameras/NVR, monitoring probes, Prometheus/Alertmanager, Grafana, anything that can make an HTTP request) send alert events to it; it handles **dedup, cooldown, escalation and silences**, then delivers the real notifications to your Feishu / WeCom / DingTalk / Telegram / Bark / ntfy / email and other channels.

**Core features at a glance**:

- **One entry point, multi-channel fan-out**: the universal smart entry `/hook/<token>` auto-detects nine protocols (MiBee envelope / Alertmanager / Grafana / PagerDuty / ntfy-Gotify / Bark / Feishu / WeCom / DingTalk), enabled per token — one inbox for every alert;
- **31 registered notification channels**: IM robots (Feishu/WeCom/DingTalk/Slack/Discord/Telegram/Line/QQ Bot/Matrix), push (Bark/ntfy/PushOver/Gotify/Home Assistant), email, voice & SMS (Twilio SMS and voice / Aliyun and Tencent Cloud SMS), enterprise apps (WeCom/DingTalk/Feishu app, WeChat Mini Program subscription), ticketing (PagerDuty/Opsgenie/GitHub·GitLab issues), generic Webhook/MQTT out/Apprise, plus the experimental ClawBot and federation reporter;
- **Smart noise reduction**: sustained-N confirmation (L0), dedup, cooldown, similarity aggregation, common-cause grouping, dependency suppression, EWMA tagging — false-alarm storms never reach your phone;
- **Notification-path visualization**: a live data-flow graph makes the whole Sources → Routing → Channels chain clear at a glance;
- **AI enhancement (optional)**: an embedded local triage model or a cloud LLM automatically attaches summaries and tags to notifications; failures trip a circuit breaker automatically — **augmentation only, never blocking**;
- **Single binary, zero dependencies**: statically compiled Go, SQLite storage, runs on a Raspberry Pi 3B (512MB RAM), all data stays local.

---

## Contents

1. [Installation](#1-installation)
2. [First Use](#2-first-use)
3. [Interface Tour](#3-interface-tour)
4. [Sending Alerts In (Ingest)](#4-sending-alerts-in-ingest)
5. [How the Notification Pipeline Works](#5-how-the-notification-pipeline-works)
6. [AI Triage and AI Intervention](#6-ai-triage-and-ai-intervention)
7. [Channels and Routing Rules in Depth](#7-channels-and-routing-rules-in-depth)
8. [Day-to-Day Operations](#8-day-to-day-operations)
9. [FAQ](#9-faq)
10. [Troubleshooting Quick Reference](#10-troubleshooting-quick-reference)

---

## 1. Installation

### 1.1 fnOS app install (recommended)

1. Download the package for your architecture: `mibee-bell-fnos-<version>-arm64.fpk` (aarch64 machines) or `mibee-bell-fnos-<version>-amd64.fpk` (Intel/AMD machines);
2. fnOS desktop → **App Center** → manual install → pick the fpk file;
3. Once installed, a "BeeBell" icon appears on the desktop — click it to open the web UI (fnOS admins enter through the desktop single sign-on, no second login).

### 1.2 Linux one-step install (install.sh)

On systemd hosts (Debian/Ubuntu/Raspberry Pi OS/Armbian, etc.) the install script is recommended — it detects the architecture (x86_64 / aarch64 / ARMv6·v7), downloads from the releases page, **verifies SHA-256 against checksums.txt**, installs into `/opt/mibee-bell` (dedicated system user `mibee`), writes a minimal config plus a hardened systemd unit, and starts the service:

```bash
curl -fsSL <install.sh URL> | sudo sh                        # latest stable (install.sh ships with every release)
curl -fsSL <install.sh URL> | sudo sh -s -- --version 0.2.0  # pin a version
sudo sh install.sh --local mibee-bell_linux_arm64.tar.gz       # offline: use an already-downloaded package (verify against checksums.txt yourself)
```

| Flag | Description |
|---|---|
| `--version X.Y.Z` | Pin a version (default: latest stable, excluding rc/beta) |
| `--port N` | Listen port written to the config on a fresh install (default 9080; an existing config is left unchanged) |
| `--dir PATH` | Install directory (default `/opt/mibee-bell`) |
| `--no-start` | Install without starting |
| `--uninstall` | Stops the service and removes the service file and binary, **keeping the config and database**; add `--purge` to also delete the directory and the `mibee` user |

- **Upgrading = run it again**: the config and database are kept as-is, the old binary is kept as `mibee-bell.bak`, and migrations run automatically at startup;
- Point the `BELL_DOWNLOAD_BASE` environment variable at a mirror to change the download source;
- On non-systemd systems the script prints the manual start command.

You can also install manually — download the package for your platform from the releases page, unpack it, and run:

```bash
./mibee-bell -listen :9080        # reads config.yaml from the same directory by default
./mibee-bell -config /etc/bell.yaml -listen 127.0.0.1:9080
```

- It starts even without a config.yaml (zero-config defaults: listen on `:9080`, SQLite lands in the working directory as `mibee-bell.db`);
- Once the admin password is set (see the next section), everything else can be configured on the web settings pages, which write back to the yaml automatically;
- For running as a service, systemd is recommended — the unit file is `deploy/mibee-bell.service` in the repository (identical to what install.sh writes).

### 1.3 Docker / Docker Compose

Naming note: `mibeebell` is the canonical product name; `mibee-bell` is the
search-safe alias used for the container image and release assets, so both
spellings point to the same project.

Official image `ghcr.io/mi-bee-studio/mibee-bell` (linux/amd64 · arm64 · armv6, pushed with every release; tags `X.Y.Z` / `X.Y` / `latest`; Docker Hub mirrors `mibeestudio/mibeebell` (alias `mibeestudio/mibee-bell`) carry the same tags — faster to pull in some regions):

```bash
docker run -d --name mibee-bell --restart unless-stopped \
  -p 9080:9080 -v bell-data:/data -e TZ=Asia/Shanghai \
  ghcr.io/mi-bee-studio/mibee-bell:latest
```

Or use the compose examples under `deploy/` in the repository (one for China, one for everywhere else; they differ only in timezone and channel-proxy notes):

```bash
docker compose -f deploy/compose.cn.yml up -d
```

- Data (`config.yaml` + `mibee-bell.db`) lives in the `/data` volume; the container runs as uid 1000. A **named volume** is writable out of the box; with a bind-mounted directory (`./data:/data`) you must first run `mkdir -p data && sudo chown 1000:1000 data`, otherwise the directory Docker creates as root is not writable and the first start fails;
- The image ships timezone data and CA certificates; `TZ` sets log timestamps, and the digest send hour follows the "Timezone" setting on the settings page;
- The image includes a health check (probing `/healthz` inside the container) — `docker ps` shows healthy;
- If pulling ghcr.io is slow from China, swap the image-name prefix for a registry-mirror domain, or build from source: `docker build --build-arg GOPROXY=https://goproxy.cn,direct -t mibee-bell .` (the build only needs the Go toolchain image; the web UI uses artifacts already built into the repository).

### 1.4 Windows service & desktop tray (bare binaries)

Windows / macOS bare binaries download straight from the GitHub Release assets (`mibee-bell-windows-amd64.exe`, `mibee-bell-darwin-*`, `mibee-bell-amd64`, …) and run as-is.

**Windows service (recommended for always-on deployment; needs admin rights)**:

```bat
mibee-bell service install                          :: registers the autostart service (default config %ProgramData%\mibee-bell\config.yaml)
mibee-bell service install --config D:\bell\config.yaml  :: explicit config path
mibee-bell service start
mibee-bell service stop
mibee-bell service uninstall
```

- Auto-start at boot with no user session; auto-restart on crash (1-minute delay, max 3 attempts per day);
- Start/stop/failures land in the **Windows Event Viewer → Application log** (source `mibee-bell`);
- `uninstall` removes only the service registration — config and database are **never touched** (same guarantee as the deb/rpm scriptlets);
- `service run` is an SCM-internal entry point; invoking it by hand is refused.

**Desktop tray** (automatic in Windows interactive sessions and Linux desktop sessions):

- Tray menu: **Open web UI** (default browser), **Open data folder**, version, **Quit**;
- Tray "Quit" is a graceful shutdown: in-flight deliveries finish and background workers drain before exit — equivalent to Ctrl+C;
- Headless environments (systemd / deb / rpm / fpk / Docker / SSH without DISPLAY) never show a tray; pass `-no-tray` to disable it explicitly;
- macOS: the released binaries are CGO-free and ship without a tray (run from the command line; use launchd for auto-start). Need the tray? Build natively on a mac with `-tags darwin_tray` + cgo (`CGO_ENABLED=1 go build -tags darwin_tray ./cmd/mibee-bell`) — same menu as Windows/Linux, icon in the menu bar.

### 1.5 System requirements

| Item | Minimum | Notes |
|---|---|---|
| Architecture | linux/amd64 · linux/arm64 · linux/armv6 · windows/amd64 | Single statically compiled binary, no CGO |
| Memory | 64MB free | Under 80MB resident on a 512MB Raspberry Pi 3B (v0.1 acceptance line) |
| Disk | 100MB + data growth | Single SQLite file; notifications retained 90 days by default |
| Network | Inbound 9080 (web/API), outbound to the channels | Zero cloud dependency: no vendor cloud service in the path |

---

## 2. First Use

The first time you open the web UI after a fresh install, you land on the "**Set admin password**" page:

![First-run set admin password](../images/setup.webp)

- Enter a password (at least 8 characters) and confirm it, click "Set password and sign in" — you are logged in automatically once done;
- The password's cryptographic hash (bcrypt) is stored in the local config file and never leaves the machine;
- On the fnOS app, admins entering from the fnOS desktop skip login (the gateway forwards their identity); the local password is for direct-port access.

**Everyday login**: when accessing the port directly, just enter the admin password.

![Login page](../images/login.webp)

### 2.1 Setup wizard (recommended to complete on first run)

After the password is set for the first time, the "**Setup wizard**" opens automatically to configure the four pieces the alert pipeline needs in one pass:

| Step | What you do | Notes |
|---|---|---|
| ① Channel | Pick a type (IM / email / push / SMS — 31 kinds) and fill in the key parameters | A test message is sent automatically after saving to verify connectivity |
| ② Rule | Create a catch-all "every event → selected channels" rule | Just pick the channels and the optional minimum severity; fine-grained matching is left for the Rules page |
| ③ Ingest | The built-in default token is ready (mibee) | One-click copy of the universal ingest URL; create more tokens with explicit protocol sets — token and URLs are shown once |
| ④ Self test | One-click test alert | Runs the real ingest → rules → channels → notification center chain, with the round-trip confirmed live over SSE |

![Wizard step 1: pick a channel type](../images/wizard-channel-picker.webp)

Feishu robot example: paste the webhook URL, optional sign secret / custom keyword; saving fires a test message right away:

![Wizard step 1: Feishu robot form (URL redacted)](../images/wizard-channel-feishu.webp)

![Wizard step 3: built-in token and protocol picker](../images/wizard-ingest.webp)

- Every step can be **skipped** — the "**Setup progress**" card at the top of the notification center keeps guiding you (it disappears automatically once all four items are set, and can be dismissed manually);
- The wizard's catch-all rule works as "notify on every event" (no sustained-N debounce); when you need debouncing / escalation / fine-grained matching, adjust it or create another rule on the Rules page;
- Want to run it again mid-way: the "Setup wizard" button on the notification center's empty list, or the entry on the progress card.

**Changing the password later**: Settings → Change admin password (verify the current password → new password ≥ 8 characters) → after saving, **every logged-in session is invalidated immediately** and you must log in again with the new password (by design, so no stale sessions linger).

**Forgotten password**: run `./mibee-bell hash-password` on the server (enter the new password when prompted), put the resulting bcrypt hash into `auth.password_hash` in the config file, and restart.

---

## 3. Interface Tour

After logging in there are five pages: **Notifications** (the notification center, the default), **Rules**, **Per-person subscriptions** (a second delivery layer beyond rule channels), **Channels**, and **Settings**. 中文/English can be switched in the top-right corner.

### 3.1 Notification Center

![Notification Center](../images/history.webp)

The inbox for every notification, top to bottom:

- **Stat cards**: four numbers — Today / Unread / Critical / Active silences ("Critical" does not count recovery notifications). All four query the full tables, independent of how many rows the list below has loaded; "Mark all read" applies to every unread row in the DB;
- **Data-flow graph (2D by default, 3D opt-in)**: three live columns — Sources → Routing → Channels — plus two **full-chain rails** showing L0 gate drop counters (silence / persist filter / dedup / cooldown / routing) and fan-out paths (escalation / subscriptions / federation / mesh). Solid = delivery, dashed = escalation, red = failed; the number to a node's right is its retained-notification total. Hover for scope and config provenance, click a node to focus its upstream and downstream (a focused node offers **View full trace**); config/silence/rule/channel/token changes refresh the topology over SSE within a second. Once the AI triage layer is up, its health state shows live in the graph too;
- **Silence banner**: appears when a silence window is active, with a one-click lift;
- **Filters**: by severity (info/warning/error/critical), unread only, and full-text search;
- **Notification list**: each notification carries a severity color bar and icon, source and source-ref labels, relative time, and an unread dot; **recovery notifications** always get a green ✓ plus the "Resolved" badge (no matter how severe the original alert was, it cannot be mistaken for another outage). **Click any notification to expand its details**:

![Notification detail: body and per-channel delivery breakdown](../images/history-detail.webp)

The **data-flow graph** (three columns — sources → routing → channels) shows the pipeline live: solid = delivery, dashed = escalation, grey dashed boxes = deleted rules still producing traffic (ghost nodes), the number at a node's right is its retained-notification total, the green dot = channel health; once the AI triage layer is up, its state shows live in the graph too:

**The Sources tier matches "Settings → Ingest & tokens"**: by default it shows only sources backed by configured ingest entries (multiple tokens sharing one source collapse into one node), so the column header `Sources N / entry M` equals the source/token counts in Settings. Sources seen only in historical notifications or rule selectors, with no current ingest token, are tucked behind a `Historical sources X (no entry)` toggle instead of inflating the headline count; expand to inspect them (orange dashed boxes), or create a token with the same source in Settings to reconnect them. The footer spells out `Ingress: X tokens → Y sources (matches Settings); Z historical sources without an entry (folded by default)`.

![Data-flow graph](../images/flow-graph.webp)

**End-to-end trace (#125)**: in a notification's details click **View full trace** to see one screen from ingress event → gate decisions (including which gate dropped it and why) → matched rule → notification → per-channel delivery attempts → subscription fan-out → escalation timers → TraceID. Gate and fan-out counters on the graph increment live as events arrive.

**Three practical 2D/3D views (#133)**: the top-right switch toggles **2D / 3D** (2D is the default lightweight view; 3D is an opt-in lazy chunk and falls back to 2D with a hint when WebGL is unavailable). In 3D, camera presets (panorama / top-down / focus selected node) work across three views: the notification center's **3D pipeline** (ingress tokens → sources → gates → rules → channels/subscriptions → federation/mesh, live particles coloured by delivery/failure/suppression/escalation), the Rules page **priority switchyard** (top-down match order, dashed tracks for never-hit rules, dashed arcs for escalation), and the Channels page **traffic towers** (height = traffic, body = sent/failed/skipped split, cap = health). Above 220 nodes 3D asks you to fold first. 3D respects prefers-reduced-motion (no auto-orbit or drifting particles).

![3D pipeline view](../images/flow-3d.webp)

Expanded, you can see: the full body, the source system and event ID, the **per-channel delivery breakdown** (Sent ×N / failure reasons), and three feedback buttons at the bottom — "Useful", "False alarm", "Create rule from this" (False alarm silences that notification's dedup key; Create rule from this jumps to the Rules page with the match conditions prefilled).

The quick-silence buttons at the top of the list (30 min / 1 hour / 6 hours / 24 hours) create an **explicit global silence** (mutes everything; the confirm dialog states so); to mute only one kind of alert use "Silence this kind" on the notification card (source/type match).

### 3.2 Rules

![Rules page](../images/rules.webp)

Each rule = "which events from which sources → delivered to which channels + cooldown/dedup/escalation knobs". The rule cards show the match conditions, target-channel chips, cooldown seconds, and priority right on them. The editor's **Persist filter (count)** controls how many occurrences within 10 minutes an info/warning event needs before the first notification (error/critical exempt); **new rules default to 1 = notify on first occurrence** (same as the wizard catch-all), raise it only for "N-strikes" debouncing:

![Rule editor: persist filter](../images/rule-persist-filter.webp); the top-right toggle can disable one temporarily. On the Rules page the data-flow graph focuses the routing tier — sources and channels recede into context, matched traffic at a glance, while the Sources tier still lists all configured ingress entries unpruned. The source tier also has a dynamic fold/cleanup mechanism (owner ruling 2026-12-28): **sources with no traffic for 7 days are folded out of the graph first** (the footer shows how many), and **entryless sources with no notifications for 30 days are deleted whole by the daily retention janitor** (notifications, deliveries and events together; token-backed sources are never touched; `storage.retention.stale_sources` is adjustable, `0` disables).

### 3.3 Per-person subscriptions

![Per-person subscriptions page](../images/subscriptions.webp)

Rules decide "whether to alert, and into which shared channel"; subscriptions decide "which person gets an extra copy, over which private path, with which do-not-disturb hours": rules are layer one (event → channel broadcast), subscriptions are a second fan-out layered on top (notification → the person, optionally at a private address); dedup/cooldown run once per notification, so multiple subscriptions never multiply the noise.

Each subscription = a name (person / role) × what to watch × where it goes × quiet hours:

- **What to watch**: the same selector system as rules and silences — source, type, minimum severity, labels, or an advanced condition expression; leave everything empty to receive all notifications;
- **Where it goes**: pick an existing channel; you can also fill in this person's own recipient address to override the channel default (leave empty = same as the channel);
- **Quiet hours**: a daily window (crosses midnight, computed in the display timezone). Inside the window, error alerts are deferred into a digest at the window's end and are never dropped; critical bypasses it and delivers immediately; warning and below settle into the end-of-window digest by default (switchable off — then they are dropped);
- **Resolved notifications**: whoever received the alert is guaranteed to receive the matching recovery.

Each subscription card can be toggled, test-fired, and shows 24h stats (delivered / held / dropped / failed). Dedup, cooldown and silences apply to the notification itself and are never re-run per subscription.

### 3.4 Channels

![Channels page](../images/channels.webp)

Where notifications go. Channels have two modes: **broadcast** (default; used by rules/escalations/digest/health checks, recipient fields required) and **subscription template** (referenced only by per-person subscriptions; recipient fields empty and supplied per subscriber, cannot be attached to rules; the card is marked "Subscriptions only" and testing happens from the subscription page). Each channel card has: a type badge, an enable toggle, a health dot, a **Send test** button (fires one test notification immediately to verify the config), plus edit and delete. On the Channels page the data-flow graph focuses the channel tier; the health dot on each node reflects channel health live, and the Sources tier likewise keeps the full ingress configuration unpruned. The new-channel type picker groups types into foldable categories and supports QR onboarding (see §7.3); tokens and routing rules for the NVR / Steward integrations are covered in §7.4.

The source tier also folds/cleans itself dynamically: sources with no traffic for 7 days are folded out of the graph (the footer shows the folded count; token-backed sources always stay), and entryless sources idle for 30 days are deleted whole by the daily retention janitor (Settings → System & retention, `0` disables) — stale test data never lingers forever:

![Channels page flow: source fold and ingress summary](../images/channels-flow-fold.webp)

### 3.5 Deployment ladder, inhibition and federation

- **Personal**: single binary + SQLite + single admin, zero-config. **SME**: one instance with multiple sources, per-person subscriptions, explicit inhibition rules (`/api/v1/inhibitions`: a host-down trigger suppresses its same-source symptoms; suppressed events stay in events + audit and release on recovery), named mute intervals (`/api/v1/mute-intervals`, referenced as `@name` from silences and subscription quiet hours). **Enterprise multi-site**: per-department instances + aggregator station over federation M0/M1 with autonomous members — see [multi-tenant.md](multi-tenant.md) and [scalability.md](scalability.md).

### 3.6 Settings

The settings page has four tabs:

- **Overview**: the Cluster (HA) status card + the AI runtime health card; "Change admin password" in the top-right corner;

  ![Settings overview: cluster and AI health](../images/settings-overview.webp)

- **AI & budget**: cloud AI analyzers (L2), the local decision model (L1), the daily call budget, circuit-breaker parameters, and text rewrite / per-channel style overrides (AI only augments — never a gate);

  ![AI & budget settings](../images/settings-ai-tab.webp)

- **Ingest & tokens**: ingest token management (add/remove takes effect immediately) — each token ticks its enabled protocols (default: the MiBee envelope only) and the universal ingest URL `/hook/<token>` auto-detects within that set; "Show full URLs" retrieves any token's addresses; protocols are grouped by coexistence when picked (seven as lit multi-select tags, the WeCom/DingTalk identical pair as a radio; optional signature secret) and the OpenTelemetry export switch;

  ![Ingest & tokens settings](../images/settings-ingest-tab.webp)

- **System & retention**: rendering language and timezone, event/notification/delivery retention, entryless-source cleanup (`stale_sources`, default 30 days: tokenless sources idle past the window are deleted whole), OpenTelemetry sampling, and other system parameters.

  ![System & retention: retention windows and entryless-source cleanup](../images/settings-retention.webp)

The change-password dialog (saving invalidates sessions on every client):

![Change admin password](../images/settings-password.webp)

### Browser notifications and "install to home screen" (PWA)

The bell button in the top bar enables **browser notifications**: while the page
is open (background tabs included), new alerts pop a system notification, and
clicking it jumps straight to the notification-center card (auto-expanded and
marked read). When the notification center itself is visible in the foreground
no popup repeats — what you can see does not interrupt you. The button hides
itself on unsupported browsers or denied permission. Offline push (receiving
with the page closed) is PWA M1 and needs an HTTPS deployment posture.

"Install to home screen": when accessed over HTTPS (gateway/tunnel), the
browser offers to install Bell as a standalone app; over plain LAN HTTP that
entry point is unavailable (browser limitation) — in-page notifications are
unaffected.

---

## 4. Sending Alerts In (Ingest)

### 4.1 Generic webhook (the universal entry)

**Settings → Ingest & tokens → New token** (pick the default source; the token value is shown only once), then:

```bash
curl -X POST http://<bell>:9080/hook/<token> \
  -H 'Content-Type: application/json' \
  -d '{"type":"device_lost","severity":"warning","title":"Living room camera offline",
       "body":"no contact for 10 minutes","source_ref":"cam-01"}'
```

`severity` ∈ `info | warning | error | critical`; optional fields: `tags` (key-value pairs for rule matching), `resolved` (recovery pairing), `dedup_key` (a custom dedup key), and `snapshot_url` (the alert snapshot URL — clients open it on tap).

### 4.1.1 Source heartbeat monitoring (is the source still alive?)

When a device goes offline it usually **stops pushing anything** — the event entry can only tell you "something happened"; the heartbeat entry tells you "**is it still there**". Give the token a heartbeat timeout (Settings → Ingest & tokens → Edit → "Heartbeat timeout (s, 0 = off)", e.g. 300 seconds), then have the source beat periodically:

```bash
# one beat every 2 minutes via cron (recommended cadence = 1/3~1/2 of the timeout)
*/2 * * * * curl -s -X POST http://<bell>:9080/api/ingest/heartbeat/<token> >/dev/null
```

- Timeout → a `heartbeat.timeout` alert is raised automatically (error severity, routed through that source's rules/channels/silences exactly like a normal event); a recovered heartbeat is auto-paired with resolved;
- **No alert before the first beat** (there is no baseline yet); the status dot on the token card shows "awaiting first beat / beating / TIMED OUT" live;
- Metrics: `bell_heartbeat_timeouts_total{source}` / `bell_heartbeat_last_beat_seconds{source}`.

### 4.1.2 Channel health probe (catching broken channels during quiet hours)

The delivery path only learns a channel's health when real alerts flow through it — with no alerts at night, a Feishu robot with expired credentials would not blow up until the next day. Settings → System & retention → "Channel health probe":

- Once enabled, probe messages go out per channel on an interval (default 6 hours, floor 5 minutes — **every probe sends a real test message to every enabled channel**, keep the cadence restrained);
- Failure → the channel card's health dot turns degraded plus one `channel.unhealthy` self-alert (source=`mibee-bell`, routed by rules — worth attaching to an on-call rule); recovery → auto-paired with resolved;
- Persistent failures do not re-alert (only state flips do); restart after saving to apply.

### 4.1.3 Daily digest

"One Feishu message in the morning: 23 alerts overnight, 2 critical, mostly NVR offline." Settings → System & retention → "Daily digest":

- Enable + send hour (local timezone, taken from the timezone setting under "System & retention") + target channels + minimum count (nothing is sent when yesterday had fewer than N notifications — quiet days stay quiet);
- **Sent straight to the channels, bypassing rules** — a digest is a report, not an alert; it takes no part in dedup or silences;
- **Recoveries do not count as alerts**: the alert count, severity breakdown, top sources, and notable titles count faults only, with recoveries summarized in a line of their own (e.g. "3 notifications total (2 alerts, 1 recovery)"); the digest language follows the "default rendering language" (中文 / English);
- The "Test send" button: sends one digest for the current yesterday window immediately so you can verify it on the spot (without consuming the day's scheduled slot); after saving it takes effect **on the next minute boundary** (no restart needed).

### 4.2 Compat endpoints (onboard existing systems with zero changes)

| Source | Endpoint | Notes |
|---|---|---|
| Anything that can POST | `GET/POST /hook/<token>` | **Auto-detects the protocol** (within the token's enabled set): MiBee envelope / Alertmanager / Grafana / PagerDuty / ntfy-Gotify / Bark / Feishu / WeCom / DingTalk; the response mirrors the detected protocol's own envelope |
| Bark (iOS) | Swap the original Bark URL for `http://<bell>:9080/hook/<token>/{title}/{body}` | Parameters stay compatible — reuse the existing Bark ecosystem for free |
| Prometheus / Alertmanager / Grafana / PagerDuty / ntfy / Gotify | Same as above (payload unchanged, only the URL changes) | firing/resolved auto-paired |
| MQTT | Configure `ingest.mqtt` subscribed topics | Messages enter the pipeline |
| Email (IMAP) | Configure `ingest.email` mailbox polling | Mails from designated senders/recipients become alerts — see [mail-design.md](../en/mail-design.md) |

Compat protocols are ticked per token (Settings → Ingest & tokens → New/Edit token); no restart needed. For the complete fields, the detection rules and the adaptation matrix see [ingest-guide.md](ingest-guide.md).

**Worked example: fnOS notification center → MiBeeBell**. In fnOS "System notifications → Notification settings → Webhook robots", create a robot of the **DingTalk robot** type with the webhook URL `http://<bell>:9080/hook/<token>` (enable the dingtalk protocol on that token; the robot name allows Chinese/English letters only), then point a push rule at it — fnOS system alerts (storage/disk/network) flow into MiBeeBell in DingTalk shape and route from there:

![fnOS webhook robot: DingTalk type pointing at the universal hook](../images/fnos-webhook-robot.webp)

### 4.3 Your first pipeline (5 minutes)

1. **Wire in a source**: send events in by any method above (or just use curl for now);
2. **Create a channel**: Channels page → New channel (e.g. a Feishu robot — paste the webhook URL) → Send test → once your phone receives it, it works;
3. **Create a routing rule**: Rules page → New rule (pick the source + check the channels + cooldown 300 seconds);
4. **Fire once**: send another test event → a record appears in the notification center and your phone gets the notification.

From then on alerts are deduplicated and rate-limited by the rules before delivery — section 5 explains every gate.

---

## 5. How the Notification Pipeline Works

Understand five concepts and you understand all of MiBeeBell's noise-reduction behavior:

| Concept | What it does | What you experience |
|---|---|---|
| **Sustained-N confirmation (L0)** | Events at warning or below notify only after the same dedup key appears ≥3 times within 10 minutes; error/critical pass straight through | One-off glitches stop nagging you; a real fault shows up by the second check |
| **Dedup** | Notifications with the same dedup key send only one message inside the dedup window; later repeats merge into updates | A fault reported over and over yields a single notification |
| **Cooldown** | The same rule will not re-send for the same source within the cooldown period (adjustable per rule, default 300 seconds) | The anti-flood switch |
| **Escalation** | If an event stays unresolved past the rule's escalation window → additionally sent to the escalation channels (e.g. email) | Unattended issues automatically find a higher channel |
| **Silence** | Match-scoped windows (source/type/tags) or an explicit global silence; also daily windows (e.g. `23:00-06:00`, wrapping midnight); `dedup_key` is not a silence target | Quiet nights, planned maintenance |

Three more automatic gates (no configuration needed, tunable via rules): **similarity aggregation** — highly similar notifications within 1 minute are merged; **common-cause grouping** — multiple alerts from the same source in a short time are grouped into one; **dependency suppression** — when an upstream device goes offline, downstream cascade alerts are suppressed. For the full pipeline and processing order see [pipeline.md](pipeline.md).

**Severity semantics**: `info` (probes & recoveries) → `warning` (needs attention) → `error` (needs handling) → `critical` (act immediately; bypasses all noise reduction).

---

## 6. AI Triage and AI Intervention

MiBeeBell's AI comes in two layers, **both augmentation only — no failure ever affects the alerts themselves**:

### 6.1 Local decision model (L1, zero external services)

Settings → AI & budget → turn on "Local decision model". The embedded distilled model is compiled into the binary and infers in-process, **connecting to no external service**: it gives every notification a default triage (should it be sent, which bucket it belongs to), purely local and free of the budget.

- **Which model**: the built-in triage question uses `embedded/triage-v1`, a distilled student of **Laya multilingual (mmBERT-base 322M, Apache 2.0)** — hashed n-gram features (word uni+bigrams, char 3/4-grams, FNV-1a into 2^17 buckets) + softmax linear classifier, ~1.5MB BTR1 weights (`internal/ai/embedded/triage_model.bin`), µs-class inference, 18/18 on the Chinese safety set with zero dangerous misclassifications. The remote form (`embedded: false` + `base_url`) calls laya-serve with the original Laya checkpoint and supports custom triage questions.
- **When it is embedded**: at **Go build time** via `//go:embed triage_model.bin` in `internal/ai/embedded/embedded.go`; `embedded.Load()` parses the weights into memory at startup (+1.5MB RSS). Nothing is downloaded or read from disk at runtime.
- **Can I download/replace it myself**: **not at runtime** — there is no model-path setting or online download (zero cloud dependency, tamper resistance). To replace it, retrain on your own alerts with `tools/train-triage/` (gen_corpus.py → label.py → train.py), replace `triage_model.bin`, pass `TestTriageEval18SafetyGate` (zero high-risk errors), and **rebuild the binary**. To use a different Laya checkpoint or custom questions, switch to the remote laya-serve form. See `docs/decision-model.md`.

### 6.2 Cloud AI analyzers (L2, optional)

"Add analyzer" hooks up any OpenAI-compatible endpoint (DeepSeek/Qwen/OpenAI/remote Ollama) to generate plain-language summaries, semantic tags, and severity downgrade suggestions for events (**down-only** — the AI never makes an alert more severe). L2 calls count against the **daily budget** (default 100/day, 0 = AI off); when the budget is exhausted it disables itself and emits a `budget_exhausted` event; consecutive failures trip the **circuit breaker** automatically, half-opening to probe after a cooldown.

### 6.3 AI ask / root-cause correlation / text rewrite / detection bridging (new in 2026-11)

- **AI ask** ("AI" in the notification center toolbar): query history in one sentence, e.g. "critical camera alerts from yesterday" — the AI translates the question into a filter (the parse is shown in full and can be reviewed before applying); **the model only sees the question and the list of sources, never the alert contents**.
- **Root-cause correlation** (the "root cause" icon in the toolbar): clusters recent alerts into probable-cause groups by time and source; each cluster gets a one-line most-likely cause (AI-annotated when a cloud LLM is configured, otherwise an algorithmic summary). Read-only analysis.
- **AI text rewrite** (Settings → AI & budget, off by default): before delivery the AI rewrites the notification text to be concise and actionable; only the title/body change, **the original notification is kept forever**, and AI failures fall back to the template text automatically.
- **Detection-bridging preset** (Settings → System & retention → HTTP tagging services → "New from preset"): any HTTP service speaking MiBeeBell's tagging contract (e.g. the NVR's AI detection) can inject its detection-result tags into notifications.

**Recommended cadence**: run triage annotations for a few days → get familiar with the data via AI ask / root-cause correlation → enable text rewrite when useful (no AI output ever suppresses, merges or reroutes alerts).

---

## 7. Channels and Routing Rules in Depth

### 7.1 Built-in message channels (30 kinds including the experimental ClawBot; 31 registered types including the bell-forward federation reporter)

| Category | Channel | Key configuration |
|---|---|---|
| IM robots | Feishu robot | webhook URL; supports signature/keyword verification |
| | WeCom robot | webhook URL |
| | DingTalk robot | webhook URL; supports signing/keywords |
| | Slack / Discord | webhook URL |
| | Telegram | bot token + chat_id |
| | Line | channel token |
| | QQ Bot | app_id + secret (QR scan binding fills them in); group group_openid / direct openid (not a QQ number) |
| | Matrix | homeserver + access token + room_id; idempotent txnId |
| Push | Bark / ntfy / PushOver / Gotify | credentials for the corresponding service |
| | Home Assistant | long-lived access token + service + target entity |
| Email | SMTP | host/port/account/recipients; **mailbox pool**: `accounts_json` with N sender mailboxes (per-mailbox hour/day/month quotas, batch min-interval) and `per_recipient_per_hour` for per-recipient frequency — see [mail-design.md](../en/mail-design.md) |
| Voice & SMS | Twilio / Twilio Voice | SID + numbers; voice speaks the title and body via TwiML `<Say>` |
| | Aliyun SMS (plugin) / Tencent Cloud SMS | AccessKey or TC3 signature + sign name + template (${content} variable) |
| Ticketing | PagerDuty / Opsgenie | routing/integration key |
| | GitHub / GitLab issues | auto-open an issue on failure; recovery searches the `[<dedup_key>]` marker and closes it |
| Enterprise app | WeCom / DingTalk / Feishu app | app credentials (app messages instead of a robot); DingTalk/Feishu tokens auto-refresh and retry once |
| | WeChat Mini Program subscription | template_id + data mapping; one authorization per message, tracked by openid×template_id |
| Universal | Webhook / MQTT out / Apprise bridge | any HTTP endpoint + optional HMAC signature; MQTT connect→publish→disconnect per message; Apprise `POST /notify/{key}` |
| Experimental | ClawBot (WeChat session channel) | bot_token (WeChat QR scan binding supported); 24-hour session window and ~10 replies per inbound message — **cannot cold-start, never the only channel**; see [channels.md](../en/channels.md) |

Credentials are encrypted at rest uniformly (stored `enc:`-encrypted when `crypto.key` is configured); API reads always return `***`, and leaving a field untouched while editing keeps the stored value. Each channel can have its own proxy, and the one-click test verifies it instantly. Paid channels (Twilio Voice, Tencent Cloud SMS, WeChat Mini Program subscription, etc.) can set `daily_budget_events` to cap daily sends; once reached, sends are skipped and audited for the day.

### 7.2 Routing rule fields

- **Match conditions**: source, event type (`type`), minimum severity (`severity_gte`), tags (`k=v, k2=v2`, every pair an exact equality) — all can be left empty to mean any. Each field shows **actual values from this instance** as one-click chips plus exact-match/empty semantics, so you never have to guess names; when no channel exists yet, a "Create a channel" shortcut takes you straight there;
- **Condition expression** (advanced, collapsible): a boolean condition that must hold **together with** the fields above for a match, e.g. `zone = lab and severity >= warning`, `zone in (lab, office)`, `type =~ "health\..*" and not camera_name = front-yard`, `disk_pct > 90`. Supports and/or/not with parentheses; a bare word is a tag key, and source/type/severity/source_ref/title/body reference event fields directly; `=~` is a full-match regex; `>` `<` etc. compare severity by level and other fields numerically. Validated live as you type — errors mark the **offending character position** inline, and the backend validates again on save (invalid expressions are rejected; existing invalid rules take no part in routing);
- **Hit preview**: while editing, automatically dry-runs against recent events. A plain-language header explains that all filled conditions are ANDed, empty fields are ignored, and lower priority numbers match first, together with a live sentence of the current selector. Below it shows how many match, how many this rule would **take over** at its current priority (and which rule they would otherwise go to), how many are kept by higher-precedence rules, plus recent hit samples. A steady "0 matched" usually means a source/type spelling error; "all kept by higher-precedence rules" means the priority number should be smaller;
- **Target channels**: check as many as you like; notifications are delivered to the channels in parallel;
- **Cooldown/dedup window**: in seconds; cooldown is tracked per "rule × device" — different devices under the same rule never suppress one another, and after a restart only the cooldown windows left by the previous process carry over;
- **Escalation**: `Escalate after` + `Escalate to` (another set of channels);
- **Sustained points**: the rule's L0 N value (default 1 = fire on the first point; raise N for sustained debouncing);
- **Recovery notification** (default on): whether to send the paired "Resolved" when a fault recovers (the push starts with ✅【已恢复】 — a literal "resolved" prefix — and arrives at normal priority; if this fault already triggered escalation, the recovery also goes to the escalate-to channels, closing the PagerDuty/Opsgenie incidents);
- **Priority**: the smaller the number, the earlier it matches; an event goes to the first matching rule only.

The silence manager (maintenance windows) uses the same match syntax, and creating one likewise shows a live count of "M of the last N events would be silenced".

### 7.3 Channel type picker: foldable categories and QR onboarding

When you click **New channel** on the Channels page, the type picker shows the 31 registered types in seven categories: by default only category headers and counts are shown — click a category header to expand or collapse it, or use **Expand all / Collapse all** in the top-right corner. The search box matches names, identifiers and descriptions across all categories and automatically expands the matching categories while hiding unrelated ones.

![Channel type picker: categories folded by default](../images/channels-picker-folded.webp)

![Channel type picker: "Messaging" expanded](../images/channels-picker-expanded.webp)

The QQ official bot (`qqbot`) and WeChat ClawBot (`clawbot`, experimental) support **QR onboarding**: open the matching channel form and click **Scan with QQ** or **Scan with WeChat**. The QR code is generated server-side while the platform status is polled; once confirmed, credentials are written into the channel automatically and never echoed in responses or logs. The QQ bot receives AppID/Secret and the user openid; ClawBot follows the iLink protocol and stores `bot_token`, `ilink_bot_id`, `baseurl` and `ilink_user_id` — see [channels.md](channels.md) for the fields and protocol details.

![ClawBot WeChat QR onboarding (QR and link redacted)](../images/channels-qr-clawbot.webp)

![QQ official bot QR onboarding (QR and link redacted)](../images/channels-qr-qqbot.webp)

> **ClawBot caveat**: it is the only channel that cannot cold-start — after binding you must first message the bot in WeChat to open the 24-hour reply window (about 10 replies per inbound message) before notifications can be sent; until then, **Send test** explicitly tells you to message the bot first. For unattended alerting always pair it with a real push channel such as a Feishu robot or the QQ official bot.

### 7.4 Connecting MiBeeNvr and MiBeeSteward

MiBeeBell is the unified alert hub of the MiBee ecosystem; MiBeeNvr and MiBeeSteward both connect through **dedicated ingest tokens**, and each keeps its own `source` so routing rules can separate them even when several sources share one Bell instance:

1. **Settings → Ingest & tokens → New token**: create one token each for `mibee-nvr` and `mibee-steward`, with the default source set to `mibee-nvr` / `mibee-steward` and protocols kept at `webhook` (both the MiBee envelope and the standard alert envelope are decoded by this protocol). The full token is shown only once at creation; the card keeps only `***last4`;
2. **NVR side**: Settings → Notifications → enable alert notifications, add a sink with URL `http://<bell-host>:9080/hook` and the NVR token, and leave event types empty to receive everything; save and restart the NVR once as prompted so the notification configuration takes effect — see [integrations/mibeenvr.md](integrations/mibeenvr.md);
3. **Steward side**: Settings → Notification settings → Create channel (type Webhook, URL `http://<bell-host>:9080/hook/<steward-token>`, payload format **standard alert envelope**, source identifier `mibee-steward`), then under **Notification rules** create one rule per event type pointing at this channel for all 12 event types: device lost/recovered, device added/changed, new device session/new listening port, probe failed/recovered, collector offline/recovered, quality degraded/recovered — see [integrations/steward.md](integrations/steward.md);
4. **Bell side**: on the Rules page create rules by source/type (smaller priority numbers match first; an event uses only the first matching rule), for example `nvr-camera-offline`, `nvr-motion`, `steward-device-lost`, `steward-probe-failed`, and keep `setup-default` as the fallback.

![Ingest & tokens: dedicated tokens for NVR and Steward](../images/settings-ingest-tokens.webp)

![Rules page: NVR and Steward routing packs](../images/rules-routing-pack.webp)

Once both sources are flowing, click **Send test** on a Bell channel card, or use "Test" on the NVR Settings → Notifications sink / Steward Settings → Notification settings → channel row. Acceptance is seeing notifications from `mibee-nvr` / `mibee-steward` in the Notification Center with a per-channel delivery breakdown.

---

## 8. Day-to-Day Operations

### 8.1 Where the data is and how to back it up

All data lives in two places: the **config file** (config.yaml — channels/rules are written back automatically by the settings pages) and the **SQLite database** (default `mibee-bell.db` — event/notification/delivery records). Backup = copy those two away. On the fnOS app both live in the app data directory and are kept automatically across upgrades.

Back up with file-level snapshots during quiet hours (SQLite is a single file — a plain cp works; for long-running instances, stop the service first or use `sqlite3 .backup`). Retention (events 30 days / notifications 90 days / deliveries 30 days — all adjustable, "0" = forever) is pruned automatically as it expires. On top of that, `stale_sources` (default 30 days) deletes entire sources that have no ingest token and no notifications for the window — the dynamic cleanup for dead data sources.

### 8.2 Upgrading

- **fnOS**: upgrade straight from the App Center; data is kept;
- **Binary**: stop the service → replace the executable → start. Database migrations run automatically at startup (additive only); back up as usual beforehand;
- **Cross-version notes**: during v0.x, check the Breaking section of the release notes before upgrading; missing config keys fall back to defaults automatically — no manual merging needed.

For detailed steps and rollback methods see [upgrade.md](upgrade.md).

### 8.3 Monitoring MiBeeBell itself

- `GET /healthz`: liveness + version;
- `GET /metrics`: Prometheus metrics (counts per pipeline gate, channel delivery successes/failures, AI breaker state, etc.);
- OpenTelemetry: Settings → Ingest & tokens → Observability — OTLP export of end-to-end traces (off by default).

---

## 9. FAQ

**Q: What if I forget the admin password?**
Run `./mibee-bell hash-password` on the server (enter the new password when prompted), put the resulting bcrypt hash into `auth.password_hash` in the config file, and restart.

**Q: A notification did not go out?**
Check in order: ① does the notification exist in the notification center — if not, the source never arrived; check the ingest method and the token (an event that is stored but never notified is also commonly caused by matching no rule — confirm on the Rules page that a matching rule exists and is enabled); ② the notification exists but the channel did not receive it — open the notification and look at the failure reason in the **delivery breakdown**; ③ check the channel's health on the Channels page and send a test; ④ confirm the channel toggle is on.

**Q: Too many notifications / too noisy?**
Raise the rule's cooldown seconds; for flappy sources set the rule's sustained points above 3; use a nightly silence window; for repeated noise, use the "Silence" button on the notification to silence its dedup key in one click.

**Q: Does upgrading on fnOS lose data?**
No. Data and config live in the app data directory and survive upgrades; to migrate, copy the whole data directory.

**Q: Which platforms/architectures are supported?**
A single dependency-free binary: Linux (amd64 / arm64 / armv6 — runs on a Raspberry Pi), Windows, Docker; the native fnOS package comes in arm64 and x86.

**Q: Why is there no multi-user / permission system?**
MiBeeBell is positioned as an **infrastructure component** (a single-admin model, like the NVR), not a multi-user SaaS. Hosts such as the fnOS gateway have their own user systems; MiBeeBell only exposes a controlled notification interface to them.

**Q: Will the AI swallow my alerts?**
Not by default — the AI only summarizes, tags, and suggests triage; even a fully dead AI leaves alerts flowing (just without summaries). There is no AI gate: AI can never suppress, merge or reroute an alert.

---

## 10. Troubleshooting Quick Reference

| Symptom | Most likely | Fix |
|---|---|---|
| Channel test keeps failing | Wrong webhook URL/credentials; network unreachable | Read the error on the Channels page; for proxied channels check the proxy configuration |
| Events arrive but never notify | No rule matched; or the warning was filtered by the L0 sustained-points gate (it appeared only once) | Confirm the match conditions on the Rules page; set that rule's sustained points to 1 to probe |
| Same alert received repeatedly | Dedup key inconsistent (the sender uses a different source_ref each time) | Fix source_ref on the sending side, or pass `dedup_key` explicitly |
| Recovery events do not pair | The `resolved` event's dedup_key differs from the fault side | Both sides must use the same key |
| Web opens but every API call returns 403 setup_required | Fresh install with no admin password set yet | Open the web home page and set one as guided, or use the CLI `hash-password` |
| Login keeps failing | Wrong password; or repeated failures tripped the lockout | Double-check the password; wait out the 15-minute lockout and retry |
| SSE / live graph frozen | A reverse proxy is buffering the event stream | Disable buffering for that path on the proxy (`X-Accel-Buffering: off`) |
| AI summaries vanish | L2 budget exhausted or the breaker is open | Settings → AI & budget → check the AI runtime health card for the cause; the alerts themselves are unaffected |

---

MiBeeBell is open source under AGPL-3.0. This manual ships with each release; the Markdown original is also available in the release attachments, and a web version with screenshots and per-section tutorials is on the official documentation site.
