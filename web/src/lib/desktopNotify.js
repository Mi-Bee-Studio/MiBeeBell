// Desktop-notification helpers (PWA M0): the SSE `notification` event
// surfaces through the browser Notification API while the page is open —
// offline push (Web Push/VAPID) is M1 and waits on an HTTPS deployment
// posture (docs/p2-design.md §3). Pure decisions are vitest-covered; the
// Notification API itself is injected so tests never need permissions.

const PREF_KEY = 'mibeebell_desktop_notify';

export function notifyPref() {
  try {
    return globalThis.localStorage?.getItem(PREF_KEY) === '1';
  } catch {
    return false;
  }
}

export function setNotifyPref(on) {
  try {
    if (on) globalThis.localStorage?.setItem(PREF_KEY, '1');
    else globalThis.localStorage?.removeItem(PREF_KEY);
  } catch { /* storage unavailable: the toggle just does not persist */ }
}

// notifyPermission: 'granted' | 'denied' | 'default' | '' (unsupported).
export function notifyPermission(NotificationImpl) {
  const N = NotificationImpl ?? globalThis.Notification;
  return typeof N === 'undefined' ? '' : N.permission;
}

export async function requestNotifyPermission(NotificationImpl) {
  const N = NotificationImpl ?? globalThis.Notification;
  if (typeof N === 'undefined') return '';
  try {
    return await N.requestPermission();
  } catch {
    return N.permission;
  }
}

// shouldNotify decides for one SSE notification. pageSurfacesIt means the
// SPA already shows it in the foreground (the notification center is open
// and the tab visible) — then a system popup would be noise, not signal.
// Recoveries are included: the all-clear is worth a popup too (✅ title).
export function shouldNotify({ enabled, permission, pageSurfacesIt, n } = {}) {
  if (!enabled || permission !== 'granted' || pageSurfacesIt) return false;
  return !!(n && (n.ID ?? n.id) && !(n.ReadAt ?? n.read_at));
}

// buildOptions shapes the Notification constructor options. tag dedupes by
// notification id (a re-fired event replaces its popup instead of stacking).
export function buildOptions(n) {
  const body = [n.Source ?? n.source, n.SourceRef ?? n.source_ref].filter(Boolean).join('/');
  return {
    body: body || undefined,
    tag: n.ID ?? n.id,
    // silent: no sound — quiet-hours styling/sound belongs to the channel
    // layer; the browser default ping is enough for M0
  };
}

// show fires the notification through the injected implementation and
// wires the click to the caller's handler (focus + deep link). Returns
// the Notification instance or null (unsupported/denied/constructor threw).
export function show(n, onclick, NotificationImpl) {
  const N = NotificationImpl ?? globalThis.Notification;
  if (typeof N === 'undefined' || N.permission !== 'granted' || !n) return null;
  let inst;
  try {
    inst = new N(n.Title ?? n.title ?? '', buildOptions(n));
  } catch {
    return null;
  }
  if (inst && typeof onclick === 'function') inst.onclick = (e) => onclick(e, n);
  return inst;
}
