package ai

// 覆盖率补齐：query_sessions 全量、openai/decision 的传输层错误分支、
// nlquery 多轮与净化、correlate 的关联判定细节、rewrite 的坏 JSON 回退。
// 注：各处 json.Marshal(map[string]any) 的错误分支（字符串 map 不会失败）
// 属防御性死代码，单测放弃，见任务报告。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── query_sessions ──────────────────────────────────────────────────────

func TestLiftQuerySessionsLifecycle(t *testing.T) {
	s := NewQuerySessions()
	now := time.Unix(1_900_000_000, 0)
	s.now = func() time.Time { return now }

	id := NewQueryID()
	assert.True(t, strings.HasPrefix(id, "q-"), "会话 id 前缀 q-")
	assert.Len(t, id, 14, "q- + 12 个 hex 字符")

	s.Put(QuerySession{ID: id, Filter: QueryFilter{Source: "nvr"}, Question: "昨天"})
	got, ok := s.Get(id)
	require.True(t, ok)
	assert.Equal(t, "nvr", got.Filter.Source)
	assert.Equal(t, "昨天", got.Question)
	assert.Equal(t, now.Add(QuerySessionTTL), got.Expires, "TTL 从写入时刻起算")

	_, ok = s.Get("missing")
	assert.False(t, ok, "未知 id 读作不存在")

	// 过期后读作不存在（顺带清除该条目）
	now = now.Add(QuerySessionTTL + time.Minute)
	_, ok = s.Get(id)
	assert.False(t, ok, "过期 session 读作不存在")

	// Put 的清扫分支：写入时移除其它过期条目
	s.Put(QuerySession{ID: id, Question: "fresh"})
	s.Put(QuerySession{ID: "old-1", Question: "stale"})
	now = now.Add(QuerySessionTTL + time.Minute)
	s.Put(QuerySession{ID: "new-2", Question: "n2"})
	s.mu.Lock()
	_, existsFresh := s.m[id]
	_, existsOld := s.m["old-1"]
	s.mu.Unlock()
	assert.False(t, existsFresh, "过期条目在写入时被清扫")
	assert.False(t, existsOld, "过期条目在写入时被清扫")
	_, ok = s.Get("new-2")
	assert.True(t, ok, "新写入条目可读")
}

// ── openai 传输层错误分支 ────────────────────────────────────────────────

func TestLiftOpenAITimeoutAccessor(t *testing.T) {
	assert.Equal(t, DefaultTimeout, NewOpenAICompat(ProviderConfig{Name: "x", BaseURL: "http://h"}).Timeout(),
		"零值超时回退 2s 铁律")
	assert.Equal(t, 3*time.Second, NewOpenAICompat(ProviderConfig{Name: "x", Timeout: 3 * time.Second}).Timeout())
}

func TestLiftOpenAIBadURLAndBodyErrors(t *testing.T) {
	// BaseURL 含控制字符 → 构造请求失败
	badURL := NewOpenAICompat(ProviderConfig{Name: "bad", BaseURL: "http://host/\npath", Model: "m"})
	_, err := badURL.Analyze(context.Background(), testEvent())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "build request")
	_, err = badURL.Chat(context.Background(), "sys", "user", 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "build request")

	// 200 + 非 JSON body → 解码失败
	badBody := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("this is not json"))
	})
	good := NewOpenAICompat(ProviderConfig{Name: "g", BaseURL: badBody.URL, Model: "m"})
	_, err = good.Analyze(context.Background(), testEvent())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode response")
	_, err = good.Chat(context.Background(), "sys", "user", 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode response")

	// 非 200 → Chat 报状态错误
	srv500 := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	p500 := NewOpenAICompat(ProviderConfig{Name: "g", BaseURL: srv500.URL, Model: "m"})
	_, err = p500.Chat(context.Background(), "sys", "user", 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 403")

	// 200 + 空 choices → Chat 报空
	empty := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	})
	pEmpty := NewOpenAICompat(ProviderConfig{Name: "g", BaseURL: empty.URL, Model: "m"})
	_, err = pEmpty.Chat(context.Background(), "sys", "user", 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty choices")
}

