// MiBeeBell service worker (PWA M0) — deliberately a PASS-THROUGH.
//
// Why no caching: this deployment's SPA freshness is a hard-won red line —
// the embedded UI must always serve the build shipped inside the binary
// (stale documents referencing evicted hashed assets have caused blank
// windows before, and the server already sets immutable caching for hashed
// /assets and no-store for index.html). A cache layer here could only
// reintroduce that failure class.
//
// The worker exists so the app is installable (manifest + service worker)
// and as the registration point for M1 Web Push (VAPID) once an HTTPS
// deployment posture exists — see docs/p2-design.md §3.

self.addEventListener('install', () => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

// fetch: transparent forward — the network (i.e. the embedded server)
// remains the single source of truth.
self.addEventListener('fetch', () => {});
