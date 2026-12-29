// Notification list filtering — pure functions extracted from
// History.svelte so the exact behaviour behind the severity segment,
// unread toggle, and search box is unit-testable.
import { parseTs } from './time.js';

// pascal reads a field that may arrive PascalCase (Go JSON) or
// snake_case (re-encoded proxies).
export function pascal(n, k) {
  if (!n) return undefined;
  return n[k] ?? n[k.toLowerCase()];
}

// filterNotifications({sev, unreadOnly, search}) → the visible list.
// search is case-insensitive substring over title/source/body/sourceref.
export function filterNotifications(list, { sev = '', unreadOnly = false, search = '', source = '' } = {}) {
  const q = search.trim().toLowerCase();
  return list.filter((n) => {
    if (sev && pascal(n, 'Severity') !== sev) return false;
    if (source && pascal(n, 'Source') !== source) return false; // exact match, not substring
    if (unreadOnly && pascal(n, 'ReadAt')) return false;
    if (q) {
      const hay = `${pascal(n, 'Title') ?? ''} ${pascal(n, 'Source') ?? ''} ${pascal(n, 'Body') ?? ''} ${pascal(n, 'SourceRef') ?? ''}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

// unreadCount: items with no ReadAt (null/undefined/empty = unread).
export function unreadCount(list) {
  return list.filter((n) => !pascal(n, 'ReadAt')).length;
}

// dayStart: local midnight (ms) of the instant `now` — the boundary the
// overview "today" cards use. Unparseable / missing input → 0 so it can
// never match a real timestamp (a garbage date must not count as today).
export function dayStart(now) {
  const ms = typeof now === 'number' ? now : parseTs(now);
  if (!ms) return 0;
  const d = new Date(ms);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
}

// overviewStats: the three header cards (today / today-critical /
// unread) in one pass over the list — previously hand-computed twice
// in History.svelte with duplicated day-boundary logic.
export function overviewStats(list, now = Date.now()) {
  const start = dayStart(now);
  let today = 0;
  let critical = 0;
  let unread = 0;
  for (const n of list) {
    if (!pascal(n, 'ReadAt')) unread += 1;
    if (!start) continue;
    if (parseTs(pascal(n, 'CreatedAt')) < start) continue;
    today += 1;
    // a recovery carries the severity of what recovered — not an alert
    if (pascal(n, 'Severity') === 'critical' && !pascal(n, 'Resolved')) critical += 1;
  }
  return { today, critical, unread };
}

// aiSummaryOf recovers the AI-generated summary prepended to a notification
// body ("<summary>\n\n<original body>") by comparing against the original
// ingested event. Empty when no summary was added or the event is gone.
export function aiSummaryOf(n, ev) {
  if (!n || !ev) return '';
  const raw = String(pascal(ev, 'Body') ?? '');
  const out = String(pascal(n, 'Body') ?? '');
  if (!raw || !out.endsWith('\n\n' + raw)) return '';
  return out.slice(0, out.length - raw.length - 2).trim();
}

// aiStateOf reports what AI actually did to THIS notification:
// 'degraded' (analyzer failed, annotation present) | 'applied' (summary added)
// | 'none' (untouched). Never echoes global analyzer configuration.
export function aiStateOf(n, ev) {
  const st = String(pascal(n, 'AIStatus') ?? '');
  const body = String(pascal(n, 'Body') ?? '');
  if (st || body.includes('[AI增强降级]')) return 'degraded';
  if (aiSummaryOf(n, ev)) return 'applied';
  return 'none';
}
