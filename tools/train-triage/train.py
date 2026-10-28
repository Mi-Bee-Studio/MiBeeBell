#!/usr/bin/env python3
"""Train the embedded triage student model on teacher labels.

Pure numpy multinomial logistic regression over hashed n-gram features —
the same feature scheme internal/ai/embedded implements in Go (FNV-1a →
2^17 buckets; word uni+bigrams, char 3+4-grams). Exported artifact is
triage_model.bin consumed via go:embed; meta.json records held-out
agreement with the teacher for docs.

Input rendering MUST stay identical to label.py / the Go analyzer.
"""
import argparse
import json
import random

import numpy as np

CLASSES = ["likely_false_alarm", "normal_fluctuation", "needs_attention"]
BUCKETS = 1 << 17  # 131072 — must match Go
MASK = BUCKETS - 1
FNV_OFFSET = 0x811C9DC5
FNV_PRIME = 0x01000193


def fnv1a(data: bytes) -> int:
    h = FNV_OFFSET
    for b in data:
        h = ((h ^ b) * FNV_PRIME) & 0xFFFFFFFF
    return h


def features(text: str):
    feats = []
    words = text.split()
    feats.extend(words)
    feats.extend(f"{a}_{b}" for a, b in zip(words, words[1:]))
    flat = text.replace(" ", "")
    feats.extend(flat[i:i + 3] for i in range(len(flat) - 2))
    feats.extend(flat[i:i + 4] for i in range(len(flat) - 3))
    return feats


def vec(text: str) -> list:
    return [fnv1a(f.encode("utf-8")) & MASK for f in features(text)]


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--min-conf", type=float, default=0.45)
    ap.add_argument("--epochs", type=int, default=25)
    ap.add_argument("--lr", type=float, default=0.4)
    ap.add_argument("--l2", type=float, default=1e-5)
    args = ap.parse_args()

    random.seed(20261028)
    np.random.seed(20261028)

    data = []
    for line in open("labeled.jsonl", encoding="utf-8"):
        r = json.loads(line)
        if r.get("abstention") or r["confidence"] < args.min_conf:
            continue
        if r["choice"] not in CLASSES:
            continue
        # weighted distillation: the teacher's calibrated confidence scales
        # each sample — its wishy-washy boundary contributes little
        data.append((vec(r["key"]), CLASSES.index(r["choice"]), r["confidence"]))
    try:
        for line in open("anchors.jsonl", encoding="utf-8"):
            a = json.loads(line)
            data.append((vec(a["key"]), CLASSES.index(a["choice"]), 1.5))
    except FileNotFoundError:
        pass
    if len(data) < 100:
        raise SystemExit(f"too few samples: {len(data)}")
    random.shuffle(data)

    # stratified 10% holdout
    by_cls = {}
    for x, y, w in data:
        by_cls.setdefault(y, []).append((x, y, w))
    train, held = [], []
    for y, items in by_cls.items():
        cut = max(1, len(items) // 10)
        held.extend(items[:cut])  # heldout metric stays plain accuracy
        train.extend(items[cut:])

    W = np.zeros((3, BUCKETS), dtype=np.float64)
    b = np.zeros(3, dtype=np.float64)
    gW = np.ones_like(W) * 1e-8
    gb = np.ones_like(b) * 1e-8

    def softmax(z):
        z = z - z.max()
        e = np.exp(z)
        return e / e.sum()

    for epoch in range(args.epochs):
        random.shuffle(train)
        loss = 0.0
        for x, y, w in train:
            idx = np.unique(np.asarray(x, dtype=np.int64))
            logits = W[:, idx].sum(axis=1) + b
            p = softmax(logits)
            loss -= np.log(max(p[y], 1e-12))
            g = p.copy()
            g[y] -= w  # weighted: gradient scaled by sample weight
            for j in range(3):
                gW[j, idx] += g[j] * g[j]
                W[j, idx] -= args.lr * (g[j] + args.l2 * W[j, idx]) / np.sqrt(gW[j, idx])
                gb[j] += g[j] * g[j]
                b[j] -= args.lr * g[j] / np.sqrt(gb[j])
        if epoch % 5 == 4:
            print(f"epoch {epoch + 1}: loss/sample {loss / len(train):.4f}", flush=True)

    # held-out agreement with the teacher
    ok = 0
    confs = []
    for x, y, _w in held:
        idx = np.unique(np.asarray(x, dtype=np.int64))
        p = softmax(W[:, idx].sum(axis=1) + b)
        if int(p.argmax()) == y:
            ok += 1
        confs.append(float(p.max()))
    agree = ok / len(held)

    per_class = {}
    for y, name in enumerate(CLASSES):
        items = [(x, yy, _w) for x, yy, _w in held if yy == y]
        c = sum(1 for x, yy, _w in items
                if int(softmax(W[:, np.unique(np.asarray(x, dtype=np.int64))].sum(axis=1) + b).argmax()) == y)
        per_class[name] = f"{c}/{len(items)}"

    header = b"BTR1" + BUCKETS.to_bytes(4, "little") + len(CLASSES).to_bytes(4, "little")
    with open("triage_model.bin", "wb") as f:
        f.write(header)
        f.write(b.astype(np.float32).tobytes())
        f.write(W.astype(np.float32).tobytes())

    meta = {"train_n": len(train), "held_n": len(held), "agreement": round(agree, 4),
            "per_class": per_class, "buckets": BUCKETS, "min_conf": args.min_conf,
            "held_conf_p10": round(float(np.percentile(confs, 10)), 3),
            "held_conf_median": round(float(np.median(confs)), 3)}
    json.dump(meta, open("meta.json", "w", encoding="utf-8"), ensure_ascii=False, indent=1)
    print(json.dumps(meta, ensure_ascii=False))


if __name__ == "__main__":
    main()
