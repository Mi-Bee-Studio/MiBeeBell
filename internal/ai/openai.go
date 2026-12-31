// Package ai hosts L1/L2 Analyzer implementations (ADR-028 axis three).
// The openai_compat analyzer covers every OpenAI-compatible endpoint —
// DeepSeek, Tongyi, OpenAI, remote Ollama — via one base_url + key.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// DefaultTimeout is the AI iron rule (research §6.1): inference slower than
// 2 seconds is "late intelligence" and degrades to the L0 template.
const DefaultTimeout = 2 * time.Second

// ProviderConfig describes one OpenAI-compatible endpoint (config.yaml
// ai.providers entry).
type ProviderConfig struct {
	Name    string
	BaseURL string // e.g. https://api.deepseek.com/v1
	APIKey  string
	Model   string
	Lang    string // prompt language, default zh-CN
	Timeout time.Duration
}

// OpenAICompat is the L2 cloud analyzer.
type OpenAICompat struct {
	cfg    ProviderConfig
	client *http.Client
}

// NewOpenAICompat builds one provider instance.
func NewOpenAICompat(cfg ProviderConfig) *OpenAICompat {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Lang == "" {
		cfg.Lang = "zh-CN"
	}
	return &OpenAICompat{cfg: cfg, client: &http.Client{Timeout: cfg.Timeout}}
}

// Name is the registry identity: openai_compat/<provider>.
func (o *OpenAICompat) Name() string { return "openai_compat/" + o.cfg.Name }

// Tier is always 2 (cloud LLM).
func (o *OpenAICompat) Tier() int { return 2 }

const systemPrompt = `你是 MiBeeBell 告警管线的分析助手。基于事件给出准确、可执行的人话摘要和语义标签。
只输出一个 JSON 对象，不要任何其它文字，字段：
{"summary":"...","severity_hint":"info|warning|error|critical 或留空","tags":{"k":"v"},"cluster_hint":"..."}
规则：
1. summary 必须基于事件里真实出现的信息，点明「来源（source/source_ref）+ 具体对象/位置/指标」，不得编造。
2. 若 resolved=true（恢复事件）：summary 说明什么对象/指标已恢复正常，不要编造故障原因或给出排查步骤，severity_hint 留空。
3. 若 resolved=false（告警事件）：summary 说明具体问题（什么失败/超过什么阈值/影响什么），并用一句话给出可执行的排查或处理方向；不要只复述标题，也不要写「传感器已离线」这类空泛套话。
4. summary 不超过两句话，语言跟随事件；原文已包含完整信息时只做结构化提炼，不丢关键字段。
5. severity_hint 只允许建议降级或留空；对设备离线、硬件故障、链路中断、磁盘/温度异常等真实故障一律留空，绝不建议降级；只有明确可判定的误报/噪声才给降级建议。
6. tags 是语义标签（如 光影误报/同簇高频/夜间模式/设备离线/温度异常）。`

// Analyze asks the model for summary/tags/severity-hint as strict JSON.
func (o *OpenAICompat) Analyze(ctx context.Context, ev *bellapi.Event) (bellapi.Enrichment, error) {
	event := map[string]any{
		"source": ev.Source, "source_ref": ev.SourceRef, "type": ev.Type,
		"severity": ev.Severity, "title": ev.Title, "body": ev.Body,
		"tags": ev.Tags, "dedup_count": ev.DedupCount, "dedup_key": ev.DedupKey,
		"resolved": ev.IsResolved(), "lang": o.cfg.Lang,
	}
	evJSON, err := json.Marshal(event)
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: marshal event: %w", o.Name(), err)
	}
	body, err := json.Marshal(map[string]any{
		"model": o.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": string(evJSON)},
		},
		"temperature": 0.2,
		"max_tokens":  300,
	})
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: marshal request: %w", o.Name(), err)
	}
	url := strings.TrimRight(o.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: build request: %w", o.Name(), err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: call %s: %w", o.Name(), url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return bellapi.Enrichment{}, fmt.Errorf("%s: status %d from %s", o.Name(), resp.StatusCode, url)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&completion); err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: decode response: %w", o.Name(), err)
	}
	if len(completion.Choices) == 0 {
		return bellapi.Enrichment{}, fmt.Errorf("%s: empty choices", o.Name())
	}
	return parseEnrichment(completion.Choices[0].Message.Content)
}

// parseEnrichment extracts the first JSON object from the model output
// (models like wrapping JSON in prose or code fences).
func parseEnrichment(content string) (bellapi.Enrichment, error) {
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return bellapi.Enrichment{}, fmt.Errorf("no JSON object in model output: %.120s", content)
	}
	var out bellapi.Enrichment
	if err := json.Unmarshal([]byte(content[start:end+1]), &out); err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("model JSON invalid: %w", err)
	}
	return out, nil
}

// Timeout declares this provider's call ceiling (settings timeout_seconds)
// so the enrich gate does not clip it at the 2s iron-rule default.
func (o *OpenAICompat) Timeout() time.Duration { return o.cfg.Timeout }

// Chat is a raw one-shot completion shared by non-pipeline callers
// (natural-language query translation). Analyze keeps its own prompt
// assembly; this is the generic system+user → content path.
func (o *OpenAICompat) Chat(ctx context.Context, system, user string, maxTokens int) (string, error) {
	body, err := json.Marshal(map[string]any{
		"model": o.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"temperature": 0,
		"max_tokens":  maxTokens,
	})
	if err != nil {
		return "", fmt.Errorf("%s: marshal request: %w", o.Name(), err)
	}
	url := strings.TrimRight(o.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%s: build request: %w", o.Name(), err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: call %s: %w", o.Name(), url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("%s: status %d from %s", o.Name(), resp.StatusCode, url)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&completion); err != nil {
		return "", fmt.Errorf("%s: decode response: %w", o.Name(), err)
	}
	if len(completion.Choices) == 0 {
		return "", fmt.Errorf("%s: empty choices", o.Name())
	}
	return completion.Choices[0].Message.Content, nil
}
