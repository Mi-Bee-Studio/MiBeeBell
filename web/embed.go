// Package web embeds the built SPA (web/dist) and serves it with an
// SPA fallback so /history, /rules, /channels deep links work.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// uiPaths are routes owned by the SPA (everything else under / falls
// through to the Bark-compat route when enabled).
var uiPaths = []string{"/", "/login", "/history", "/rules", "/channels"}

// OwnsPath reports whether p belongs to the embedded UI.
func OwnsPath(p string) bool {
	if strings.HasPrefix(p, "/assets/") || p == "/favicon.svg" || p == "/index.html" {
		return true
	}
	for _, x := range uiPaths {
		if p == x {
			return true
		}
	}
	return false
}

// Handler serves the embedded SPA.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "index.html" || p == "" {
			serveIndex(w, sub)
			return
		}
		if _, err := fs.Stat(sub, p); err == nil {
			// Hashed assets are immutable — cache hard. index.html must
			// never be cached (mobile-app webviews kept stale documents
			// referencing assets that no longer exist = blank window; same
			// lesson as the NVR's SPA-freshness incident).
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			fileServer.ServeHTTP(w, r)
			return
		}
		// SPA deep-link fallback
		serveIndex(w, sub)
	})
}

func serveIndex(w http.ResponseWriter, sub fs.FS) {
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write(index)
}
