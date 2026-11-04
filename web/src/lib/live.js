// Live SSE bus: connects to /api/stream (token via query — EventSource
// cannot send headers), fans events out to subscribers, and reconnects
// with backoff. Pure parts (URL build / backoff) are vitest-covered;
// the transport is injectable for tests.
import { request } from './api.js';

let subs = [];

export const live = {
  connected: false,
  lastEventId: 0,
  subscribe(fn) {
    subs = [...subs, fn];
    return () => { subs = subs.filter((f) => f !== fn); };
  },
  emit(ev) { for (const fn of subs) fn(ev); },
};

export function streamURL(token, base = '') {
  return `${base}api/stream?token=${encodeURIComponent(token)}`;
}

// backoffMs: 1s,2s,4s… capped at 30s for attempt n (0-based).
export function backoffMs(attempt) {
  return Math.min(1000 * 2 ** Math.max(0, attempt), 30000);
}

let es = null;
let attempt = 0;
let retryTimer = null;

export function stopLive() {
  attempt = 0;
  if (retryTimer) { clearTimeout(retryTimer); retryTimer = null; }
  if (es) { es.close(); es = null; }
  if (live.connected) {
    live.connected = false;
    live.emit({ kind: 'status', connected: false });
  }
}

export async function startLive({ fetchToken, createSource } = {}) {
  const mkToken = fetchToken || (async () => {
    const r = await request('POST', '/auth/stream-token', {});
    return r.stream_token;
  });
  const Ctor = createSource || globalThis.EventSource?.bind(globalThis);
  if (retryTimer) { clearTimeout(retryTimer); retryTimer = null; }
  let token;
  try {
    token = await mkToken();
  } catch {
    return scheduleReconnect({ fetchToken: mkToken, createSource: Ctor });
  }
  if (!Ctor) return; // no EventSource available: pages fall back to polling
  if (es) { es.close(); es = null; }
  es = new Ctor(streamURL(token));
  es.onopen = () => {
    attempt = 0;
    live.connected = true;
    live.emit({ kind: 'status', connected: true });
  };
  es.onerror = () => scheduleReconnect({ fetchToken: mkToken, createSource: Ctor });
  for (const kind of ['notification', 'delivery', 'escalation', 'ai_gate']) {
    es.addEventListener(kind, (e) => {
      let data = null;
      try { data = JSON.parse(e.data); } catch { data = {}; }
      if (e.lastEventId) live.lastEventId = Number(e.lastEventId) || 0;
      live.emit({ kind, data });
    });
  }
}

function scheduleReconnect(opts) {
  if (es) { es.close(); es = null; }
  if (live.connected) {
    live.connected = false;
    live.emit({ kind: 'status', connected: false });
  }
  if (retryTimer) return; // a reconnect is already scheduled
  const wait = backoffMs(attempt++);
  retryTimer = setTimeout(() => {
    retryTimer = null;
    startLive(opts);
  }, wait);
  live.emit({ kind: 'reconnect', inMs: wait });
}
