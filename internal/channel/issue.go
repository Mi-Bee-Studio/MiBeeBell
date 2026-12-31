package channel

// issue.go: auto-file alerts as GitHub / GitLab issues. Fault notices open
// a new issue titled "[<dedup_key>] <title>"; recovery notices close the
// matching open issue (search by the bracket marker) and leave a comment.
// Pairing is best-effort: a recovery with no matching issue is a no-op,
// never an error. Not an incident manager -- keep PagerDuty/Opsgenie on
// the escalation chain and use this channel for ticketing noise that
// humans triage in the tracker.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "issue",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"token"},
		Docs:         "docs/channels.md",
		Summary:      "GitHub / GitLab 自动开单（dedup_key 配对，恢复自动关单）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("issue", buildIssue)
}

type issueChannel struct {
	provider  string // "github" | "gitlab"
	repo      string // owner/name (github)
	projectID string // gitlab numeric project id
	token     string
	labels    []string
	apiBase   string
	client    *http.Client
}

func buildIssue(cfg map[string]string) (bellapi.Channel, error) {
	provider := strings.TrimSpace(cfg["provider"])
	switch provider {
	case "":
		provider = "github"
	case "github", "gitlab":
	default:
		return nil, fmt.Errorf("channel issue: provider must be \"github\" or \"gitlab\", got %q", provider)
	}
	token, err := mustCfg(cfg, "token", "issue")
	if err != nil {
		return nil, err
	}
	repo, projectID := cfg["repo"], cfg["project_id"]
	if provider == "github" && strings.TrimSpace(repo) == "" {
		return nil, fmt.Errorf(`channel issue: config key "repo" is required (owner/name) for provider github`)
	}
	if provider == "gitlab" && strings.TrimSpace(projectID) == "" {
		return nil, fmt.Errorf(`channel issue: config key "project_id" is required for provider gitlab`)
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
		if provider == "gitlab" {
			apiBase = "https://gitlab.com"
		}
	}
	var labels []string
	if raw := strings.TrimSpace(cfg["labels"]); raw != "" {
		for _, l := range strings.Split(raw, ",") {
			if l = strings.TrimSpace(l); l != "" {
				labels = append(labels, l)
			}
		}
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel issue: proxy: %w", err)
	}
	return &issueChannel{
		provider: provider, repo: repo, projectID: projectID, token: token,
		labels: labels, apiBase: apiBase, client: client,
	}, nil
}

func (c *issueChannel) Name() string { return "issue" }

func (c *issueChannel) RateLimit() (int, time.Duration) { return 10, time.Minute }

func (c *issueChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if c.provider == "gitlab" {
		return c.sendGitLab(ctx, msg)
	}
	return c.sendGitHub(ctx, msg)
}

func issueTitle(msg bellapi.RenderedMessage) string {
	if msg.DedupKey != "" {
		return "[" + msg.DedupKey + "] " + msg.Title
	}
	return msg.Title
}

func issueBody(msg bellapi.RenderedMessage) string {
	body := msg.Body
	footer := "自动开单 by MiBeeBell"
	if msg.EventID != "" {
		footer += " · event " + msg.EventID
	}
	return body + "\n\n---\n" + footer
}

// issueRequest performs one JSON request; non-2xx comes back with the
// "http NNN" prefix the dispatcher classifies.
func (c *issueChannel) issueRequest(ctx context.Context, method, endpoint string, payload any, hdr map[string]string) ([]byte, error) {
	var body []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("issue: marshal: %w", err)
		}
		body = b
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("issue: build request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("issue: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	return raw, nil
}

func (c *issueChannel) ghHeaders() map[string]string {
	return map[string]string{"Authorization": "Bearer " + c.token,
		"Accept": "application/vnd.github+json"}
}

func (c *issueChannel) glHeaders() map[string]string {
	return map[string]string{"PRIVATE-TOKEN": c.token}
}

func (c *issueChannel) sendGitHub(ctx context.Context, msg bellapi.RenderedMessage) error {
	if !msg.Resolved {
		payload := map[string]any{"title": issueTitle(msg), "body": issueBody(msg)}
		if len(c.labels) > 0 {
			payload["labels"] = c.labels
		}
		_, err := c.issueRequest(ctx, http.MethodPost,
			c.apiBase+"/repos/"+c.repo+"/issues", payload, c.ghHeaders())
		return err
	}
	if msg.DedupKey == "" {
		return nil // nothing to pair a recovery against
	}
	num, ok, err := c.ghFindOpen(ctx, msg.DedupKey)
	if err != nil || !ok {
		return err
	}
	base := c.apiBase + "/repos/" + c.repo + "/issues/" + num
	if _, err := c.issueRequest(ctx, http.MethodPost, base+"/comments",
		map[string]string{"body": "✅ 已恢复：" + msg.Title}, c.ghHeaders()); err != nil {
		return err
	}
	_, err = c.issueRequest(ctx, http.MethodPatch, base,
		map[string]string{"state": "closed"}, c.ghHeaders())
	return err
}

func (c *issueChannel) ghFindOpen(ctx context.Context, dedupKey string) (number string, ok bool, err error) {
	q := url.QueryEscape(`repo:` + c.repo + ` "[` + dedupKey + `]" is:issue is:open`)
	raw, err := c.issueRequest(ctx, http.MethodGet,
		c.apiBase+"/search/issues?q="+q, nil, c.ghHeaders())
	if err != nil {
		return "", false, err
	}
	var out struct {
		Items []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", false, fmt.Errorf("issue: search decode: %w", err)
	}
	for _, it := range out.Items {
		if strings.Contains(it.Title, "["+dedupKey+"]") {
			return fmt.Sprintf("%d", it.Number), true, nil
		}
	}
	return "", false, nil
}

func (c *issueChannel) sendGitLab(ctx context.Context, msg bellapi.RenderedMessage) error {
	base := c.apiBase + "/api/v4/projects/" + url.PathEscape(c.projectID) + "/issues"
	if !msg.Resolved {
		payload := map[string]any{"title": issueTitle(msg), "body": issueBody(msg)}
		if len(c.labels) > 0 {
			payload["labels"] = strings.Join(c.labels, ",")
		}
		_, err := c.issueRequest(ctx, http.MethodPost, base, payload, c.glHeaders())
		return err
	}
	if msg.DedupKey == "" {
		return nil
	}
	raw, err := c.issueRequest(ctx, http.MethodGet,
		base+"?search="+url.QueryEscape("["+msg.DedupKey+"]")+"&state=opened", nil, c.glHeaders())
	if err != nil {
		return err
	}
	var items []struct {
		IID   int    `json:"iid"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("issue: search decode: %w", err)
	}
	for _, it := range items {
		if !strings.Contains(it.Title, "["+msg.DedupKey+"]") {
			continue
		}
		if _, err := c.issueRequest(ctx, http.MethodPost,
			base+"/"+fmt.Sprint(it.IID)+"/notes",
			map[string]string{"body": "✅ 已恢复：" + msg.Title}, c.glHeaders()); err != nil {
			return err
		}
		_, err := c.issueRequest(ctx, http.MethodPut,
			base+"/"+fmt.Sprint(it.IID),
			map[string]string{"state_event": "close"}, c.glHeaders())
		return err
	}
	return nil
}
