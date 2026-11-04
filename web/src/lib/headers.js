// Header text <-> object conversion for the Settings page (OTEL
// exporter headers, enrich-service auth headers). The textarea edits
// "Key: value" lines; the API takes a JSON object. Both directions are
// shared, round-trip tested, and used from one place — this used to be
// hand-parsed twice in Settings.svelte.

// parseHeaders: split on the FIRST colon of each line so values keep
// their own colons (tokens, URLs). Blank/malformed lines are dropped.
export function parseHeaders(text) {
  const out = {};
  if (!text) return out;
  for (const line of String(text).split(/\r?\n/)) {
    const i = line.indexOf(':');
    if (i <= 0) continue;
    const k = line.slice(0, i).trim();
    const v = line.slice(i + 1).trim();
    if (!k) continue;
    out[k] = v;
  }
  return out;
}

// formatHeaders: render back to one "Key: value" line per entry
// (insertion order preserved for a stable textarea display).
export function formatHeaders(obj) {
  if (!obj) return '';
  return Object.entries(obj).map(([k, v]) => `${k}: ${v}`).join('\n');
}
