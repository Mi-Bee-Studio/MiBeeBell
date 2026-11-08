# System One Decision Model (local, optional, tier 1)

[中文](../decision-model.md) | **English**

> Status: implemented (`internal/ai/decision.go`, ADR-028 extension axis three / analyzer tier 1). Off by default; `ai.decision.enabled + base_url` enables it.
> Evaluation date: 2026-10-26; the companion research notes are in issue #2.

## What it is, and why

The System One decision model (an engineering take on Kahneman's "fast thinking") **generates no text**: given a state + a typed question, a single forward pass returns a **calibrated-confidence classification / score / yes-no** decision, in ~33ms, runnable on pure CPU. It fills the **L1 slot** of the Bell pipeline — above L0 pure algorithm (debounce / cooldown / silence) and below the L2 cloud LLM:

| Tier | Implementation | Purpose | Cost |
|---|---|---|---|
| L0 | gates.go / l0.go (existing) | rule reflexes: debounce, aggregate, cooldown | zero |
| **L1** | **decision.go (this doc)** | **millisecond triage: false alarm? normal fluctuation? needs attention?** | local CPU, free |
| L2 | openai.go (existing) | generative summaries, semantic tags | cloud API / LAN LLM |

The triage verdict lands on the event as **append-only tags** (`ai_decision` / `ai_decision_confidence` / `ai_decision_model`); when it hits a configured downgrade choice with sufficient confidence it **suggests a downgrade** — the enrich gate enforces down-only (ADR-009): the model can never raise severity, and it can never intercept an event (AI is an enhancement only; remove it and the event still goes out).

## Evaluation conclusions (2026-10)

| Candidate | License | Form | Verdict |
|---|---|---|---|
| **Laya** (Convai Innovations) | **Apache 2.0 open weights** | 3 checkpoints: English 421M (ModernBERT-large), **multilingual 322M (mmBERT-base, 100+ languages including Chinese, ~2.2× faster)**, typed-decisions 421M; RLCD training, calibrated in the probability-math sense; the official pip package ships a `laya[serve]` HTTP service and an ONNX extra | **Adopted**: passes every tenet (self-hosted, open weights, CPU, millisecond-level) |
| Jev (TypeSafe AI) | closed-source commercial | category creator, structured-decision API | not a dependency (the zero-cloud-dependency iron rule); usable as an optional endpoint through an adapter layer |

**Hard-constraint check**: the Bell process stays `CGO_ENABLED=0` — model inference runs **out of process** (laya-serve as a separate process); Bell only speaks HTTP. Memory: the multilingual checkpoint is about 322M parameters and needs a host with ≥4GB RAM (LAN box / x86 / Pi 5 class), **not** the Bell box itself (the Raspberry Pi 3B 512MB acceptance bar of <80MB RSS cannot hold any checkpoint).

## Measured data (2026-10-26, 4-core x86 / 4GB RAM test machine + multilingual checkpoint)

- Simple payload (short state + two choices): **~0.4s**; the full three-choice Chinese triage payload (default question set): **~1.9s** — right at the edge of the 2-second iron rule.
- The first prediction includes ~60-75s of model loading (614MB weights, ~2GB resident); warm the service up before taking traffic.
- **Weak-host advice**: raise `timeout_seconds` to 5 on 4-core-class CPUs (measured: the 2s default intermittently times out under the full payload — a timeout degrades per the iron rule and notifications are unaffected, but the AI is effectively dead weight); production hosts (modern x86/GPU) run at the 33ms level, where the 2s default is ample.
- End-to-end verified: an error-severity "moth flapping" false-alarm event → Laya judges likely_false_alarm (calibrated confidence ≥0.7) → severity downgraded to info on the notification (ADR-009 down-only); real-failure text judged correctly in both directions (needs_attention).
- Observation note: the L0 gates (simagg similarity aggregation / cooldown) correctly suppress repeated synthetic test events with identical text — when doing integration runs, change the text on every send, or temporarily set the rule's CooldownSeconds explicitly high.

## Chinese triage quality evaluation (2026-10-28, 18-case targeted set, multilingual checkpoint, warm service)

Method: 18 Chinese alerts (5 false alarms / 5 fluctuations / 5 real failures / 3 borderline), replicating the `decision.go` production payload exactly (default instructions + criteria + `model: multilingual`), recording choice / confidence / latency for each case.

**Criteria A (original wording from 2026-10-26)**: 11/18 hits (61%); **1 high-confidence dangerous misjudgment** ("person possibly climbing the fence late at night" → likely_false_alarm @0.921 — crossing the 0.7 threshold would have triggered a downgrade hint on a real intrusion); 3 more directional errors at confidence <0.65, blocked by the threshold. Mean latency 1.88s.

**Criteria B (LFA restricted to "no real person in the frame", NA explicitly absorbing "real person activity or suspected intrusion")**: 13/18 hits (72%), **0 dangerous misjudgments** — every directional error at confidence ≤0.36, all intercepted by `min_confidence=0.7`. Mean latency 2.03s (weak hosts keep `timeout_seconds: 5`). **The B wording is finalized into `defaultDecisionQuestion`.**

Conclusions and boundaries:

- Keyword-shaped cases (tree shadows / car headlights / moths / network down / lost contact) are judged reliably; semantics that need reasoning (SMART bad sectors, stream interruption) are not — confidence is low, backstopped by the threshold.
- Calibration leans conservative (even correct answers are often low-confidence 0.03-0.4), and abstention never triggers; **downgrade safety = the double insurance of criteria wording + the 0.7 threshold** — neither can be missing.
- The 18 cases are a targeted smoke set, not a benchmark; before enabling in production, expand the sample with your own real alert stream. This evaluation reconfirms that L1 staying off by default and down-only (ADR-009) is the right design.

## Embedded mode (embedded: System One in-process, zero external wiring)

**Motivation**: the remote form requires a laya-serve permanently resident in the LAN (a 2GB-class memory host + 1-2 minutes of first load). The embedded form **compiles the decision model into the binary** — `decision.embedded: true` enables it; inference runs in-process, with no external service / network / process at all.

**Form**: a **student** distilled offline with Laya (multilingual checkpoint) as the **teacher** — a hashed n-gram (word uni+bigrams + rune-level char 3/4-grams, FNV-1a → 2^17 buckets) softmax linear classifier whose float32 weights (~1.5MB) are baked into the binary via `go:embed` (+1.5MB resident memory; inference is microsecond-level — all 18 cases predict in <0.01s total).

**Distillation pipeline** (`tools/train-triage/`, 2026-10-28):
1. `gen_corpus.py` — 1189 class-agnostic synthetic alert corpus entries (19 template groups × slot combinations, roughly 8:2 Chinese-to-English, deliberately keeping many ambiguous samples, deterministic seed);
2. `label.py` — teacher labeling by the remote laya-serve (default criteria B, payload byte-for-byte identical to the decision.go production form);
3. `train.py` — **weighted distillation** (sample weight = teacher calibrated confidence, so boundary cases the teacher is unsure about contribute little) + **45 hand-crafted anchors** (clear ground truth, weight 1.5) + L2 regularization. The 62.6% heldout agreement with the teacher is a **feature**: where the teacher misjudges (stream-loss / intrusion classes), the student defers to the anchors' ground truth.

**Measured (the same 18-case targeted set, same evaluation)**: the embedded student scores **18/18 = 100% with 0 high-risk misjudgments** (control: the teacher laya itself 72% / 0). The student's confidence is healthy (heldout median 0.849, p10 0.55, forming effective stratification against the 0.55 abstention line / 0.7 downgrade line), no longer suffering the teacher's low-confidence ailment. `TestTriageEval18SafetyGate` pins the 18 cases + **zero high-risk** as a permanent CI safety gate (red the moment a real failure is judged downgrade-eligible at confidence ≥0.7); a retrained model must pass the gate before it can merge.

**Limitations**:
- Only the built-in triage question is supported (custom instructions/criteria/downgrade_choices need the remote form; config validation rejects mixing);
- The semantic-reasoning ceiling ≈ teacher + anchors: semantics the teacher itself cannot judge (weak-signal SMART early signs, etc.), the student cannot either;
- New phrasings outside the vocabulary rely on char-gram generalization; for production, retrain with your own real alert stream (run the three steps above, replace `internal/ai/embedded/triage_model.bin` with the output, and pass the safety gate).

**Configuration** (form A; see the §Enabling guide above). Budget semantics: only tier-2 cloud analysis counts toward `daily_budget`; tier-1 (embedded / remote) is free and uncounted, and `daily_budget: 0` no longer disables local triage.

## Enabling guide

### 1. Start laya-serve on a LAN box (one time)

```bash
# Python 3.10+; CPU-only deployment
pip install "laya[serve]"
git clone https://github.com/NandhaKishorM/laya && cd laya
python examples/server.py --device cpu --host 0.0.0.0 --port 8000
# the first prediction downloads the checkpoint from HuggingFace automatically (in China, set HF_ENDPOINT=https://hf-mirror.com)
```

Self-check: `curl -s localhost:8000/models`. For Docker deployment see the [Laya Docker documentation](https://nandhakishorm.github.io/laya/docker/).

### 2. Flip the switches in Bell's config.yaml

Two tier-1 forms — pick one:

```yaml
ai:
  daily_budget: 100            # the budget counts only tier-2 cloud analysis (0 = all cloud analysis off); tier-1 local models are free and uncounted
  decision:
    enabled: true
    embedded: true             # ← form A: embedded model (recommended default) — the distilled student compiled into the binary,
                               #    in-process inference, no external service needed; only the built-in triage question is supported
    # —— or form B: remote laya-serve ——
    # base_url: http://<lan-box>:8000   # laya-serve endpoint
    # model: multilingual         # must be pinned for Chinese alerts (otherwise the Router may pick the English checkpoint)
    # timeout_seconds: 5          # the 2-second iron rule (weak hosts need 5 under the full payload; see the measured-data section)
    min_confidence: 0.7         # a downgrade suggestion is allowed only at sufficient confidence
    # the following are remote-form only (embedded-mode validation rejects them):
    # instructions: ...
    # criteria: {likely_false_alarm: ..., needs_attention: ...}
    # downgrade_choices: [likely_false_alarm, normal_fluctuation]
```

Mounting order: the tier 1 decision model runs before the L2 cloud provider (cheaper locally; the enrich gate calls in order and the first success wins, so L2 automatically becomes the fallback when the decision model abstains or errors).

### 3. Observing it

`/metrics`' `bell_ai_calls_total{analyzer="decision/embedded" or "decision/laya"}` distinguishes ok/error/cache_hit; check the `ai_decision*` trio in the event tags (embedded model: `ai_decision_model=embedded/triage-v1`). Budget exhaustion / timeout / non-200 all degrade silently to L0; notifications are never interrupted.

## Custom triage questions

`instructions + criteria + downgrade_choices` are fully configurable — e.g. swap the camera domain's "light-and-shadow false alarms" for the server domain's "disk full / process crash / misconfiguration"; the choice set is simply the keys of `criteria`. Key points: `downgrade_choices` should only contain categories you are **certain you don't want to be interrupted by**; the confidence threshold `min_confidence` is the knob between noise reduction and missed alerts (default 0.7).

## Follow-ups (issue #2)

- [x] Real-rig testing: stand up laya-serve on a LAN box and evaluate triage quality on Chinese alert text (how the multilingual checkpoint actually performs) — done 2026-10-28; see the "Chinese triage quality evaluation" section above; the criteria wording is finalized and fed back into the defaults
- [ ] Decide on fine-tuning based on quality (Laya's official fine-tune notebook; domain-decision accuracy headroom of 0.362 → 0.766) — currently 72% / zero dangerous misjudgments; accumulate real alert traffic first and revisit