// parseEnrichment 的非法 JSON 分支。
func TestLiftParseEnrichmentInvalidJSON(t *testing.T) {
	_, err := parseEnrichment(`{"summary": 123}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model JSON invalid")
}

// ── decision ────────────────────────────────────────────────────────────

func TestLiftDecisionTransportErrors(t *testing.T) {
	assert.Equal(t, DefaultTimeout, NewDecisionAnalyzer(DecisionConfig{}).Timeout())
	assert.Equal(t, 5*time.Second, NewDecisionAnalyzer(DecisionConfig{Timeout: 5 * time.Second}).Timeout())

	// BaseURL 含控制字符 → 构造请求失败
	a := NewDecisionAnalyzer(DecisionConfig{BaseURL: "http://host/\npredict"})
	_, err := a.Analyze(context.Background(), testEvent())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "build request")

	// 连接拒绝 → client.Do 失败
	closed := NewDecisionAnalyzer(DecisionConfig{BaseURL: "http://127.0.0.1:1", Timeout: 300 * time.Millisecond})
	_, err = closed.Analyze(context.Background(), testEvent())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "call")
}

// ── nlquery ─────────────────────────────────────────────────────────────

func TestLiftNLQueryEmptyQuestionAndFollowUp(t *testing.T) {
	p := fakeL2(t, `{"since_hours":24,"keyword":"离线"}`)
	_, err := NLQueryFilter(context.Background(), []*OpenAICompat{p}, "   ", time.Now(), nil, nil, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty question")

	// 多轮：prev 上下文进入 system 提示，返回完整新过滤器
	f, err := NLQueryFilter(context.Background(), []*OpenAICompat{p}, "那 warnings 呢", time.Now(),
		nil, &QueryFilter{Source: "mibee-nvr", SinceHours: 24}, "昨天 NVR 严重告警")
	require.NoError(t, err)
	assert.Equal(t, 24, f.SinceHours)
	assert.Equal(t, "离线", f.Keyword)
}

func TestLiftParseQueryFilterClampsAndRejects(t *testing.T) {
	_, err := parseQueryFilter(`{"since_hours":"abc"}`)
	require.Error(t, err, "类型错误的 JSON 应被拒绝")
	f, err := parseQueryFilter(`{"since_hours":-5}`)
	require.NoError(t, err)
	assert.Zero(t, f.SinceHours, "负窗口归零")
}

// ── correlate ───────────────────────────────────────────────────────────

func TestLiftRelatedBranches(t *testing.T) {
	base := time.Unix(1_900_000_000, 0)
	// 同标题（跨源）即相关
	assert.True(t, related(
		CorrelateItem{Title: "同一句话", Source: "a", CreatedAt: base},
		CorrelateItem{Title: "同一句话", Source: "b", CreatedAt: base}))
	// 同源 + source_ref 前缀级联
	assert.True(t, related(
		CorrelateItem{Source: "nvr", SourceRef: "upstream-1/cam-9", CreatedAt: base},
		CorrelateItem{Source: "nvr", SourceRef: "upstream-1", CreatedAt: base}),
		"子设备前缀命中父设备")
	// depends_on 列表里空白项跳过后仍可匹配
	assert.True(t, depMatches(
		CorrelateItem{Source: "switch-1", SourceRef: "sw"},
		CorrelateItem{Tags: map[string]string{"depends_on": " ,  switch-1 ,"}}))
	// depends_on 无匹配 → false
	assert.False(t, depMatches(
		CorrelateItem{Source: "other", SourceRef: "x"},
		CorrelateItem{Tags: map[string]string{"depends_on": "switch-1"}}))
	assert.False(t, depMatches(CorrelateItem{Source: "a"}, CorrelateItem{}), "无 depends_on → false")

	// splitDedup 三种长度分支
	sh, typ, ref := splitDedup("src/type/ref")
	assert.Equal(t, "src", sh)
	assert.Equal(t, "type", typ)
	assert.Equal(t, "ref", ref)
	sh, typ, ref = splitDedup("src/type")
	assert.Equal(t, "src", sh)
	assert.Equal(t, "type", typ)
	assert.Empty(t, ref)
	sh, typ, ref = splitDedup("only")
	assert.Equal(t, "only", sh)
	assert.Empty(t, typ)
	assert.Empty(t, ref)

	assert.Equal(t, "未知来源", joinSources(nil), "空来源回退占位")
	AnnotateCauses(context.Background(), nil, []CorrelateCluster{{Cause: "algo"}}, "zh")
	AnnotateCauses(context.Background(), []*OpenAICompat{}, nil, "zh") // 空簇同样直接返回
}

// ── rewrite ─────────────────────────────────────────────────────────────

// 模型返回花括号包裹但类型不对的 JSON → 回退原文。
func TestLiftRewriteOneInvalidJSONShape(t *testing.T) {
	p := fakeL2(t, `{"title": 123, "body": "b"}`)
	rw := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{p})
	orig := bellapi.RenderedMessage{Title: "T", Body: "B"}
	out, ok := rw.Rewrite(context.Background(), orig, "", "")
	assert.False(t, ok, "类型不匹配的 JSON 应拒绝")
	assert.Equal(t, orig, out, "回退原文")
}
