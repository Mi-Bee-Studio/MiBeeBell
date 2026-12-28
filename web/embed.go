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
// through to the Bark-compat route when enabled). Every SPA page must be
// listed: an omitted page silently breaks under bark_compat=true (the
// Bark route answers it instead of the UI). /settings and /subscriptions
// were exactly that gap until PWA M0; manifest.webmanifest and sw.js join
// them (PWA install assets must not fall through either).
var uiPaths = []string{"/", "/login", "/history", "/rules", "/channels",
	"/subscriptions", "/settings", "/manifest.webmanifest", "/sw.js"}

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
			// Only content-hashed /assets/ are immutable. Root PWA files
			// (sw.js, manifest, favicon) change with releases and must never
			// be pinned for a year (#122).
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			}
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
