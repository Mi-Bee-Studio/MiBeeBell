package embedded

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reference values produced by tools/train-triage/train.py's fnv1a —
// cross-language parity is the whole game (Python teacher labels, Go
// student infers), so the hash is pinned byte-for-byte.
func TestFNVParityWithTrainer(t *testing.T) {
	assert.EqualValues(t, 3415234775, fnv1a("移动侦测"))
	assert.EqualValues(t, 463759473, fnv1a("a_b"))
	assert.EqualValues(t, 2166136261, fnv1a(""))
}

// The feature→bucket pipeline is pinned against the trainer for one full
// sample: 116 features collapse to 113 unique buckets, smallest three
// 1103/3212/3308 (computed with train.py's exact code on the training host).
func TestFeatureBucketParityWithTrainer(t *testing.T) {
	s := "mibee-steward device_lost error 摄像头失联 已失联 10 分钟，多次 ARP 探测无响应"
	got := featureBuckets(s)
	require.Len(t, got, 113)
	assert.EqualValues(t, 1103, got[0])
	assert.EqualValues(t, 3212, got[1])
	assert.EqualValues(t, 3308, got[2])
	assert.Equal(t, featureBuckets(s), got, "deterministic")
}

// syntheticModel builds a BTR1 payload with zero weights and given biases —
// Predict then depends only on the bias, making softmax/abstention math
// testable without trained weights.
func syntheticModel(t *testing.T, bias [3]float32) *Model {
	t.Helper()
	buf := make([]byte, 12+12+4*3*Buckets)
	copy(buf, "BTR1")
	binary.LittleEndian.PutUint32(buf[4:8], Buckets)
	binary.LittleEndian.PutUint32(buf[8:12], 3)
	for c, v := range bias {
		binary.LittleEndian.PutUint32(buf[12+4*c:], math.Float32bits(v))
	}
	m, err := LoadFrom(buf)
	require.NoError(t, err)
	return m
}

func TestLoadFromRejectsMalformed(t *testing.T) {
	_, err := LoadFrom([]byte("XXXX"))
	assert.ErrorIs(t, err, errBadModel)

	buf := make([]byte, 12+12+4*3*Buckets-1)
	copy(buf, "BTR1")
	binary.LittleEndian.PutUint32(buf[4:8], Buckets)
	binary.LittleEndian.PutUint32(buf[8:12], 3)
	_, err = LoadFrom(buf)
	assert.ErrorIs(t, err, errBadModel) // wrong size

	buf2 := make([]byte, 12+12+8)
	copy(buf2, "BTR1")
	binary.LittleEndian.PutUint32(buf2[4:8], 99) // wrong bucket count
	binary.LittleEndian.PutUint32(buf2[8:12], 3)
	_, err = LoadFrom(buf2)
	assert.ErrorIs(t, err, errBadModel)
}

func TestPredictSoftmaxAndAbstentionMath(t *testing.T) {
	// equal bias → uniform 1/3 < 0.55 → abstain
	m := syntheticModel(t, [3]float32{0, 0, 0})
	ans := m.Predict("任何文本")
	assert.True(t, ans.Abstention)
	assert.InDelta(t, 1.0/3.0, ans.Confidence, 1e-9)

	// strong class-0 bias → decided, ~0.99
	decided := syntheticModel(t, [3]float32{5, 0, 0})
	ans2 := decided.Predict("任何文本")
	assert.False(t, ans2.Abstention)
	assert.Equal(t, "likely_false_alarm", ans2.Choice)
	assert.InDelta(t, 1/(1+2*math.Exp(-5)), ans2.Confidence, 1e-9)

	// mild bias → still below 0.55 → abstain
	mild := syntheticModel(t, [3]float32{0.2, 0, 0})
	ans3 := mild.Predict("x")
	assert.True(t, ans3.Abstention)
}

func TestLoadCompiledAsset(t *testing.T) {
	m, err := Load()
	require.NoError(t, err)
	require.NotNil(t, m)
	// loads and answers (content sanity pinned separately once trained)
	_ = m.Predict("mibee-nvr motion_detected warning 后院移动侦测 树影摆动")
}

func TestRenderStateMatchesTrainer(t *testing.T) {
	ev := &bellapi.Event{Source: "mibee-steward", Type: "probe_failed",
		Severity: "error", Title: "拨测失败", Body: "连续 3 次失败"}
	assert.Equal(t,
		"mibee-steward probe_failed error 拨测失败 连续 3 次失败",
		RenderState(ev))
}

func TestDecisionAnalyzerGating(t *testing.T) {
	ctx := context.Background()
	ev := &bellapi.Event{Source: "mibee-nvr", Type: "motion_detected",
		Severity: "warning", Title: "后院移动侦测", Body: "傍晚树影摆动"}

	// abstention (uniform model): annotate, never downgrade
	d := &Decision{model: syntheticModel(t, [3]float32{0, 0, 0}),
		minConfidence: 0.7, downgrade: map[string]bool{
			"likely_false_alarm": true, "normal_fluctuation": true}}
	enr, err := d.Analyze(ctx, ev)
	require.NoError(t, err)
	assert.Equal(t, "abstained", enr.Tags["ai_decision"])
	assert.Empty(t, enr.SeverityHint)
	assert.Empty(t, enr.ClusterHint)

	// confident false-alarm hit → downgrade hint
	lfa := &Decision{model: syntheticModel(t, [3]float32{5, 0, 0}),
		minConfidence: 0.7, downgrade: map[string]bool{
			"likely_false_alarm": true, "normal_fluctuation": true}}
	enr2, err := lfa.Analyze(ctx, ev)
	require.NoError(t, err)
	assert.Equal(t, "likely_false_alarm", enr2.Tags["ai_decision"])
	assert.Equal(t, "info", enr2.SeverityHint)
	assert.Equal(t, "likely_false_alarm", enr2.ClusterHint)
	assert.Equal(t, ModelName, enr2.Tags["ai_decision_model"])
	assert.NotEmpty(t, enr2.Tags["ai_decision_confidence"])

	// needs_attention → decided but never a downgrade hint
	na := &Decision{model: syntheticModel(t, [3]float32{0, 0, 5}),
		minConfidence: 0.7, downgrade: map[string]bool{
			"likely_false_alarm": true, "normal_fluctuation": true}}
	enr3, err := na.Analyze(ctx, ev)
	require.NoError(t, err)
	assert.Equal(t, "needs_attention", enr3.Tags["ai_decision"])
	assert.Empty(t, enr3.SeverityHint)

	// decided-but-below-bar (conf ~0.6 with min 0.7): tagged, no downgrade
	lowbar := &Decision{model: syntheticModel(t, [3]float32{1.1, 0, 0}),
		minConfidence: 0.7, downgrade: map[string]bool{
			"likely_false_alarm": true, "normal_fluctuation": true}}
	enr4, err := lowbar.Analyze(ctx, ev)
	require.NoError(t, err)
	assert.Equal(t, "likely_false_alarm", enr4.Tags["ai_decision"])
	assert.Empty(t, enr4.SeverityHint)

	assert.Equal(t, "decision/embedded", lfa.Name())
	assert.Equal(t, 1, lfa.Tier())
}

func TestNewDecisionDefaults(t *testing.T) {
	d, err := NewDecision(0)
	require.NoError(t, err)
	assert.InDelta(t, 0.7, d.minConfidence, 1e-9)
}
