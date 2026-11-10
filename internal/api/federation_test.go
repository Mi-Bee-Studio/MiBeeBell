package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/federation"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newFedAPI builds a handler with the accept policy set and (optionally) a
// site registry, on a fresh DB. Returns the DB, the mux, and a JWT for the
// authed endpoints.
func newFedAPI(t *testing.T, accept config.FederationAccept, sites []config.FederationSite, statuses []federation.SiteStatus) (*store.DB, *http.ServeMux, string) {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "fed.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	h := New(Config{
		DB: db, Hub: NewHub(64), Password: hash, Auth: auth.New(hash, "test"),
		BaseCfg: &config.Config{Federation: config.Federation{Accept: accept, Sites: sites}},
		FederationSites: func() ([]config.FederationSite, []federation.SiteStatus) {
			return sites, statuses
		},
	})
	mux := http.NewServeMux()
	h.Register(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var login struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &login))
	require.NotEmpty(t, login.Token)
	return db, mux, login.Token
}

func fedPush(mux *http.ServeMux, token string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/federation/silence", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// Acceptance is dark by default: 404 whether or not a token is presented.
func TestFederationAcceptDisabledIs404(t *testing.T) {
	_, mux, _ := newFedAPI(t, config.FederationAccept{}, nil, nil)
	w := fedPush(mux, "anything", `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestFederationAcceptAuthAndOrigin(t *testing.T) {
	_, mux, _ := newFedAPI(t, config.FederationAccept{
		Enabled: true, Token: "sekrit", AllowedOrigins: []string{"center"},
	}, nil, nil)

	assert.Equal(t, http.StatusUnauthorized, fedPush(mux, "wrong", `{}`).Code)
	assert.Equal(t, http.StatusForbidden, fedPush(mux, "sekrit",
		`{"origin":"evil","op":"upsert","silence":{"match":{"source":"x"}}}`).Code)
	assert.Equal(t, http.StatusBadRequest, fedPush(mux, "sekrit",
		`{"origin":"center","op":"nuke","silence":{"match":{"source":"x"}}}`).Code)
}

func TestFederationAcceptUpsertAndDurationCap(t *testing.T) {
	db, mux, _ := newFedAPI(t, config.FederationAccept{
		Enabled: true, Token: "sekrit", AllowedOrigins: []string{"center"},
		MaxDurationHours: 2,
	}, nil, nil)

	starts := time.Now().UnixMilli()
	// window beyond the cap → rejected
	over := fedPush(mux, "sekrit", `{"origin":"center","op":"upsert","silence":{`+
		`"match":{"source":"mibee-nvr"},"starts_at":`+itoa(starts)+`,"ends_at":`+itoa(starts+3*3600_000)+`}}`)
	assert.Equal(t, http.StatusBadRequest, over.Code)
	assert.Contains(t, over.Body.String(), "too_long")

	// within the cap → lands as a local row stamped federation/center
	ok := fedPush(mux, "sekrit", `{"origin":"center","op":"upsert","silence":{`+
		`"match":{"source":"mibee-nvr"},"starts_at":`+itoa(starts)+`,"ends_at":`+itoa(starts+3600_000)+`,"comment":"net upgrade"}}`)
	require.Equal(t, http.StatusCreated, ok.Code)
	rows, err := db.ListSilences(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "federation/center", rows[0].CreatedBy)
	assert.False(t, rows[0].Federated, "member-side copy is not itself pushable")
	assert.Equal(t, "net upgrade", rows[0].Comment)
}

// The center may only retract its own windows: a content-matched delete
// removes the pushed row, a local window is untouchable.
func TestFederationAcceptDeleteContentMatchedAndGuarded(t *testing.T) {
	db, mux, _ := newFedAPI(t, config.FederationAccept{
		Enabled: true, Token: "sekrit", AllowedOrigins: []string{"center"},
	}, nil, nil)

	// local window created by the admin path
	local := &store.Silence{Match: mustMatchSource("local-src"), StartsAt: time.Now(),
		EndsAt: time.Now().Add(time.Hour), CreatedBy: "admin"}
	require.NoError(t, db.InsertSilence(context.Background(), local))

	starts := time.Now().UnixMilli()
	w := fedPush(mux, "sekrit", `{"origin":"center","op":"upsert","silence":{`+
		`"match":{"source":"mibee-nvr"},"starts_at":`+itoa(starts)+`,"ends_at":`+itoa(starts+3600_000)+`}}`)
	require.Equal(t, http.StatusCreated, w.Code)

	// content-matched delete of the pushed window
	del := fedPush(mux, "sekrit", `{"origin":"center","op":"delete","silence":{`+
		`"starts_at":`+itoa(starts)+`,"ends_at":`+itoa(starts+3600_000)+`}}`)
	require.Equal(t, http.StatusOK, del.Code)
	rows, _ := db.ListSilences(context.Background())
	require.Len(t, rows, 1)
	assert.Equal(t, "admin", rows[0].CreatedBy, "only the federated row was removed")

	// trying to delete the local row by its id through the federation
	// surface → forbidden (center never reaches local windows)
	guarded := fedPush(mux, "sekrit", `{"origin":"center","op":"delete","silence":{"id":`+itoa(rows[0].ID)+`}}`)
	assert.Equal(t, http.StatusForbidden, guarded.Code)
}

func TestFederationSitesEndpoint(t *testing.T) {
	db, mux, token := newFedAPI(t, config.FederationAccept{}, []config.FederationSite{
		{Name: "home", URL: "https://bell-home.local:9080", Token: "t"},
	}, []federation.SiteStatus{
		{Name: "home", LastOK: true, HasPush: true, LastAt: 123},
	})
	// feed one event under the site's forward-source convention
	_, err := db.ExecContext(context.Background(),
		`INSERT INTO events (id, source, source_ref, type, severity, title, body, tags_json, dedup_key, dedup_count, fired_at, raw_json, created_at)
		 VALUES ('e1','bell-home','','custom','info','t','b','{}','k',1,?,'',?)`,
		time.Now().UnixMilli(), time.Now().UnixMilli())
	require.NoError(t, err)

	hreq := httptest.NewRequest(http.MethodGet, "/api/v1/federation/sites", nil)
	hreq.Header.Set("Authorization", "Bearer "+token)
	hw := httptest.NewRecorder()
	mux.ServeHTTP(hw, hreq)
	require.Equal(t, http.StatusOK, hw.Code)

	var resp struct {
		Sites  []map[string]any `json:"sites"`
		Accept map[string]any   `json:"accept"`
	}
	require.NoError(t, json.Unmarshal(hw.Body.Bytes(), &resp))
	require.Len(t, resp.Sites, 1)
	site := resp.Sites[0]
	assert.Equal(t, "home", site["name"])
	push, _ := site["push"].(map[string]any)
	assert.Equal(t, true, push["last_ok"])
	assert.NotZero(t, site["events_24h"], "forwarded event counted")
	assert.NotZero(t, site["last_event_at"])
	assert.Equal(t, false, resp.Accept["enabled"])
}

func mustMatchSource(src string) rule.Match { return rule.Match{Source: src} }
