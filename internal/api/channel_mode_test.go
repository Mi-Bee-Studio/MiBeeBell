package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #111: channel mode contract — broadcast requires recipient fields at
// creation, template leaves them to subscriber overrides; template channels
// are rejected by rules / escalate_to / channel test / digest.
func TestChannelModeBroadcastTemplateContract(t *testing.T) {
	db, h, token := newTestAPI(t)

	// template create (lowercase JSON key works too)
	w, tmpl := doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"tmpl","Type":"webhook","ConfigJSON":"{\"secret\":\"s\"}","mode":"template"}`)
	require.Equal(t, http.StatusCreated, w.Code, tmpl)
	assert.Equal(t, "template", tmpl["Mode"])
	id := int64(tmpl["ID"].(float64))

	// template channel test → 400 with guidance
	w, out := doJSON(t, h, http.MethodPost, "/api/v1/channels/tmpl/test", token, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "template_channel", out["error"].(map[string]any)["code"])

	// broadcast missing recipient → 400
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"bad-b","Type":"telegram","ConfigJSON":"{\"token\":\"t\"}"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "recipient_required", out["error"].(map[string]any)["code"])

	// broadcast with recipient → 201, default mode broadcast
	w, bcast := doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"b","Type":"telegram","ConfigJSON":"{\"token\":\"t\",\"chat_id\":\"42\"}"}`)
	require.Equal(t, http.StatusCreated, w.Code, bcast)
	assert.Equal(t, "broadcast", bcast["Mode"])

	// template on a type with no recipient field → 400
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/channels", token,
		`{"Name":"w","Type":"wecom_robot","ConfigJSON":"{\"key\":\"k\"}","Mode":"template"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "no_recipient_fields", out["error"].(map[string]any)["code"])

	// rule referencing a template channel (Channels or EscalateTo) → 400
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r-bad","Match":{},"Channels":["tmpl"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "template_channel", out["error"].(map[string]any)["code"])
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r-bad2","Match":{},"Channels":["b"],"EscalateTo":["tmpl"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "template_channel", out["error"].(map[string]any)["code"])
	w, _ = doJSON(t, h, http.MethodPost, "/api/v1/rules", token,
		`{"Name":"r-ok","Match":{},"Channels":["b"]}`)
	assert.Equal(t, http.StatusCreated, w.Code)

	// PUT without Mode keeps the stored template mode
	w, upd := doJSON(t, h, http.MethodPut, "/api/v1/channels/"+itoa(id), token,
		`{"Name":"tmpl","Type":"webhook","ConfigJSON":"{\"secret\":\"s2\"}","Enabled":true}`)
	require.Equal(t, http.StatusOK, w.Code, upd)
	assert.Equal(t, "template", upd["Mode"])

	// subscription on template without overrides → 400; with url override →
	// 201 and the subscription test delivers to the subscriber's own URL.
	var gotURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/subscriptions", token,
		`{"Name":"no-addr","Match":{},"Channel":"tmpl","Enabled":true}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "recipient_required", out["error"].(map[string]any)["code"])

	// Change the template channel config to allow our test server host? The
	// per-subscriber URL override is the recipient field itself.
	w, sub := doJSON(t, h, http.MethodPost, "/api/v1/subscriptions", token,
		`{"Name":"alice","Match":{},"Channel":"tmpl","Overrides":{"url":"`+srv.URL+`/alice"},"Enabled":true}`)
	require.Equal(t, http.StatusCreated, w.Code, sub)
	subID := int64(sub["ID"].(float64))
	w, out = doJSON(t, h, http.MethodPost, "/api/v1/subscriptions/"+itoa(subID)+"/test", token, "")
	require.Equal(t, http.StatusOK, w.Code, out)
	assert.Equal(t, "/alice", gotURL, "template recipient supplied by the subscriber override")
	_ = db
}

// #111: digest settings reject template channels (broadcast-only surface).
func TestDigestRejectsTemplateChannel(t *testing.T) {
	db, _, _ := newTestAPI(t)
	require.NoError(t, db.InsertChannel(context.Background(), &store.Channel{
		Name: "digest-tmpl", Type: "ntfy", ConfigJSON: `{}`, Enabled: true, Mode: store.ChannelModeTemplate,
	}))
	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	cfgPath := filepath.Join(t.TempDir(), "bell.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  path: \"/tmp/x.db\"\n"), 0o600))
	loaded, err := config.Load(cfgPath)
	require.NoError(t, err)
	am := auth.New(hash, "test")
	h := New(Config{DB: db, Hub: NewHub(8), Password: hash, Auth: am, BaseCfg: &loaded, CfgPath: cfgPath})
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, req)
	require.Equal(t, http.StatusOK, rw.Code)
	var login struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rw.Body.Bytes(), &login))

	w, out := sectionReq(t, mux, login.Token, http.MethodPut, "/api/v1/settings/digest",
		`{"enabled":true,"hour":8,"channels":["digest-tmpl"],"min_count":1}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "template_channel", out["error"].(map[string]any)["code"])
}
