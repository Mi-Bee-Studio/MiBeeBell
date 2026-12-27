package ai

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ci(id, source, ref, dedup, sev string, at time.Time) CorrelateItem {
	return CorrelateItem{ID: id, Title: "T-" + id, Source: source, SourceRef: ref,
		DedupKey: dedup, Severity: sev, CreatedAt: at}
}

func TestCorrelateGroupsBySourceRef(t *testing.T) {
	base := time.Now()
	items := []CorrelateItem{
		ci("a", "mibee-nvr", "cam-1", "mibee-nvr/lost/cam-1", "warning", base),
		ci("b", "mibee-nvr", "cam-1", "mibee-nvr/lost/cam-1", "warning", base.Add(2*time.Minute)),
		ci("c", "mibee-nvr", "cam-1", "mibee-nvr/lost/cam-1", "error", base.Add(5*time.Minute)),
		ci("z", "other", "x", "other/x/y", "info", base.Add(1*time.Minute)),
	}
	clusters := Correlate(items, CorrelateConfig{})
	require.Len(t, clusters, 2)
	top := clusters[0]
	assert.Equal(t, 3, top.Signals, "the cam-1 flap cluster dominates")
	assert.Equal(t, "error", top.Severity, "highest severity wins")
	assert.Contains(t, top.IDs, "a")
	assert.Contains(t, top.Cause, "3 条关联告警")
}

func TestCorrelateWindowSplits(t *testing.T) {
	base := time.Now()
	items := []CorrelateItem{
		ci("a", "s", "r", "s/t/r", "warning", base),
		ci("b", "s", "r", "s/t/r", "warning", base.Add(3*time.Minute)),
		// gap > default 10m → separate cluster even though related
		ci("c", "s", "r", "s/t/r", "warning", base.Add(30*time.Minute)),
	}
	clusters := Correlate(items, CorrelateConfig{})
	assert.Len(t, clusters, 2, "beyond the window the flap re-opens a cluster")
}

func TestCorrelateDedupPrefixCascade(t *testing.T) {
	base := time.Now()
	items := []CorrelateItem{
		ci("a", "mibee-nvr", "upstream-1", "mibee-nvr/lost/upstream-1", "warning", base),
		// child device under the parent ref → prefix-related, same cause
		ci("b", "mibee-nvr", "upstream-1/cam-9", "mibee-nvr/lost/upstream-1/cam-9", "error", base.Add(time.Minute)),
	}
	clusters := Correlate(items, CorrelateConfig{})
	require.Len(t, clusters, 1)
	assert.Equal(t, 2, clusters[0].Signals)
	assert.Equal(t, "error", clusters[0].Severity)
}

func TestCorrelateEmpty(t *testing.T) {
	assert.Nil(t, Correlate(nil, CorrelateConfig{}))
}

func TestCorrelateCapsOutput(t *testing.T) {
	base := time.Now()
	var items []CorrelateItem
	for i := 0; i < 40; i++ {
		items = append(items, ci(string(rune('a'+i%26))+string(rune('a'+i/26)),
			"src", "r"+string(rune('a'+i)), "src/t/r"+string(rune('a'+i)), "info", base))
	}
	clusters := Correlate(items, CorrelateConfig{MaxClusters: 5})
	assert.Len(t, clusters, 5)
}

func TestAnnotateCausesKeepsAlgorithmicOnFailure(t *testing.T) {
	bad := NewOpenAICompat(ProviderConfig{Name: "bad", BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: 300 * time.Millisecond})
	clusters := []CorrelateCluster{{Signals: 2, Cause: "算法摘要", Sources: []string{"s"}}}
	AnnotateCauses(context.Background(), []*OpenAICompat{bad}, clusters, "zh-CN")
	assert.Equal(t, "算法摘要", clusters[0].Cause, "annotation failure keeps the algorithmic cause")
}

func TestAnnotateCausesReplacesWithLLMSentence(t *testing.T) {
	p := fakeL2(t, "上行交换机掉电导致下联摄像头批量离线")
	clusters := []CorrelateCluster{{Signals: 3, Cause: "algo",
		Sources: []string{"mibee-nvr"}, Severity: "error", Titles: []string{"x"}}}
	AnnotateCauses(context.Background(), []*OpenAICompat{p}, clusters, "zh-CN")
	assert.Contains(t, clusters[0].Cause, "交换机")
}

func TestCrossSourceDependsOnLinks(t *testing.T) {
	// switch down (upstream, steward-monitored) + the cameras behind it
	// (downstream, nvr-monitored, depends_on declared) → ONE incident
	up := CorrelateItem{ID: "sw", Title: "交换机 switch-3 离线", Source: "mibee-steward",
		SourceRef: "switch-3", Severity: "critical",
		CreatedAt: time.Now().Add(-2 * time.Minute)}
	cam := CorrelateItem{ID: "cam", Title: "摄像头 cam-9 离线", Source: "mibee-nvr",
		SourceRef: "cam-9", Severity: "error",
		Tags:      map[string]string{"depends_on": "switch-3"},
		CreatedAt: time.Now().Add(-1 * time.Minute)}

	assert.True(t, related(up, cam), "declared dependency links across sources")
	assert.True(t, related(cam, up), "direction-agnostic")

	clusters := Correlate([]CorrelateItem{up, cam}, CorrelateConfig{})
	require.Len(t, clusters, 1)
	assert.ElementsMatch(t, clusters[0].Sources, []string{"mibee-steward", "mibee-nvr"})

	// without the depends_on tag the same pair stays unrelated
	camNoDep := cam
	camNoDep.Tags = nil
	assert.False(t, related(up, camNoDep), "cross-source without a declared link never correlates")
	assert.Len(t, Correlate([]CorrelateItem{up, camNoDep}, CorrelateConfig{}), 2)

	// multi-valued depends_on ("switch-3, ups-a") still matches
	camMulti := cam
	camMulti.Tags = map[string]string{"depends_on": "ups-a, switch-3"}
	assert.True(t, related(up, camMulti))
}
