// Hash-route query parsing: the SPA uses hash routing (#/history), and
// deep links carry a query in the hash (#/history?event=<id>). Extracted
// pure so the routing contract is testable.

// parseHash splits a raw location.hash (without '#') into the normalized
// page path and its query params. '?event=x' without a path means /history.
export function parseHash(raw) {
  const s = String(raw ?? '');
  const qIdx = s.indexOf('?');
  const pathPart = qIdx >= 0 ? s.slice(0, qIdx) : s;
  const queryPart = qIdx >= 0 ? s.slice(qIdx + 1) : '';
  const path = pathPart || '/history';
  return { path, params: new URLSearchParams(queryPart) };
}

// deepLink builds the notification-center deep link for one notification.
export function deepLink(id) {
  return id ? `#/history?event=${encodeURIComponent(id)}` : '#/history';
}
