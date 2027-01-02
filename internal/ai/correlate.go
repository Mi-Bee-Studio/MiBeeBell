// correlate.go — root-cause correlation over recent notifications
// (ai-roadmap v0.2.x). Read-only: clustering is pure algorithm (time
// proximity + shared source / dedup-key prefix / source_ref), and an
// optional tier-2 LLM annotates each cluster with a one-line probable
// cause. The model only ever sees cluster titles/metadata, never bodies
// or credentials; without a provider the clusters still come back with an
// algorithmic summary.
package ai

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// CorrelateItem is one notification feeding the correlation.
type CorrelateItem struct {
	ID        string
	Title     string
	Source    string
	SourceRef string
	DedupKey  string
	Severity  string
	// Tags carries the event tags; only depends_on matters for the
	// cross-source dependency links (#68).
	Tags      map[string]string
	CreatedAt time.Time
}

// CorrelateCluster is one probable-cause group.
type CorrelateCluster struct {
	// Signals is the count of correlated notifications in the cluster.
	Signals int `json:"signals"`
	// FirstSeen/LastSeen bound the cluster window.
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Severity  string    `json:"severity"` // highest in cluster
	Sources   []string  `json:"sources"`
	Titles    []string  `json:"titles"` // capped, newest first
	// Cause is the LLM one-liner when providers exist, else an
	// algorithmic summary ("N 条同源告警，持续 X 分钟").
	Cause string `json:"cause"`
	// IDs of the member notifications (capped).
	IDs []string `json:"ids"`
}

// CorrelateConfig tunes the clustering.
type CorrelateConfig struct {
	// Window is the max gap between two notifications of one cluster.
	Window time.Duration // default 10m
	// MaxClusters caps the result size.
	MaxClusters int // default 20
}

func (c CorrelateConfig) withDefaults() CorrelateConfig {
	if c.Window <= 0 {
		c.Window = 10 * time.Minute
	}
	if c.MaxClusters <= 0 {
		c.MaxClusters = 20
	}
	return c
}

// related reports whether two notifications plausibly share a cause:
// identical titles, a declared depends_on chain (cross-source, #68), or
// same source AND (same source_ref, one source_ref a prefix of the other —
// device-tree cascades — or matching dedup keys whose refs are
// prefix-related).
func related(a, b CorrelateItem) bool {
	if a.Title != "" && a.Title == b.Title {
		return true
	}
	// cross-source dependency chain (#68): either side declaring the other
	// as upstream via its depends_on tag links them — switch down → the
	// cameras behind it collapse into the same incident.
	if dependsOnLinks(a, b) {
		return true
	}
	if a.Source != b.Source {
		return false
	}
	if a.SourceRef != "" && b.SourceRef != "" {
		if a.SourceRef == b.SourceRef {
			return true
		}
		// cascade: upstream-1 vs upstream-1/cam-9 (child under parent)
		if strings.HasPrefix(a.SourceRef, b.SourceRef) || strings.HasPrefix(b.SourceRef, a.SourceRef) {
			return true
		}
	}
	if a.DedupKey == b.DedupKey && a.DedupKey != "" {
		return true
	}
	ash, atyp, aref := splitDedup(a.DedupKey)
	bsh, btyp, bref := splitDedup(b.DedupKey)
	return ash == bsh && atyp == btyp && aref != "" && bref != "" &&
		(strings.HasPrefix(aref, bref) || strings.HasPrefix(bref, aref))
}

// dependsOnLinks reports whether either side declares the other as its
// upstream via the depends_on tag (comma-separated upstream identities).
// An identity matches the source name, the source_ref, or the
// "source/ref" composite — the shapes producers naturally have.
func dependsOnLinks(a, b CorrelateItem) bool {
	return depMatches(a, b) || depMatches(b, a)
}

func depMatches(upstream, downstream CorrelateItem) bool {
	dep := strings.TrimSpace(downstream.Tags["depends_on"])
	if dep == "" {
		return false
	}
	for _, v := range strings.Split(dep, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if v == upstream.Source || v == upstream.SourceRef || v == upstream.Source+"/"+upstream.SourceRef {
			return true
		}
	}
	return false
}

// splitDedup parses the default dedup key shape source/type/ref.
func splitDedup(k string) (source, typ, ref string) {
	parts := strings.SplitN(k, "/", 3)
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	switch len(parts) {
	case 3:
		return parts[0], parts[1], parts[2]
	case 2:
		return parts[0], parts[1], ""
	case 1:
		return parts[0], "", ""
	}
	return "", "", ""
}

// sevRank orders severities for the cluster's highest-severity pick.
var sevRank = map[string]int{"info": 1, "warning": 2, "error": 3, "critical": 4}

