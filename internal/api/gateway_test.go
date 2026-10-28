package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// gatewaySuite builds the API mux the way main.go does: the plain mux for
// TCP and the same mux wrapped with GatewayAuthMiddleware for the unix
// socket listener — the wrapper is the ONLY place X-Trim-* is trusted.
func gatewayProbeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id := gatewayIdentityFrom(r.Context()); id != nil {
			if !id.Admin {
				writeErr(w, http.StatusForbidden, "forbidden", "fnOS admin required")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"via": "gateway"})
			return
		}
		writeErr(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
	}
}

func TestGatewayMiddleware_ParsesIdentityHeaders(t *testing.T) {
	h := GatewayAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := gatewayIdentityFrom(r.Context())
		if id == nil {
			t.Fatal("identity missing in context")
		}
		if id.Username != "admin" || id.UserID != "1000" || !id.Admin {
			t.Fatalf("identity wrong: %+v", id)
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/api/v1/auth/session", nil)
	req.Header.Set("X-Trim-Userid", "1000")
	req.Header.Set("X-Trim-Username", "admin")
	req.Header.Set("X-Trim-Isadmin", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
}

func TestGatewayMiddleware_NoHeaders_NoIdentity(t *testing.T) {
	// The fnOS gateway drops X-Trim-* on some forwarded request types: no
	// identity must surface (falls through to the normal auth path).
	h := GatewayAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gatewayIdentityFrom(r.Context()) != nil {
			t.Fatal("identity must be nil without headers")
		}
		w.WriteHeader(http.StatusOK)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestGatewayAuth_AdminPassesWithoutPassword(t *testing.T) {
	// The core contract: a gateway-verified admin gets in with NO Bell
	// password configured (fresh install opened from the NAS desktop).
	wrapped := GatewayAuthMiddleware(gatewayProbeHandler())
	req := httptest.NewRequest("GET", "/api/v1/auth/session", nil)
	req.Header.Set("X-Trim-Isadmin", "true")
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway admin: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestGatewayAuth_NonAdminForbidden(t *testing.T) {
	wrapped := GatewayAuthMiddleware(gatewayProbeHandler())
	req := httptest.NewRequest("GET", "/api/v1/auth/session", nil)
	req.Header.Set("X-Trim-Isadmin", "false")
	req.Header.Set("X-Trim-Username", "guest")
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: code=%d", rec.Code)
	}
}

func TestGatewayHeaders_UntrustedWithoutMiddleware(t *testing.T) {
	// The same headers on the plain (TCP) mux must be ignored: spoofed
	// X-Trim-* from a direct browser request gains nothing.
	probe := gatewayProbeHandler()
	req := httptest.NewRequest("GET", "/api/v1/auth/session", nil)
	req.Header.Set("X-Trim-Isadmin", "true")
	rec := httptest.NewRecorder()
	probe.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("spoofed headers on TCP mux: code=%d", rec.Code)
	}
}

func TestUnixSocketListener_EndToEnd(t *testing.T) {
	// Integration shape of main.go's wiring: real unix listener + the
	// gateway wrapper + an HTTP client over the socket.
	dir := t.TempDir()
	sock := filepath.Join(dir, "app.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: GatewayAuthMiddleware(gatewayProbeHandler())}
	defer srv.Close()
	go srv.Serve(ln)

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", sock)
		},
	}}
	req, _ := http.NewRequest("GET", "http://unix/api/v1/auth/session", nil)
	req.Header.Set("X-Trim-Isadmin", "true")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unix socket gateway admin: code=%d", resp.StatusCode)
	}
}

func TestStripGatewayPrefix(t *testing.T) {
	h := StripGatewayPrefix(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	cases := []struct{ in, want string }{
		{"/app/mibee-bell/", "/"},
		{"/app/mibee-bell/api/v1/auth/session", "/api/v1/auth/session"},
		{"/app/mibee-bell/assets/x.js", "/assets/x.js"},
		{"/api/v1/events", "/api/v1/events"}, // unprefixed passes through
		{"/", "/"},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.in, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("X-Seen-Path"); got != c.want {
			t.Errorf("%s -> %q, want %q", c.in, got, c.want)
		}
	}
}
