package api

import (
	"context"
	"net/http"
	"strings"
)

// fnOS unified-gateway integration (same pattern as MiBeeNvr, issue #394
// there): the NAS gateway validates the fnOS user's desktop session, then
// forwards the request to a Unix socket inside the app's install directory
// and injects the verified identity as headers:
//
//	X-Trim-Userid:   1000
//	X-Trim-Isadmin:  true | false
//	X-Trim-Username: admin
//
// GatewayAuthMiddleware must be mounted ONLY on the Unix-socket listener
// (main.go does so when server.unix_socket is configured): on the TCP
// listener the same headers are untrusted and ignored — a browser hitting
// :9080 directly still needs the normal JWT login. That asymmetry IS the
// "desktop embed = no login, direct access = login" contract.
//
// The via-gateway marker is set unconditionally (even without identity
// headers) because the fnOS gateway's WebSocket-forwarding path drops the
// X-Trim-* headers — observed in production fnOS by the NVR project. Bell's
// SSE stream is plain HTTP and keeps them, but the marker costs nothing.

// GatewayIdentity is the fnOS-gateway-verified user context of a request.
type GatewayIdentity struct {
	Username string
	UserID   string
	Admin    bool
}

type gatewayContextKey struct{}

// GatewayAuthMiddleware extracts the trusted X-Trim-* identity into the
// request context. Mount on the gateway (Unix socket) listener only.
func GatewayAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := &GatewayIdentity{
			UserID:   strings.TrimSpace(r.Header.Get("X-Trim-Userid")),
			Username: strings.TrimSpace(r.Header.Get("X-Trim-Username")),
			Admin:    strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Trim-Isadmin")), "true"),
		}
		ctx := r.Context()
		// Any X-Trim-* header means the gateway forwarded this request (the
		// gateway may send a subset of the three — trust what arrives; the
		// socket mount point is the trust boundary, not header completeness).
		if id.Username != "" || id.UserID != "" || r.Header.Get("X-Trim-Isadmin") != "" {
			ctx = context.WithValue(ctx, gatewayContextKey{}, id)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// gatewayIdentityFrom returns the gateway-verified identity, if the request
// arrived through the trusted listener carrying X-Trim-* headers.
func gatewayIdentityFrom(ctx context.Context) *GatewayIdentity {
	id, _ := ctx.Value(gatewayContextKey{}).(*GatewayIdentity)
	return id
}

// gatewayPrefix is the fnOS gateway mount path of the embedded UI. The
// gateway forwards request paths WITH this prefix; the app's mux serves
// root-relative paths. Mounted only on the gateway (Unix socket) listener.
const gatewayPrefix = "/app/mibee-bell"

// stripGatewayPrefix removes the gateway mount prefix so the plain mux
// (which serves / and /api/v1/... root-relative) can serve gateway
// requests. Without the prefix the request passes through unchanged.
func stripGatewayPrefix(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, gatewayPrefix) {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, gatewayPrefix)
			if r.URL.Path == "" {
				r.URL.Path = "/"
			}
		}
		next.ServeHTTP(w, r)
	})
}

// StripGatewayPrefix is the exported form used by main.go when wiring the
// gateway (Unix socket) listener.
func StripGatewayPrefix(next http.Handler) http.Handler { return stripGatewayPrefix(next) }
