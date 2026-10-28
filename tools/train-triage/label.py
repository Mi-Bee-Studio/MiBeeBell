#!/usr/bin/env python3
"""Teacher-label the corpus with laya-serve (Bell's default triage question).

Runs against the LAN inference host (mini laya-serve, POST /predict). The
payload mirrors internal/ai/decision.go's production request exactly —
default (B-criteria) question, model pin "multilingual". Labels below
--min-conf are kept but flagged, so train.py can filter.

Usage: label.py [--min-conf 0.45] [--limit N]
Reads corpus.jsonl, writes labeled.jsonl (resume-safe: skips ids already done).
"""
import argparse
import json
import time
import urllib.request

URL = "http://127.0.0.1:8090/predict"
INSTR = "这条告警更接近哪种情况？（网络摄像头场景：光影变化/树影摆动常为误报；真实离线/断流为需关注）"
CRITERIA = {
    "likely_false_alarm": "仅光影变化、树影、雨雪、画面噪点等环境干扰，画面中无真实人员",
    "normal_fluctuation": "短暂抖动，历史上自动恢复，无需打扰",
    "needs_attention": "真实故障、持续离线、断流、断网；画面中出现真实人员活动或疑似入侵",
}


def render(s: dict) -> str:
    # MUST match internal/ai/embedded analyzer's input rendering
    return " ".join([s["source"], s["type"], s["severity"], s["title"], s["body"]])


def ask(s: dict) -> dict:
    payload = {
        "state": {"source": s["source"], "type": s["type"], "severity": s["severity"],
                  "title": s["title"], "body": s["body"], "source_ref": "", "dedup_count": 0},
        "questions": {"triage": {"type": "choice", "instructions": INSTR,
                                 "criteria": CRITERIA}},
        "model": "multilingual",
    }
    req = urllib.request.Request(URL, json.dumps(payload).encode(),
                                 {"Content-Type": "application/json"})
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=120) as r:
                out = json.load(r)
            return out["answers"]["triage"]
        except Exception:
            if attempt == 2:
                raise
            time.sleep(2 + attempt * 5)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--min-conf", type=float, default=0.45)
    ap.add_argument("--limit", type=int, default=0)
    args = ap.parse_args()

    samples = [json.loads(l) for l in open("corpus.jsonl", encoding="utf-8")]
    if args.limit:
        samples = samples[: args.limit]

    done = {}
    try:
        for line in open("labeled.jsonl", encoding="utf-8"):
            r = json.loads(line)
            done[r["key"]] = r
    except FileNotFoundError:
        pass

    out = open("labeled.jsonl", "a", encoding="utf-8")
    t0 = time.time()
    for i, s in enumerate(samples):
        key = render(s)
        if key in done:
            continue
        ans = ask(s)
        rec = {"key": key, "choice": ans["choice"], "confidence": ans["confidence"],
               "abstention": bool(ans.get("abstention", False))}
        out.write(json.dumps(rec, ensure_ascii=False) + "\n")
        out.flush()
        done[key] = rec
        if (i + 1) % 25 == 0:
            rate = (i + 1) / (time.time() - t0)
            print(f"{i+1}/{len(samples)} ({rate:.1f}/s eta {(len(samples)-i-1)/rate/60:.0f}m)", flush=True)
    kept = sum(1 for r in done.values()
               if not r["abstention"] and r["confidence"] >= args.min_conf)
    print(f"labeled={len(done)} kept(>={args.min_conf})={kept}")


if __name__ == "__main__":
    main()
