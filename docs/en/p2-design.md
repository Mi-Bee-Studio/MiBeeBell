# P2 Design Discussion Draft: Per-Person Subscription Routing · Multi-Bell Federation · PWA Push (for review)

[中文](../p2-design.md) | **English**

> Status: **discussion draft** — all three directions are candidate v1.0 big-ticket items (the README roadmap's "per-person routing, multi-Bell federation" plus web-side offline push). This document presents each one's motivation, proposal, and phasing so the owner can decide what to keep and in what order. Every "recommendation" is a discussion baseline, not a decision; each direction ends with the open questions that need an owner ruling.
>
> The three share one convergence point: **the "person" as the delivery target** (subscriptions = person × dimension of interest × quiet hours; federation = the "person" from the site's viewpoint; PWA push = the person's browser device). Per-person subscription is the foundation — land it first, and the other two directly reap the dividend.

## 0. Current baseline (every proposal builds on these shipped capabilities)

| Capability | Current state | Relation to this draft |
|---|---|---|
| Rule routing | One rule picked per event (priority + expression `match.expr`); gates (dedup/cooldown/silence/L0) all at rule level | The subscription layer is designed as **fan-out after the gates**; pipeline semantics untouched |
| Selector | `match` (source/type/tags/severity_gte) + condition expression, shared by rules and silences | A subscription's "what to watch" reuses the very same selector |
| Match preview | `POST /api/v1/rules/preview` dry run against recent events + priority simulation | Subscription previews and federation forwarding-rule tuning reuse it directly |
| Channel adapters | 17 types + generic webhook (ADR-008: one channel, one file); outbound proxy / rate limiting / audit centralized in dispatch | A person's delivery destinations and federation forwarding both **reuse channel adapters** — no new protocol written |
| mesh HA | 2–5 all-active nodes within one admin domain (ADR-029); silence sync + claim-based mutual exclusion | Federation is **cross-admin-domain** collaboration, orthogonal to and stackable with mesh (already reserved in mesh.md §4) |
| Multi-tenant access | Domains separated by source (multi-tenant.md); single admin (ADR-015 — per-person routing deferred to v1.0, i.e. this draft) | Subscriptions introduce no account system (ADR-010 red line) |
| Daily digest | Direct channel send, duplicate-send protection, hot reload | Personal digests / federation site digests reuse the same infrastructure |
| Heartbeat / health check | Token heartbeat monitoring + channel health check | Federation links (forwarding channels) and subscription destination health are backstopped by both |

---

## 1. Per-person subscription routing (notification → who receives what)

### 1.1 Motivation

Today the "person" is hard-coded into channel configuration: the night-shift watcher wants "lab-zone error+ only", the elder at home wants only "someone at the front door", the manager wants critical only — every dimension of interest requires one rule + one dedicated channel, so **N people × M dimensions = a combinatorial explosion of rules** (once expressions landed you can write it, but it maintains poorly: changing one person's watch zone means touching rules). Rules answer "**should this event alert at all**" (including aggregation / escalation / debouncing); subscriptions answer "**who receives it, in what form**" — separate the two layers and each evolves on its own.

### 1.2 Proposal (recommended: B, a subscription layer)

Two integration routes:

- **Option A (channel-shaped; not recommended as the main approach)**: make the "person" a kind of channel. Zero pipeline changes, but the combinatorial explosion survives intact, and one person's multi-dimension interests need several channel copies.
- **Option B (subscription layer; recommended)**: add `subscriptions` (person × selector × preferences), attached at the fan-out point **after every gate has passed and the notification exists**:

```
event → rule routing → gates (dedup/cooldown/silence/L0/AI gate) → notification
                                                                  ↓ fan-out at the dispatch layer
                              subscription table: [Alice · expr: zone=lab and severity>=error · ntfy topic]
                                                  [Bob · source=mibee-nvr · severity>=critical · email]
                                                  [Carol · match: tags.zone=front-door · webpush (this device)]
                              + per subscription: quiet hours / language / whether resolved is received
```

Key design decisions (discussion baseline):

1. **Gate semantics unchanged**: dedup/cooldown/L0 stay at notification level (once one notification exists it fans out per subscription, one copy per person). Debouncing is not repeated in the subscription layer — for the same alert, A may be inside the cooldown window while B sees it for the first time; both should receive it (gates govern "harassment frequency", subscriptions govern "audience").
2. **Selector reuse**: a subscription's selector is the same `match`+`expr` as rules/silences; the subscription editor reuses the rule editor's live validation and match preview (`/rules/preview` with priority omitted is pure-selector mode — the silence form already uses it).
3. **Delivery destinations reuse channel adapters**: a subscription's destination is declared as "channel type + the configuration that type needs" (ntfy topic / email / webpush endpoint / reference to an existing channel by name) — **no new adapters are written**; the "person" is not a new channel, it is a new organizing dimension over channels.
4. **quiet hours**: a do-not-disturb window per subscription (`HH:MM-HH:MM`, midnight-wrapping, reusing the silence-window parser); critical is exempt by default (can be turned off); during quiet hours, warning and below are **dropped by default, optionally folded into the next morning's personal digest instead** (digest infrastructure reused).
5. **ADR-010 red line**: no account system — a subscription is an admin-maintained record (name + contact + preferences), not a login identity. Personal self-service editing is deferred to M2 (behind PWA / read-only views; revisit when a lightweight user surface is actually needed).
6. **Boundary with rules**: rule `channels` semantics stay (the "broadcast plane": team groups, on-call groups); subscriptions are the "personal plane". A catch-all rule plus per-person narrowing subscriptions is the natural extension of the multi-tenant convention (the team default rule stays unchanged; each person adds one more narrowing layer on the slice they watch) — this pattern will be written back into multi-tenant.md.

### 1.3 Phasing

| Phase | Content | Notes |
|---|---|---|
| **M0** | `subscriptions` table + CRUD / hot reload; the dispatch fan-out point (notification → match subscriptions → deliver per destination, with deliveries recording the `subscription` dimension); quiet hours + critical exemption; a "Subscriptions" card in Settings (selector editing + match preview reused) | One backend fan-out point + one table; the UI reuses rule-editor components |
| **M1** | Personal digest (quiet-hours accumulation + daily subscription summary); escalate_to supporting subscriptions (escalation reaches the "person"); notification-center filter views by subscription / person | digest infrastructure reused |
| **M2 (long term)** | Self-service subscription surface (edit your own, read-only on others'); per-subscription language preference (render already supports per-sender lang, extended to subscriptions) | Touches the "lightweight user surface"; needs a separate owner ruling |

### 1.4 Open questions (need a ruling)

1. warning and below during quiet hours: drop, or accumulate into the next morning's digest? (recommended: accumulate; the default is switchable to drop)
2. Failure isolation of subscription fan-out: one person's ntfy being down must not affect others (dispatch is inherently isolated per destination — confirmation only, no ruling needed);
3. Free-quota channels (Bark / ntfy.sh rate limits) get amplified once fan-out per subscription happens — is per-person rate limiting needed in the subscription layer? (recommended: skip it in M0; rely on channel rate limiting as the backstop);
4. UI placement of subscriptions alongside existing `channels` (Settings page vs a separate tab).

---

## 2. Multi-Bell federation (cross-admin-domain collaboration)

### 2.1 Motivation and boundary

mesh (ADR-029) solves HA **within one admin domain**: fully autonomous same-config nodes, gossip networking, silence sync, claim-based mutual exclusion. Federation solves collaboration **between multiple admin domains**: the home NAS, the company server room, and the parents'-place Raspberry Pi each run their own Bell (own admin password / rules / channels), and you want — ① one central overview of all alerts; ② the center able to push silences down to member sites ("whole-family network upgrade — none of the three sites may make noise"); ③ the on-call person watching a single interface.

**One-sentence boundary: mesh = same-domain HA (all-active); federation = cross-domain collaboration (hub-spoke, fully autonomous members). The two stack.**

### 2.2 Proposal (recommended: M0 reuses ingest, almost zero new protocol)

The v1.0 federation column given in mesh.md §4 (rules/channels version-vector sync + aggregation) is the long-term complete state. What is recommended here is a **minimal starting path**, clarifying "what flows between federated sites":

```
member-site Bell (home) ──forward channel──▶ hub Bell (center)
member-site Bell (office) ──forward channel──▶       │
                                       the hub separates domains by source=bell-<site>
                                       rules / silences / digests … all existing capabilities as usual
```

1. **M0 = event aggregation, reusing the existing ingest**: the member site adds one **forwarding channel** (`bell-forward`: hub URL + an ingest token issued by the hub + optional severity floor / selector), and rules route the "needs reporting" events to it — on the member side it is just an ordinary channel adapter; the hub side needs **zero changes** (it is simply a webhook ingest arriving; `default_source=bell-home` naturally falls into the multi-tenant access convention, routing / filtering / silencing per source domain). The forwarding envelope carries the original event ID / site name / time, and the hub displays "from site X"; the envelope carries an `origin` marker against loops (the hub does not forward bell-* sources onward).
2. **Link health backstopped by existing capabilities**: forwarding channel dead = channel outage, caught by the channel health check; a whole member site going dark = the hub sets a **heartbeat monitoring timeout** on that site's token (the existing dead man's switch works as is — the "site heartbeat" is the federation edition of the dead man's switch).
3. **M1 = cross-site silences (the control plane begins)**: the hub can push silences down to member sites (reusing the silences broadcast semantics mesh already has, but crossing trust domains requires: TLS + an explicit accept policy — the member site configures "which sites' silences / which kinds of selectors to accept"). **Effective only when explicitly enabled**: cross-domain silencing is a high-risk operation (a mistake at the center silences someone else's alerts); off by default.
4. **Long term = the complete state**: rules/channels version-vector sync (same trust domain, e.g. home + office run by one person); retention policy for federation-aggregated events; cross-site escalation chains.
5. **Dedup semantics**: dedup/cooldown are **not shared** across sites (each pipeline independent, each debouncing on its own); what the hub sees is the member site's "already notified" slice, and the hub's own rules/silences apply independently. Duplication (the member site notified, and the hub notifies central on-call again) is avoided by the hub's routing design (e.g. routing only to a "central on-call" channel by default).

### 2.3 Phasing

| Phase | Content | Notes |
|---|---|---|
| **M0** | `bell-forward` forwarding channel adapter (envelope + loop prevention + optional filtering) + docs (hub = ingest token + multi-tenant convention) | About one adapter's worth of code; loose version requirements between member site and hub (an older hub can still receive) |
| **M1** | Cross-site silence push (TLS + accept policy, off by default) + a hub "sites" overview card (health / heartbeat status per source-site) | heartbeat monitoring + health check reused |
| **M2 (long term)** | rules version-vector sync, federated event retention, cross-site escalation | the original positioning of mesh.md §4 |

### 2.4 Open questions (need a ruling)

1. M0 forwarding filter granularity: a severity floor alone, or a full selector (recommended: full selector — direct reuse of match+expr, nearly the same implementation cost);
2. Do member sites report "events" or "notifications" (recommended: **post-notification events** — the member site has already debounced, so the hub is not re-bombed; scenarios needing the full event stream go to M2);
3. Whether to build cross-site silences at all (high-risk surface vs convenience; it can stop at M0/M1 while demand is observed);
4. Whether the hub needs a distinct deployment profile (e.g. more aggressive retention / more memory) — recommended: no distinction, same binary.

---

## 3. PWA push (offline notifications with the browser as the client)

### 3.1 Motivation and positioning

The web UI is already a responsive SPA, but **close the tab and nothing arrives**; ntfy/Bark require installing a third-party app or self-hosting a service; the Scout app is a full client but also needs installing. PWA push fills the gap with an **installation-free lightweight client**: open the phone browser once, add to home screen, enable notifications — from then on pushes arrive even offline, and a tap jumps straight to the event. It is the natural destination of per-person subscription ("my browser"), and the zero-install entry for the on-call person in a federation scenario.

### 3.2 The hard constraints, stated up front (ADR-004 perspective)

Standard Web Push (VAPID) relays through browser vendors' push services: **the server needs no vendor account / key whatsoever** (VAPID is self-signed), payloads are end-to-end encrypted per RFC 8291, and the push service sees ciphertext only — compatible with the spirit of ADR-004 ("zero cloud dependency = no dependence on an operator's cloud service / account"), though third-party public infrastructure does sit on the path, which must be acknowledged honestly. **The more practical hard constraint is HTTPS**: Web Push works only in secure contexts — pure-LAN HTTP (the current mainstream deployment shape) cannot use it. Phasing therefore splits by deployment shape:

- **LAN HTTP**: degrades to local notifications "while the page is open" (Notification API + SSE driven) — SSE already exists, only a front-end layer is missing; offline push keeps going through ntfy/Bark/Scout.
- **HTTPS (gateway / tunnel / public network)**: full Web Push (subscription management + offline push + notification actions).

### 3.3 Proposal

1. **M0 (front-end only, zero backend)**: PWA manifest + service worker + the "install to home screen" experience; local notifications while the page is open (SSE → Notification API, with configurable sound / quiet hours aligned with the subscription layer); mark-read / deep links (`#/history?event=`).
2. **M1 (Web Push as a channel)**:
   - VAPID key-pair generation / persistence (config encrypted section); a subscription-registration endpoint (browser `pushManager.subscribe` → reports endpoint+keys, stored as the webpush destination type of `subscriptions` — **attached under per-person subscription, no separate system**);
   - send side: RFC 8291 payload encryption + the Web Push protocol (pure Go, no new heavy dependency; rate limiting / retries / audit go through dispatch's existing mechanisms, treated as one more channel adapter);
   - notification click jumps back to the event detail; expired subscriptions cleaned up automatically (404/410).
3. **M2**: notification action buttons (mark read / silence this kind — `Notification.actions`, the SW intercepts and calls back the admin API); per-device grouping and subscription health checks (reusing the channelcheck approach); an iOS compatibility matrix tested on real devices (supported only from 16.4+ once added to the home screen).

### 3.4 Phasing comparison

| Phase | Prerequisite | Content |
|---|---|---|
| **M0** | none (HTTP is enough) | install experience + in-page real-time notifications |
| **M1** | HTTPS deployment profile confirmed | VAPID + subscription management + offline push (attached under per-person subscription) |
| **M2** | M1 shipped | notification actions, device health checks, iOS tested matrix |

### 3.4 Open questions (need a ruling)

1. **Deployment profile**: the remote-access shape of users (the owner included) — fnOS desktop-gateway HTTPS? a public domain? This directly decides M1's audience size and priority;
2. Division of labor with Scout's offline push (web = lightweight, install-free / always available; app = full features / deep vendor-channel integration — complementary, not mutually exclusive; writing it into both docs suffices);
3. VAPID key rotation strategy (rotation = every browser subscription is invalidated and must re-subscribe; default is no rotation + a note in the docs);
4. How far to take notification action buttons (recommended: M2 does "mark read" only; silencing actions are done in the app / web page).

---

## 4. Comparison of the three directions and recommended order

| Dimension | Per-person subscription | Multi-Bell federation | PWA push |
|---|---|---|---|
| User value | Direct (every person is interrupted correctly) | Multi-site owners / centralized on-call | Install-free offline notifications |
| Foundation reuse | **High** (selector / preview / channel adapters / digest all reused) | **Very high** (M0 ≈ one adapter + ingest convention) | Medium (M0 zero backend; M1 depends on the subscription layer + HTTPS) |
| New surface | One table + one fan-out point + one UI card | M0 one adapter; from M1 the trust surface grows | SW + VAPID + key management |
| Risk | Low (gate semantics untouched) | M0 low; cross-site silence high-risk (off by default) | Hard HTTPS constraint; platform differences |
| Independence | The converging foundation of all three | Decoupled from subscriptions, can proceed in parallel | M1 depends on subscriptions; M0 independent |

**Recommended order**: **per-person subscription (M0/M1) first** — the best foundation, the most direct value, and the destination model for the other two directions; **federation M0 in parallel or right behind** — the smallest footprint (one `bell-forward` adapter + docs), zero coupling with subscriptions; **PWA push M0 can be picked up along the way** (front-end only), with M1 scheduled after the deployment-profile ruling.

All three obey the standing red lines: ADR-004 (zero cloud dependency; PWA's boundary is honestly marked), ADR-009/036 (AI annotates only / intervenes under control; subscriptions and federation introduce no AI decision points), ADR-010 (no multi-tenancy / account system), and "duplicate notifications beat silence" (subscription fan-out / federation forwarding never swallow alerts — better over-notified than not notified).

---

## 5. Review checklist (the owner ticks item by item)

> **Review outcome (owner, 2026-11-09): all six items adopted as recommended** — subscription Option B first, federation M0 in parallel, PWA M1 deferred until an HTTPS deployment profile exists; implementation order "subscriptions → federation M0 → PWA M1".
>
> **Implementation status (2026-11-09, same day)**: subscriptions M0+M1 (PRs #43/#44), federation M0 (#45) and PWA M0 (#46) are merged to main; federation M1 (cross-site silences) and PWA M1 (offline push) are not started — see §2.3/§3.4 for their preconditions.

- [x] Per-person subscription takes Option B (subscription layer, fan-out after the gates)?
- [x] Quiet hours default to "warning and below accumulate into the next morning's digest; critical exempt"?
- [x] Federation M0 forwards "post-notification events" + full-selector filtering?
- [x] Cross-site silences (M1): build or not? Is off-by-default acceptable?
- [x] Does the prerequisite for PWA M1 (an HTTPS deployment profile) currently hold?
- [x] Order: subscriptions → federation M0 → PWA M1?
