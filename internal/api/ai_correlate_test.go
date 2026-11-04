package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// httptestPost/httptestRec keep the harness dependency-free; JSON decode
// uses the package's existing string-based jsonUnmarshal helper.
func httptestPost(path, body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
}
func httptestRec(mux http.Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// newCorrelateAPI wires the handler with an optional cluster annotator.
func newCorrelateAPI(t *testing.T, annotate func(ctx context.Context, clusters []ai.CorrelateCluster)) (*store.DB, http.Handler, string) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: t.TempDir() + "/c.db"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, _ := config.HashPassword("pw123")
	h := New(Config{DB: db, Hub: NewHub(8), Password: hash,
		Auth: auth.New(hash, "test"), AICorrelate: annotate})
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptestPost("/api/v1/auth/login", `{"password":"pw123"}`)
	w := httptestRec(mux, req)
	var lr struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &lr))
	require.NotEmpty(t, lr.Token)
	return db, mux, lr.Token
}

// seedFlap plants 3 same-source_ref notifications (one flap) + 1 unrelated.
func seedFlap(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	for i, ref := range []string{"cam-1", "cam-1", "cam-1", "cam-9"} {
		id := string(rune('a' + i))
		at := now.Add(-time.Duration(i) * time.Minute)
		require.NoError(t, db.InsertEvent(ctx, &bellapi.Event{ID: "e" + id, Source: "mibee-nvr",
			Type: "lost", Severity: "warning", Title: "Device lost " + ref, DedupKey: "mibee-nvr/lost/" + ref,
			FiredAt: at, CreatedAt: at}))
		require.NoError(t, db.InsertNotification(ctx, &store.Notification{ID: id, EventID: "e" + id,
			Severity: "warning", Title: "Device lost " + ref, Body: "b", CreatedAt: at,
			Source: "mibee-nvr", SourceRef: ref}))
	}
}

func TestAICorrelateEndpointAnnotates(t *testing.T) {
	db, mux, token := newCorrelateAPI(t, func(_ context.Context, clusters []ai.CorrelateCluster) {
		for i := range clusters {
			clusters[i].Cause = "LLM: " + clusters[i].Cause
		}
	})
	seedFlap(t, db)

	w, body := doJSON(t, mux, http.MethodGet, "/api/v1/ai/correlate?hours=24", token, "")
	require.Equal(t, http.StatusOK, w.Code)
	clusters := body["clusters"].([]any)
	require.Len(t, clusters, 2, "flap cluster + the unrelated cam-9")
	top := clusters[0].(map[string]any)
	assert.Equal(t, float64(3), top["signals"], "cam-1 flap dominates")
	assert.Contains(t, top["cause"], "LLM:", "annotator replaced the algorithmic cause")
}

func TestAICorrelateWithoutAnnotator(t *testing.T) {
	db, mux, token := newCorrelateAPI(t, nil)
	seedFlap(t, db)

	w, body := doJSON(t, mux, http.MethodGet, "/api/v1/ai/correlate", token, "")
	require.Equal(t, http.StatusOK, w.Code)
	clusters := body["clusters"].([]any)
	require.Len(t, clusters, 2)
	assert.Contains(t, clusters[0].(map[string]any)["cause"], "关联告警", "algorithmic summary stands in")
}
