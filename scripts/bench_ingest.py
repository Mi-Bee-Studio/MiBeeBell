#!/usr/bin/env python3
"""Single-node ingest capacity baseline for MiBeeBell (#126).

Posts MiBee internal-envelope events to /hook/<token> with keep-alive
connections and reports EPS + latency percentiles + error count. Use as a
repeatable baseline before/after pipeline changes; results are recorded in
docs/scalability.md.

Example:
  python3 scripts/bench_ingest.py --url http://127.0.0.1:19081 --token bench-token-0001 --concurrency 8 --duration 10
"""
import argparse
import http.client
import json
import threading
import time
import urllib.parse


def worker(base, tokens, duration, out, idx):
    u = urllib.parse.urlparse(base)
    nt = len(tokens)
    lat = []
    errors = 0
    conn = None
    end = time.time() + duration
    n = 0
    while time.time() < end:
        body = json.dumps({
            "type": "bench.ping", "severity": "info", "title": "bench",
            "body": "loadgen", "source_ref": f"worker-{idx}-{n}",
            "dedup_key": f"bench/{idx}/{n}",
        })
        t0 = time.perf_counter()
        try:
            if conn is None:
                conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=10)
            tok = tokens[(idx * 7919 + n) % nt]
            path = f"/hook/{urllib.parse.quote(tok)}"
            conn.request("POST", path, body, {"Content-Type": "application/json"})
            resp = conn.getresponse()
            resp.read()
            if resp.status // 100 != 2:
                errors += 1
        except Exception:
            errors += 1
            try:
                if conn is not None:
                    conn.close()
            except Exception:
                pass
            conn = None
        lat.append((time.perf_counter() - t0) * 1000.0)
        n += 1
    if conn is not None:
        conn.close()
    out[idx] = (lat, errors, n)


def pct(sorted_lat, p):
    if not sorted_lat:
        return 0.0
    k = min(len(sorted_lat) - 1, int(round((p / 100.0) * (len(sorted_lat) - 1))))
    return sorted_lat[k]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default="http://127.0.0.1:9080")
    ap.add_argument("--token", required=True, help="token or comma-separated token list")
    ap.add_argument("--concurrency", type=int, default=8)
    ap.add_argument("--duration", type=float, default=10.0)
    args = ap.parse_args()
    tokens = [t.strip() for t in args.token.split(",") if t.strip()]
    out = [None] * args.concurrency
    threads = [threading.Thread(target=worker, args=(args.url, tokens, args.duration, out, i))
               for i in range(args.concurrency)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    elapsed = args.duration
    lat = []
    errors = 0
    total = 0
    for item in out:
        if not item:
            continue
        lat.extend(item[0])
        errors += item[1]
        total += item[2]
    lat.sort()
    ok = total - errors
    result = {
        "endpoint": args.url.rstrip("/") + "/hook/<token>",
        "concurrency": args.concurrency,
        "duration_s": round(elapsed, 2),
        "requests": total,
        "ok": ok,
        "errors": errors,
        "eps": round(ok / elapsed, 1),
        "latency_ms": {
            "p50": round(pct(lat, 50), 2),
            "p95": round(pct(lat, 95), 2),
            "p99": round(pct(lat, 99), 2),
            "max": round(lat[-1], 2) if lat else 0.0,
        },
    }
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()