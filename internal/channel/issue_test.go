package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type issueCapture struct {
	mu      sync.Mutex
	methods []string
	paths   []string
	auths   []string
	bodies  []map[string]any
}

func issueSrv(t *testing.T, searchResp func(int) string) (*httptest.Server, *issueCapture) {
	t.Helper()
	cap := &issueCapture{}
	searchCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		cap.mu.Lock()
		cap.methods = append(cap.methods, r.Method)
		cap.paths = append(cap.paths, r.URL.Path+"?"+r.URL.RawQuery)
		cap.auths = append(cap.auths, r.Header.Get("Authorization")+"|"+r.Header.Get("PRIVATE-TOKEN"))
		cap.bodies = append(cap.bodies, body)
		cap.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/search/issues"):
			searchCalls++
			_, _ = w.Write([]byte(searchResp(searchCalls)))
		case r.URL.Path == "/api/v4/projects/9/issues" && r.Method == http.MethodGet:
			searchCalls++ // gitlab search shares the create path; GET = search
			_, _ = w.Write([]byte(searchResp(searchCalls)))
		default:
			_, _ = w.Write([]byte(`{"number":42,"iid":42}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func issueMsg(resolved bool) bellapi.RenderedMessage {
	return bellapi.RenderedMessage{
		EventID: "ev-9", DedupKey: "dk-9", Severity: bellapi.SeverityError,
		Title: "摄像头cam-1 掉线", Body: "NVR-01 失联", Resolved: resolved, Lang: "zh-CN",
	}
}

func TestIssueGitHubCreate(t *testing.T) {
	srv, cap := issueSrv(t, func(int) string { return `{"items":[]}` })
	ch, err := Build("issue", map[string]string{
		"provider": "github", "repo": "o/r", "token": "ghp_x", "labels": " alert ,ops ",
		"api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), issueMsg(false)))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	assert.Equal(t, "POST", cap.methods[0])
	assert.Equal(t, "/repos/o/r/issues?", cap.paths[0])
	assert.Contains(t, cap.auths[0], "Bearer ghp_x")
	assert.Equal(t, "[dk-9] 摄像头cam-1 掉线", cap.bodies[0]["title"])
	assert.Contains(t, cap.bodies[0]["body"], "event ev-9")
	assert.Equal(t, []any{"alert", "ops"}, cap.bodies[0]["labels"])
}

func TestIssueGitHubResolvedCloses(t *testing.T) {
	srv, cap := issueSrv(t, func(int) string {
		return `{"items":[{"number":42,"title":"[dk-9] 摄像头cam-1 掉线"}]}`
	})
	ch, err := Build("issue", map[string]string{
		"provider": "github", "repo": "o/r", "token": "ghp_x", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), issueMsg(true)))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 3)
	assert.Contains(t, cap.paths[0], "/search/issues?q=")
	assert.Contains(t, cap.paths[0], "%5Bdk-9%5D", "dedup marker URL-encoded in the search")
	assert.Equal(t, "POST", cap.methods[1])
	assert.Contains(t, cap.paths[1], "/repos/o/r/issues/42/comments")
	assert.Contains(t, cap.bodies[1]["body"], "已恢复")
	assert.Equal(t, "PATCH", cap.methods[2])
	assert.Contains(t, cap.paths[2], "/repos/o/r/issues/42")
	assert.Equal(t, "closed", cap.bodies[2]["state"])
}

func TestIssueGitHubResolvedNoMatch(t *testing.T) {
	srv, cap := issueSrv(t, func(int) string { return `{"items":[]}` })
	ch, err := Build("issue", map[string]string{
		"provider": "github", "repo": "o/r", "token": "ghp_x", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), issueMsg(true)), "no match = best-effort no-op")
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 1, "only the search ran; nothing was commented or closed")
}

func TestIssueGitLabCreateAndClose(t *testing.T) {
	srv, cap := issueSrv(t, func(int) string {
		return `[{"iid":42,"title":"[dk-9] 摄像头cam-1 掉线"}]`
	})
	ch, err := Build("issue", map[string]string{
		"provider": "gitlab", "project_id": "9", "token": "glt", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), issueMsg(false)))
	require.NoError(t, ch.Send(context.Background(), issueMsg(true)))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.paths, 4)
	assert.Contains(t, cap.paths[0], "/api/v4/projects/9/issues")
	assert.Contains(t, cap.auths[0], "PRIVATE-TOKEN: glt"[:0]+"|glt", "gitlab uses PRIVATE-TOKEN")
	assert.Contains(t, cap.paths[1], "search=%5Bdk-9%5D")
	assert.Contains(t, cap.paths[1], "state=opened")
	assert.Equal(t, "POST", cap.methods[2])
	assert.Contains(t, cap.paths[2], "/issues/42/notes")
	assert.Equal(t, "PUT", cap.methods[3])
	assert.Contains(t, cap.paths[3], "/issues/42")
	assert.Equal(t, "close", cap.bodies[3]["state_event"])
}

func TestIssueResolvedNoDedupKey(t *testing.T) {
	srv, cap := issueSrv(t, func(int) string { return `{"items":[]}` })
	ch, err := Build("issue", map[string]string{
		"provider": "github", "repo": "o/r", "token": "ghp_x", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Severity: bellapi.SeverityError, Title: "T", Body: "B", Resolved: true}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Empty(t, cap.paths, "nothing to pair against, nothing to do")
}

func TestIssueBuildValidation(t *testing.T) {
	_, err := Build("issue", map[string]string{"token": "t"})
	assert.ErrorContains(t, err, `"repo"`)
	_, err = Build("issue", map[string]string{"provider": "gitlab", "token": "t"})
	assert.ErrorContains(t, err, `"project_id"`)
	_, err = Build("issue", map[string]string{"provider": "gitea", "token": "t"})
	assert.ErrorContains(t, err, "provider")
	_, err = Build("issue", map[string]string{"repo": "o/r"})
	assert.ErrorContains(t, err, `"token"`)
}