// Correlate clusters items (any order in) into probable-cause groups.
// Pure function — the LLM annotation is a separate pass (AnnotateCauses)
// so the algorithm stays unit-testable without any provider.
//
// Algorithm: sweep chronologically over a set of OPEN clusters; an item
// joins the first open cluster it relates to (any member) when the gap
// from that cluster's last item fits the window, else it opens a new
// cluster. Keeping several clusters open means unrelated interleaved
// traffic does not split an ongoing incident.
func Correlate(items []CorrelateItem, cfg CorrelateConfig) []CorrelateCluster {
	cfg = cfg.withDefaults()
	if len(items) == 0 {
		return nil
	}
	sorted := make([]CorrelateItem, len(items))
	copy(sorted, items)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].CreatedAt.Before(sorted[j].CreatedAt) })

	var open [][]CorrelateItem
	for _, it := range sorted {
		placed := false
		for i, cur := range open {
			last := cur[len(cur)-1]
			if it.CreatedAt.Sub(last.CreatedAt) <= cfg.Window && sameClusterAny(cur, it) {
				open[i] = append(cur, it)
				placed = true
				break
			}
		}
		if !placed {
			open = append(open, []CorrelateItem{it})
		}
	}

	clusters := make([]CorrelateCluster, 0, len(open))
	for _, cur := range open {
		c := CorrelateCluster{
			Signals:   len(cur),
			FirstSeen: cur[0].CreatedAt,
			LastSeen:  cur[len(cur)-1].CreatedAt,
		}
		seenSrc := map[string]bool{}
		sev := 0
		for i := len(cur) - 1; i >= 0; i-- { // newest first for titles
			it := cur[i]
			if !seenSrc[it.Source] {
				seenSrc[it.Source] = true
				c.Sources = append(c.Sources, it.Source)
			}
			if len(c.Titles) < 5 {
				c.Titles = append(c.Titles, it.Title)
			}
			if len(c.IDs) < 50 {
				c.IDs = append(c.IDs, it.ID)
			}
			if r := sevRank[it.Severity]; r > sev {
				sev, c.Severity = r, it.Severity
			}
		}
		c.Cause = algorithmicCause(c)
		clusters = append(clusters, c)
	}

	// most significant first: signals desc, then newest
	sort.SliceStable(clusters, func(i, j int) bool {
		if clusters[i].Signals != clusters[j].Signals {
			return clusters[i].Signals > clusters[j].Signals
		}
		return clusters[i].LastSeen.After(clusters[j].LastSeen)
	})
	if len(clusters) > cfg.MaxClusters {
		clusters = clusters[:cfg.MaxClusters]
	}
	return clusters
}

func sameClusterAny(cluster []CorrelateItem, it CorrelateItem) bool {
	for _, c := range cluster {
		if related(c, it) {
			return true
		}
	}
	return false
}

func algorithmicCause(c CorrelateCluster) string {
	dur := c.LastSeen.Sub(c.FirstSeen).Round(time.Second)
	if c.Signals == 1 {
		return fmt.Sprintf("单条告警 · %s", joinSources(c.Sources))
	}
	return fmt.Sprintf("%d 条关联告警 · %s · 持续 %s", c.Signals, joinSources(c.Sources), dur)
}

func joinSources(s []string) string {
	if len(s) == 0 {
		return "未知来源"
	}
	return strings.Join(s, "+")
}

// AnnotateCauses asks the tier-2 providers for a one-line probable cause
// per cluster (metadata only: titles, sources, severity, window). Any
// failure keeps the algorithmic cause — annotation is cosmetic.
func AnnotateCauses(ctx context.Context, providers []*OpenAICompat, clusters []CorrelateCluster, lang string) {
	if len(providers) == 0 || len(clusters) == 0 {
		return
	}
	primary := providers[0] // 空表已守卫：tier-2 恒用首台
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for i := range clusters {
		c := clusters[i]
		user := fmt.Sprintf("cluster: sources=%s severity=%s signals=%d window=%s titles=%s",
			strings.Join(c.Sources, ","), c.Severity, c.Signals,
			c.LastSeen.Sub(c.FirstSeen).Round(time.Second), strings.Join(c.Titles, " | "))
		const system = `You are an alert correlation assistant. Given one alert cluster (metadata and titles only), reply with ONE short sentence (max 30 words) naming the most probable root cause or, when unclear, the most useful next check. Reply in the same language as the titles. No preamble, no JSON, just the sentence.`
		content, err := primary.Chat(ctx, system, user, 120)
		if err != nil || strings.TrimSpace(content) == "" {
			continue // keep the algorithmic cause
		}
		clusters[i].Cause = strings.TrimSpace(content)
	}
}
