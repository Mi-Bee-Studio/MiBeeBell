package channel

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── bell-forward：多 Bell 联邦转发（P2 联邦 M0，docs/multi-tenant.md）──
//
// 成员站把「已通知的事件」上报给聚合站：聚合站侧零改动（就是一次普通
// webhook 摄取，令牌的 default_source=bell-<site> 天然落入多团队按 source
// 分域规范），成员站侧只是一个普通渠道适配器——规则把需要上报的事件
// 路由到它，去重/冷却/静默已在成员站完成，聚合站不重复防抖。
//
// 防回环：来源以 bell- 开头的事件（另一台 Bell 的转发）不再转发——环上
// 任何一站都不会把转发再吼回环里。站点名前缀进 dedup_key，跨站的同名
// 键永不互撞；恢复随故障一起转发，聚合站的事件型渠道照常关单。

type bellForwardChannel struct {
	target     string
	site       string
	selector   rule.Match
	hasFilters bool
	client     *http.Client
}

// forwardedSourcePrefix marks events that arrived from another Bell's
// forward (the aggregator convention: ingest tokens named bell-<site>).
const forwardedSourcePrefix = "bell-"

func init() {
	Register("bell-forward", func(cfg map[string]string) (bellapi.Channel, error) {
		target, err := mustCfg(cfg, "url", "bell-forward")
		if err != nil {
			return nil, err
		}
		site := strings.TrimSpace(cfg["site"])
		if site == "" {
			site = "bell"
		}
		sel := rule.Match{
			Source:      strings.TrimSpace(cfg["source"]),
			Type:        strings.TrimSpace(cfg["type"]),
			SeverityGte: strings.TrimSpace(cfg["severity_gte"]),
			Expr:        strings.TrimSpace(cfg["expr"]),
		}
		for _, kv := range strings.Split(cfg["tags"], ",") {
			k, v, ok := strings.Cut(kv, "=")
			if k = strings.TrimSpace(k); ok && k != "" {
				if sel.Tags == nil {
					sel.Tags = map[string]string{}
				}
				sel.Tags[k] = strings.TrimSpace(v)
			}
		}
		if err := sel.Validate(); err != nil {
			return nil, fmt.Errorf("bell-forward selector: %w", err)
		}
		c, err := newHTTPClient(cfg["proxy"])
		if err != nil {
			return nil, err
		}
		hasFilters := sel.Source != "" || sel.Type != "" || sel.SeverityGte != "" ||
			sel.Expr != "" || len(sel.Tags) > 0
		return &bellForwardChannel{target: target, site: site, selector: sel,
			hasFilters: hasFilters, client: c}, nil
	})
}

func (f *bellForwardChannel) Name() string { return "bell-forward" }
func (f *bellForwardChannel) RateLimit() (int, time.Duration) {
	return 30, time.Minute // hub ingest allows burst 120/token; stay a polite citizen
}

func (f *bellForwardChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if strings.HasPrefix(msg.Source, forwardedSourcePrefix) {
		return nil // anti-loop: another Bell's forward stops here
	}
	if f.hasFilters {
		ev := &bellapi.Event{
			Source: msg.Source, SourceRef: msg.SourceRef, Type: msg.Type,
			Severity: msg.Severity, Title: msg.Title, Body: msg.Body,
			Tags: msg.Tags, DedupKey: msg.DedupKey, SnapshotURL: msg.SnapshotURL,
		}
		if msg.Resolved {
			now := time.Now()
			ev.ResolvedAt = &now
		}
		if !f.selector.Matches(ev) {
			return nil // not selected: the admin asked this channel not to forward it
		}
	}
	dedupKey := msg.DedupKey
	if dedupKey == "" {
		dedupKey = bellapi.AutoDedupKey(msg.Source, msg.Type, msg.SourceRef)
	}
	// The body is a plain webhook-ingest payload (the aggregator takes it
	// zero-change) with the federation metadata riding along as extra top
	// level keys the ingest parser ignores.
	envelope := map[string]any{
		"version":      1,
		"origin":       "mibee-bell",
		"site":         f.site,
		"forwarded_at": time.Now().UTC().Format(time.RFC3339),
		"type":         orDefault(msg.Type, "custom"),
		"severity":     msg.Severity,
		"title":        msg.Title,
		"body":         msg.Body,
		"source_ref":   msg.SourceRef,
		"tags":         msg.Tags,
		"snapshot_url": msg.SnapshotURL,
		"dedup_key":    f.site + "/" + dedupKey,
		"resolved":     msg.Resolved,
		"lang":         msg.Lang,
	}
	_, err := doPostJSON(ctx, f.client, f.target, envelope, nil)
	return err
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
