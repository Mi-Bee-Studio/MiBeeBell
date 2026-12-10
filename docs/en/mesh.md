# HA mesh design (ADR-029): the alerting center itself must not die

[中文](../mesh.md) | **English**

> **Status (2026-10-23): v0.2 M6 has landed and passed real-machine acceptance with two instances** (two real nodes: mutual exclusion ✓ / kill-the-primary takeover ✓ / node_down notification delivered after the 30s grace period ✓ / single-instance RSS ~15–21MB). The rest of this file is retained as design rationale.
> Owner's requirement (2026-10-23): "This kind of alert-notification thing must not die." — A single-point Bell death = silence for the whole ecosystem, the nastiest failure mode an alerting system can have (silent death; the self-referential version of "largest blast radius" in survey §3.4).

## 0. Design stance

1. **Single-node mode remains a first-class citizen**: an empty `mesh:` config section = single node, zero extra dependencies (Raspberry Pi users stay unburdened).
2. The goal is "**any one node dies, notifications continue**", not "zero duplicates".
3. **Duplicate notifications beat silence**: in a partition/takeover window, double-send rather than ever drop — the correct trade-off for the alerting domain, ranked alongside the README threat model.
4. No etcd/raft-style heavy infrastructure: single-machine SQLite + gossip networking, true to the ecosystem's genes (CGO-free, runs on a Raspberry Pi).

## 1. Topology: all-active with no primary (active-active mesh)

```mermaid
flowchart TB
    subgraph sources[Event sources · multicast ingest]
        NVR[MiBeeNvr] -- "MQTT is naturally multi-subscriber<br/>(published once, received by every node)" --> B1 & B2 & B3
        STE[MiBeeSteward / any webhook] -- "the caller configures 2+ Bell endpoints" --> B1 & B2
    end
    subgraph mesh[Mesh of 2–5 nodes · memberlist SWIM gossip]
        B1[Bell A home server<br/>full pipeline+SQLite] <-. heartbeat/claim/silences sync .-> B2[Bell B NAS<br/>full pipeline+SQLite]
        B2 <-.-> B3[Bell C VPS<br/>full pipeline+SQLite]
    end
    B1 & B2 & B3 --> CH[independent channel config per node<br/>(any live node can notify)]
```

- 2–5 nodes (home server / NAS / VPS / Raspberry Pi), **every node fully autonomous**: full pipeline + its own SQLite + its own channel config — there is no "primary node" concept.
- Ingest is naturally multicast: MQTT is pub/sub, the NVR publishes once and every node receives; for webhook-style sources, simply point the caller (e.g. Steward notification rules) at 2+ Bell endpoints — no single point of failure.

## 2. The claim protocol (cross-node notification uniqueness)

Every node receives every event and runs the pipeline; **the right to notify is contested through claims**:

1. Before a node sends a notification, it broadcasts `claim{dedup_key, node, lease=90s}` to the mesh;
2. Other nodes that receive a valid lease → store only, do not deliver (deliveries records `skipped:mesh_claim`);
3. The lease expires with no `sent` confirmation → the remaining nodes take over delivery (**notification self-healing when a node dies**);
4. claim/sent state is in-memory: a node restart re-sends at most one notification (same philosophy as the dedup window, not persisted).

## 3. Dead man's switch

- Inter-node heartbeats: memberlist SWIM (defaults: 1s probe / 5s suspicion / second confirmation).
- A peer confirmed dead → the survivors emit a **`bell.node_down` (critical)** event through their own channels; recovery emits `bell.node_up` (info) — "the watchdogs bite each other".
- False-positive suppression: node_down is delayed 30s and requires corroboration from a second peer (when both sides of a network partition are alive, neither falsely accuses the other).
- **Total-blackout fallback** (the mesh itself fully down): add a scheduled probe task to an external monitoring service (the dead man's switch three-metric precedent), alerting through an independent channel; client-side direct detection is listed for v0.3.

## 4. Data consistency tiers (what does not sync decides whether the mesh is just for show)

| Data | v0.2 mesh | v1.0 federation |
|---|---|---|
| **silences** | **Must sync** (not syncing = broken silences: node A is silent, node B sends anyway) | Same |
| rules / channels | Independent per node + **drift detection** (UI warning on divergence + built-in node alerting) | Version-vector sync |
| events / deliveries | Retained independently per node (sharded history is tolerable; the `events.node` column marks the handling node) | Federated aggregation (home nodes → center), optional |

## 5. Failure matrix

| Failure | Behavior |
|---|---|
| Single node dies | Events still received (multicast ingest); when the claim lease expires, the remaining nodes take over unfinished notifications; node_down alert |
| Network partition | Both sides deliver independently (**duplicates beat silence**) + the two-peer corroboration mechanism suppresses node_down false positives |
| All nodes die | External watchdog fallback alerting |
| Single-node SQLite corruption | Node autonomy: the other nodes are unaffected; the corrupted node recovers from an external cold backup |
| Mesh misconfiguration (island) | node_down hint within 30s (a silently islanded multi-node mesh is more noticeable than a silent single machine) |

## 6. Dependencies and v0.1 reservations

- **memberlist** (hashicorp, MIT, pure Go and CGO-free, a SWIM implementation) — passed dependency admission (quality.md §5: license compatibility + active maintenance + necessity).
- v0.1 already reserved: the `events.node` field; the config `mesh:` section. **Implemented in v0.2 M6**: memberlist networking (self-probing the UDP port, avoiding OS-reserved ranges) + heartbeats (self-echo filtering — gossip loops your own membership information back, and without filtering you would send node_down to yourself) + node_down/up (30s grace against partition false positives) + claim leases (90s; a gate check before delivery, broadcast after grant, `skipped:mesh_claim` recorded when another node holds a valid lease) + silences sync (upsert/delete keyed by content + a join snapshot) + the `/api/v1/mesh` observation endpoint.
- Field-test lesson: memberlist callbacks (NotifyMsg/NotifyJoin) run on a goroutine that holds an internal lock; calling Members/SendBestEffort synchronously inside the callback deadlocks — dispatch everything asynchronously.
- Phasing: **v1.0** (version-vector sync of rules/channels + federated aggregation).
