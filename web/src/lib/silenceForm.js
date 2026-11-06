// Maintenance-window (silence v2) form logic — pure functions behind the
// silence manager modal and the per-notification "silence this" actions.
// The backend (POST /silences) already accepts match selectors, absolute
// starts/ends windows and daily "HH:MM-HH:MM" cron windows; this module
// only shapes and validates the UI's input.

import { normalizeSelector, parseTags } from './ruleExpr.js';

// parseTags moved to ruleExpr.js (rules and silences share the selector
// shape); re-exported so existing imports keep working.
export { parseTags };

// Scoped quick-silence durations offered on a notification card.
export const SILENCE_SCOPED_DURATIONS = [
  { label: '1h', ms: 3600_000 },
  { label: '6h', ms: 6 * 3600_000 },
  { label: '24h', ms: 24 * 3600_000 },
];

// scopedMatchFrom prefills a silence selector from a notification plus its
// event (GET /events/{id}): exact source + the event's real type.
// Notifications have NO Type field (store shape), and source_ref is a
// device id — NOT a type — so without the event there is no type at all:
// a fabricated selector would match nothing and the "silence" would
// silently no-op. Fields are read in both casings directly.
export function scopedMatchFrom(n, ev = null) {
  return {
    source: String(ev?.Source || n?.Source || n?.source || ''),
    type: String(ev?.Type ?? n?.Type ?? n?.type ?? ''),
    tags: {},
  };
}

const DAILY_RE = /^\d{2}:\d{2}-\d{2}:\d{2}$/;

// validDailyWindow checks ranges beyond the shape: hours 0-23, minutes 0-59.
function validDailyWindow(s) {
  if (!DAILY_RE.test(s)) return false;
  const [a, b] = s.split('-');
  for (const hm of [a, b]) {
    const [h, m] = hm.split(':').map(Number);
    if (h > 23 || m > 59) return false;
  }
  return true;
}

// validateSilenceForm returns a list of error keys (empty = valid):
//   selector — at least one of source/type/tags/expression must narrow the
//              silence (a lone "*" is "any", so it does not count)
//   window   — absolute mode needs ends > starts
//   cron     — daily mode needs a strict in-range "HH:MM-HH:MM"
export function validateSilenceForm(f) {
  const errs = [];
  const tags = parseTags(f.tagsText);
  if (!normalizeSelector(f.source) && !normalizeSelector(f.type) && Object.keys(tags).length === 0
    && !String(f.expr ?? '').trim()) {
    errs.push('selector');
  }
  if (f.mode === 'daily') {
    if (!validDailyWindow(String(f.cron ?? '').trim())) errs.push('cron');
  } else if (!(Number(f.ends) > Number(f.starts))) {
    errs.push('window');
  }
  return errs;
}
