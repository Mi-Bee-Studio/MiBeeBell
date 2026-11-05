// Maintenance-window (silence v2) form logic — pure functions behind the
// silence manager modal and the per-notification "silence this" actions.
// The backend (POST /silences) already accepts match selectors, absolute
// starts/ends windows and daily "HH:MM-HH:MM" cron windows; this module
// only shapes and validates the UI's input.

import { pascal } from './notifFilter.js';

// Scoped quick-silence durations offered on a notification card.
export const SILENCE_SCOPED_DURATIONS = [
  { label: '1h', ms: 3600_000 },
  { label: '6h', ms: 6 * 3600_000 },
  { label: '24h', ms: 24 * 3600_000 },
];

// scopedMatchFrom prefills a silence selector from a notification:
// exact source + the event type when the notification carries one.
// Notifications have NO Type field (store shape), and source_ref is a
// device id — NOT a type — so there is no type fallback: a fabricated
// selector would match nothing and the "silence" would silently no-op.
// Fields are read in both casings directly — pascal() does not cover
// snake_case keys.
export function scopedMatchFrom(n) {
  return {
    source: String(n?.Source ?? n?.source ?? ''),
    type: String(n?.Type ?? n?.type ?? ''),
    tags: {},
  };
}

// parseTags reads the "k=v, k2=v2" textarea into the match tag map.
// Values may contain '=' (first split wins); empty fragments are dropped.
export function parseTags(text) {
  const out = {};
  for (const part of String(text ?? '').split(',')) {
    const frag = part.trim();
    if (!frag || !frag.includes('=')) continue;
    const i = frag.indexOf('=');
    const k = frag.slice(0, i).trim();
    const v = frag.slice(i + 1).trim();
    if (k) out[k] = v;
  }
  return out;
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
//   selector — at least one of source/type/tags must narrow the silence
//   window   — absolute mode needs ends > starts
//   cron     — daily mode needs a strict in-range "HH:MM-HH:MM"
export function validateSilenceForm(f) {
  const errs = [];
  const tags = parseTags(f.tagsText);
  if (!String(f.source ?? '').trim() && !String(f.type ?? '').trim() && Object.keys(tags).length === 0) {
    errs.push('selector');
  }
  if (f.mode === 'daily') {
    if (!validDailyWindow(String(f.cron ?? '').trim())) errs.push('cron');
  } else if (!(Number(f.ends) > Number(f.starts))) {
    errs.push('window');
  }
  return errs;
}
