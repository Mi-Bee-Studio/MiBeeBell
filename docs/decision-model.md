# System One 决策模型（本地可选，tier 1）

**中文** | [English](en/decision-model.md)

> 状态：已实现（`internal/ai/decision.go`，ADR-028 扩展轴三 / Analyzer tier 1）。默认关闭，`ai.decision.enabled + base_url` 即启用。
> 评估时间：2026-10-26；配套调研记录见 issue #2。

## 是什么、为什么

System One 决策模型（Kahneman"快思考"的工程化）**不生成文本**：给一个 state + 类型化问题，单次前向返回**校准过置信度的分类/评分/是否**决策，~33ms、纯 CPU 可跑。它填的位置是 Bell 管道的 **L1 档**——L0 纯算法（去抖/冷却/静默）之上、L2 云端 LLM 之下：

| 档 | 实现 | 用途 | 成本 |
|---|---|---|---|
| L0 | gates.go / l0.go（已有） | 规则反射：去抖、聚合、冷却 | 零 |
| **L1** | **decision.go（本文）** | **毫秒级分诊：误报？正常波动？需关注？** | 本地 CPU，免费 |
| L2 | openai.go（已有） | 生成式摘要、语义标签 | 云 API / LAN LLM |

分诊结论以**追加式标签**落事件（`ai_decision` / `ai_decision_confidence` / `ai_decision_model`），命中配置的降级选项且置信度达标时**建议降级**——enrich gate 强制只降不升（ADR-009），模型永远无法抬升 severity，也永远无法拦截事件（AI 只是增强，摘除后事件照发）。

## 评估结论（2026-10）

| 候选 | 许可证 | 形态 | 判定 |
|---|---|---|---|
| **Laya**（Convai Innovations） | **Apache 2.0 开放权重** | 3 个 checkpoint：英文 421M（ModernBERT-large）、**多语种 322M（mmBERT-base，100+ 语言含中文，~2.2× 更快）**、typed-decisions 421M；RLCD 训练、概率数学上校准；官方 pip 包带 `laya[serve]` HTTP 服务与 ONNX extra | **采用**：每条教义过关（自托管、开放权重、CPU、毫秒级） |
| Jev（TypeSafe AI） | 闭源商用 | 品类开创者，结构化决策 API | 不作为依赖（零云依赖铁律）；经适配层可作可选端点 |

**硬约束核对**：Bell 进程保持 `CGO_ENABLED=0`——模型推理在**进程外**跑（laya-serve 独立进程），Bell 只发 HTTP。内存：多语种 checkpoint 约 322M 参数，宿主需 ≥4GB 内存（LAN 盒子 / x86 / Pi 5 级），**不是** Bell 本机（树莓派 3B 512MB 验收线 <80MB RSS 装不下任何 checkpoint）。

## 实测数据（2026-10-26，4 核 x86 / 4GB 内存测试机 + multilingual checkpoint）

- 简单载荷（短 state + 双选项）：**~0.4s**；完整三选项中文分诊载荷（默认问题集）：**~1.9s**——贴着 2 秒铁律的边。
- 首次预测含模型加载 ~60-75s（614MB 权重、~2GB 常驻）；服务需预热后再接流量。
- **弱宿主建议**：4 核级 CPU 上将 `timeout_seconds` 调到 5（实测 2s 默认值在完整载荷下会间歇超时——超时按铁律降级、通知不受影响，但 AI 形同虚设）；生产宿主（现代 x86/GPU）为 33ms 级，2s 默认即绰绰有余。
- 端到端已验证：error 级"飞蛾扇翅"误报事件 → Laya 判 likely_false_alarm（校准置信度 ≥0.7）→ severity 降级为 info 落通知（ADR-009 只降不升）；真实故障文本双向判别正确（needs_attention）。
- 观察笔记：L0 闸门（simagg 相似度聚合 / cooldown）会正确压制同文重复的合成测试事件——做联调时每发都要换文本，或临时把规则 CooldownSeconds 显式设大。

## 中文分诊质量评估（2026-10-28，18 例定向集，multilingual checkpoint，warm 服务）

方法：18 条中文告警（误报 5 / 波动 5 / 真实故障 5 / 边界 3），完全复刻 `decision.go` 生产载荷（默认 instructions + criteria + `model: multilingual`），对每例记录 choice/置信度/延迟。

**A 判据（2026-10-26 原措辞）**：命中 11/18（61%）；**1 例高置信危险错判**（"深夜疑似有人翻越围栏"→likely_false_alarm @0.921，越过 0.7 门槛会触发真实入侵的降级提示）；另 3 例方向性错误但置信 <0.65，被门槛挡住。延迟均值 1.88s。

**B 判据（LFA 限定"画面中无真实人员"、NA 显式收编"真实人员活动或疑似入侵"）**：命中 13/18（72%），**危险错判 0**——全部方向性错误置信 ≤0.36，`min_confidence=0.7` 全数拦截。延迟均值 2.03s（弱宿主维持 `timeout_seconds: 5`）。**B 措辞已定稿进 `defaultDecisionQuestion`。**

结论与边界：
- 关键词形态（树影/车灯/飞蛾/断网/失联）判别可靠；需推理的语义（SMART 坏道、码流中断）不可靠——置信度低，靠门槛兜底。
- 校准偏保守（正确答案也常低置信 0.03-0.4），abstention 从不触发；**降级安全 = 判据措辞 + 0.7 门槛双保险**，二者缺一不可。
- 18 例为定向冒烟集非基准；启用生产前建议用自家真实告警流扩样。L1 默认保持关闭、只降不升（ADR-009）的设计经此评估再次确认正确。

## 内嵌模式（embedded：进程内 System One，零外接）

