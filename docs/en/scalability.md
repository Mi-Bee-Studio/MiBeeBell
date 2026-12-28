# Capacity baseline and scale-out roadmap (v0.3, #126)

Measured 2026-12-29 on a single-node WSL2 Linux build (Go binary + SQLite WAL) with `scripts/bench_ingest.py` posting internal-envelope events to `/hook/{token}` across 512 tokens (to stay outside the intentional per-token 5/s guard) and no matching rule (ingress + persistence ceiling):

| Concurrency | Requests | Throughput | P50 | P95 | P99 | RSS after |
|---:|---:|---:|---:|---:|---:|---:|
| 8  | 33,026 | ~4,128 EPS | 1.81 ms | 3.44 ms | 4.40 ms | ~42 MB |
| 32 | 33,210 | ~4,151 EPS | 7.23 ms | 14.48 ms | 18.51 ms | ~42 MB |

The plateau is the SQLite single-writer connection (WAL) while `runner.Handle` is serialized by `runMu`; in-process gate maps, the 1024-entry event bus, the per-token 5/s limiter and the 512-event SSE ring are the other documented limits. Roadmap: **L1** single-node SQLite (today) → **L2** shared-state interface + mesh-aware gates + concurrent pipeline workers → **L3** cross-site federation hub-spoke (M0/M1) → **L4** Postgres driver/migrations + externalized TTL/LRU gate state. All stages preserve zero-cloud-dependency, always-on L0 gates and "AI never gates".
