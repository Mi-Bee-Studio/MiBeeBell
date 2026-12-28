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

export function streamURL(token, base = '', after = 0) {
  const u = `${base}api/stream?token=${encodeURIComponent(token)}`;
  return after ? `${u}&last_event_id=${encodeURIComponent(after)}` : u;
}

// backoffMs: 1s,2s,4s… capped at 30s for attempt n (0-based).
export function backoffMs(attempt) {
  return Math.min(1000 * 2 ** Math.max(0, attempt), 30000);
}

// liveChipState is the stream chip a page shows: 'on' while connected,
// 'connecting' until the view has seen any status/reconnect (a fresh load
// is not an outage), then 'reconnecting' if events had flowed or 'off'.
export function liveChipState({ connected, seen, lastEventId }) {
  if (connected) return 'on';
  if (!seen) return 'connecting';
  return lastEventId ? 'reconnecting' : 'off';
}

let es = null;
let attempt = 0;
let retryTimer = null;
// Session generation: a 401 on /auth/stream-token triggers api.js's
// signalAuthLost → stopLive(), but startLive's catch used to schedule a
// reconnect anyway, leaving an infinite background poll after logout.
let stopped = true;
let generation = 0;

export function stopLive() {
  stopped = true;
  generation++;
  attempt = 0;
  live.lastEventId = 0;
  if (retryTimer) { clearTimeout(retryTimer); retryTimer = null; }
  if (es) { es.close(); es = null; }
  if (live.connected) {
    live.connected = false;
    live.emit({ kind: 'status', connected: false });
  }
}

const alive = (gen) => !stopped && generation === gen;

export async function startLive({ fetchToken, createSource, _gen } = {}) {
  stopped = false;
  const gen = _gen ?? generation;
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
    if (alive(gen)) return scheduleReconnect({ fetchToken: mkToken, createSource: Ctor, _gen: gen });
    return;
  }
  if (!alive(gen)) return;
  if (!Ctor) return; // no EventSource available: pages fall back to polling
  if (es) { es.close(); es = null; }
  // Initial connect asks the server to skip the replay ring ('latest') so a
  // fresh page does not re-toast old alerts; reconnects carry the numeric
  // cursor so only events missed during the outage replay (#120).
  const src = new Ctor(streamURL(token, '', live.lastEventId || 'latest'));
  es = src;
  // Every handler checks it still owns the bus slot: a superseded source
  // can deliver a queued open/error after its replacement was created.
  const owned = () => alive(gen) && es === src;
  src.onopen = () => {
    if (!owned()) return;
    attempt = 0;
    live.connected = true;
    live.emit({ kind: 'status', connected: true });
  };
  src.onerror = () => {
    if (!owned()) return;
    scheduleReconnect({ fetchToken: mkToken, createSource: Ctor, _gen: gen });
  };
  const KINDS = [
    'notification', 'delivery', 'escalation', 'silence', 'config', 'gate',
    'heartbeat', 'mesh', 'federation', 'ai',
  ];
  for (const kind of KINDS) {
    src.addEventListener(kind, (e) => {
      if (!owned()) return;
      const id = Number(e.lastEventId) || 0;
      // Replay guard: an event already seen (or older than the cursor) is
      // dropped so reconnects never re-fire notifications/toasts (#120).
      if (id && id <= live.lastEventId) return;
      let data = null;
      try { data = JSON.parse(e.data); } catch { data = {}; }
      if (id) live.lastEventId = id;
      live.emit({ kind, data, id });
    });
  }
}

function scheduleReconnect(opts) {
  const gen = opts._gen;
  if (!alive(gen)) return;
  if (es) { es.close(); es = null; }
  if (live.connected) {
    live.connected = false;
    live.emit({ kind: 'status', connected: false });
  }
  if (retryTimer) return; // a reconnect is already scheduled
  const wait = backoffMs(attempt++);
  retryTimer = setTimeout(() => {
    retryTimer = null;
    if (!alive(gen)) return;
    startLive(opts);
  }, wait);
  live.emit({ kind: 'reconnect', inMs: wait });
}