**动机**：远端形态要求 LAN 里常驻一个 laya-serve（2GB 级内存宿主 + 首载 1-2 分钟）。内嵌形态把决策模型**编译进二进制**——`decision.embedded: true` 即启用，进程内推理，无任何外部服务/网络/进程。

**形态**：Laya（multilingual checkpoint）当**老师**离线蒸馏出的**学生**——hashed n-gram（词 uni+bigram + rune 级 char 3/4-gram，FNV-1a → 2^17 桶）softmax 线性分类器，float32 权重 ~1.5MB 经 `go:embed` 打进二进制（常驻内存 +1.5MB；推理 µs 级，18 例全量预测整测 <0.01s）。

**蒸馏管线**（`tools/train-triage/`，2026-10-28）：
1. `gen_corpus.py`——类无关合成告警语料 1189 条（19 组模板 × 槽位组合，中英约 8:2，刻意保留大量歧义样本，确定性种子）；
2. `label.py`——远端 laya-serve（默认 B 判据，载荷与 decision.go 生产形态逐字节一致）做 teacher 标注；
3. `train.py`——**加权蒸馏**（样本权 = teacher 校准置信度，教师拿不准的边界贡献小）+ **45 条人工锚点**（明确真值，权重 1.5）+ L2 正则。heldout 对教师一致率 62.6% 是**特性**：学生在教师判错处（断流/入侵类）让步于锚点真值。

**实测（18 例定向集，同一套评估）**：内嵌学生 **18/18=100%、高危错判 0**（对照组：教师 laya 本体 72%/0）。学生置信度健康（heldout median 0.849、p10 0.55，与 0.55 弃答线/0.7 降级线形成有效分层），不再有教师的低置信通病。`TestTriageEval18SafetyGate` 把 18 例 + **零高危**固化为 CI 常驻安全门（真故障被判为可降级类且置信 ≥0.7 即红），重训模型必须过门才能合入。

**限制**：
- 仅支持内置分诊问题（自定义 instructions/criteria/downgrade_choices 需走远端形态，配置校验会拒绝混用）；
- 语义推理上限 ≈ 教师 + 锚点：教师本身判不了的语义（弱信号的 SMART 早期征兆等），学生也不会；
- 词表外的新话术依赖 char-gram 泛化，建议生产环境用自家真实告警流重训（跑上述三步，产出替换 `internal/ai/embedded/triage_model.bin` 并过安全门）。

**配置**（形态 A，见上文 §启用指南）。预算语义：tier-2 云分析才计入 `daily_budget`；tier-1（内嵌/远端）免费不计，`daily_budget: 0` 不再关闭本地分诊。

## 启用指南

### 1. 在 LAN 盒子上起 laya-serve（一次性）

```bash
# Python 3.10+；CPU-only 部署
pip install "laya[serve]"
git clone https://github.com/NandhaKishorM/laya && cd laya
python examples/server.py --device cpu --host 0.0.0.0 --port 8000
# 首次预测时自动从 HuggingFace 下载 checkpoint（国内可设 HF_ENDPOINT=https://hf-mirror.com）
```

自检：`curl -s localhost:8000/models`。Docker 部署见 [Laya Docker 文档](https://nandhakishorm.github.io/laya/docker/)。

### 2. Bell config.yaml 打开开关

两种 tier-1 形态，二选一：

```yaml
ai:
  daily_budget: 100            # 预算只计 tier-2 云分析（0 = 云分析全关）；tier-1 本地模型免费不计
  decision:
    enabled: true
    embedded: true             # ← 形态 A：内嵌模型（推荐默认）——蒸馏学生编译进二进制，
                               #    进程内推理，无需任何外部服务；仅支持内置分诊问题
    # —— 或 形态 B：远端 laya-serve ——
    # base_url: http://<lan-box>:8000   # laya-serve 端点
    # model: multilingual         # 中文告警必须固定（否则 Router 可能选英文 checkpoint）
    # timeout_seconds: 5          # 2 秒铁律（弱宿主完整载荷需调 5，见实测数据节）
    min_confidence: 0.7         # 置信度达标才允许降级建议
    # 以下仅远端形态可用（embedded 模式校验会拒绝）：
    # instructions: ...
    # criteria: {likely_false_alarm: ..., needs_attention: ...}
    # downgrade_choices: [likely_false_alarm, normal_fluctuation]
```

挂载顺序：tier 1 决策模型先于 L2 云端 provider（本地更便宜；enrich gate 顺序调用、首个成功者生效，L2 自动成为决策模型弃答/出错时的回退）。

### 3. 观测

`/metrics` 的 `bell_ai_calls_total{analyzer="decision/embedded" 或 "decision/laya"}` 区分 ok/error/cache_hit；事件标签里看 `ai_decision*` 三件套（内嵌模型 `ai_decision_model=embedded/triage-v1`）。预算耗尽/超时/非 200 全部静默降级 L0，通知不中断。

## 自定义分诊问题

`instructions + criteria + downgrade_choices` 完全可配——例如把摄像头的"光影误报"换成服务器场景的"磁盘满/进程崩溃/误配置"，选项集合就是 `criteria` 的键。要点：`downgrade_choices` 只应包含**确定不想被打扰**的类别；置信度阈值 `min_confidence` 是降噪与漏报之间的旋钮（默认 0.7）。

## 后续（issue #2）

- [x] rig 实测：LAN 盒子起 laya-serve，中文告警文本分诊质量评估（multilingual checkpoint 的实际表现）——2026-10-28 完成，见上"中文分诊质量评估"节；判据措辞已定稿反哺默认值
- [ ] 视质量决定是否微调（Laya 官方 fine-tune notebook，领域决策准确率 0.362 → 0.766 的提升空间）——当前 72%/零危险错判，先攒真实告警流量再议
