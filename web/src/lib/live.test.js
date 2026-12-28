import { afterEach, describe, it, expect, vi } from 'vitest';
import { streamURL, backoffMs, liveChipState, startLive, stopLive, live } from './live.js';

// Minimal EventSource double: records instances so a test can drive open /
// error on a specific source and tell which one is still current.
const sources = [];
class FakeES {
  constructor(url) {
    this.url = url; this.closed = false; this.handlers = {};
    sources.push(this);
  }
  addEventListener(kind, fn) { (this.handlers[kind] ??= []).push(fn); }
  close() { this.closed = true; }
  open() { this.onopen?.(); }
  error() { this.onerror?.(); }
}
afterEach(() => { stopLive(); sources.length = 0; });

// Token fetch the test resolves by hand, so two startLive calls can
// overlap in a controlled order.
function deferredTokens() {
  const resolvers = [];
  const fetchToken = () => new Promise((res) => resolvers.push(res));
  return { fetchToken, resolvers };
}

describe('liveChipState', () => {
  it('connected reads live — including a view mounted after the stream came up', () => {
    // the regression: a page opened after connect got no status event and
    // showed "offline" while live events kept arriving
    expect(liveChipState({ connected: true, seen: false, lastEventId: 0 })).toBe('on');
  });
  it('before any status of this session: connecting, not an outage', () => {
    expect(liveChipState({ connected: false, seen: false, lastEventId: 0 })).toBe('connecting');
  });
  it('dropped after events flowed: reconnecting; never got going: off', () => {
    expect(liveChipState({ connected: false, seen: true, lastEventId: 42 })).toBe('reconnecting');
    expect(liveChipState({ connected: false, seen: true, lastEventId: 0 })).toBe('off');
  });
});

describe('reconnect ownership', () => {
  it('a stale source error cannot tear down the current stream', async () => {
    const { fetchToken, resolvers } = deferredTokens();
    const p1 = startLive({ fetchToken, createSource: FakeES });
    resolvers[0]('t1');
    await p1;
    const first = sources[0];

    // a second startLive supersedes the first (effect re-run, manual retry)
    const p2 = startLive({ fetchToken, createSource: FakeES });
    resolvers[1]('t2');
    await p2;
    const second = sources[1];
    second.open();
    expect(live.connected).toBe(true);

    // the superseded source errors late: it must not close or mark down
    // the live one (the regression: chip stuck on "reconnecting" while
    // the stream request was still open)
    first.error();
    expect(live.connected).toBe(true);
    expect(second.closed).toBe(false);
  });
});

describe('session loss', () => {
  it('401 → stopLive does not schedule a background reconnect loop', async () => {
    vi.useFakeTimers();
    let calls = 0;
    const events = [];
    const off = live.subscribe((e) => events.push(e));
    const fail401 = async () => {
      calls++;
      stopLive(); // api.js signalAuthLost fires before the rejected promise
      throw new Error('unauthorized');
    };
    await startLive({ fetchToken: fail401, createSource: FakeES });
    vi.runAllTimers();
    expect(calls).toBe(1);
    expect(events.filter((e) => e.kind === 'reconnect')).toHaveLength(0);
    expect(sources).toHaveLength(0);
    off();
    vi.useRealTimers();
  });
});

describe('streamURL', () => {
  it('builds a relative gateway-safe URL with encoded token', () => {
    expect(streamURL('abc')).toBe('api/stream?token=abc');
    expect(streamURL('a b&c')).toBe('api/stream?token=a%20b%26c');
    expect(streamURL('t', '/app/mibee-bell/')).toBe('/app/mibee-bell/api/stream?token=t');
  });
});

describe('backoffMs', () => {
  it('doubles and caps at 30s', () => {
    expect(backoffMs(0)).toBe(1000);
    expect(backoffMs(1)).toBe(2000);
    expect(backoffMs(3)).toBe(8000);
    expect(backoffMs(10)).toBe(30000);
    expect(backoffMs(-1)).toBe(1000);
  });
});

describe('stream cursor + replay suppression (#120)', () => {
  it('streamURL carries a numeric or latest cursor', () => {
    expect(streamURL('t', '/x/', 'latest')).toBe('/x/api/stream?token=t&last_event_id=latest');
    expect(streamURL('t', '', 42)).toBe('api/stream?token=t&last_event_id=42');
  });
  it('first connect asks for latest; reconnect sends the last seen id and drops replays', async () => {
    const { fetchToken, resolvers } = deferredTokens();
    const got = [];
    const off = live.subscribe((e) => { if (e.kind === 'notification') got.push(e.data.n); });
    const p = startLive({ fetchToken, createSource: FakeES });
    resolvers[0]('t1');
    await p;
    const first = sources[0];
    expect(first.url).toContain('last_event_id=latest');
    first.open();
    const fire = (id, n) => first.handlers.notification.forEach((fn) => fn({ lastEventId: String(id), data: JSON.stringify({ n }) }));
    fire(5, 'a');
    fire(5, 'a-dup'); // same id: suppressed
    fire(4, 'older'); // older than cursor: suppressed
    fire(6, 'b');
    expect(got).toEqual(['a', 'b']);
    expect(live.lastEventId).toBe(6);

    vi.useFakeTimers();
    first.error();
    await vi.advanceTimersByTimeAsync(1000);
    resolvers[1]('t2');
    await Promise.resolve();
    await Promise.resolve();
    const second = sources[1];
    expect(second.url).toContain('last_event_id=6');
    second.open();
    second.handlers.notification.forEach((fn) => fn({ lastEventId: '6', data: JSON.stringify({ n: 'replay-dup' }) }));
    second.handlers.notification.forEach((fn) => fn({ lastEventId: '7', data: JSON.stringify({ n: 'missed' }) }));
    expect(got).toEqual(['a', 'b', 'missed']);
    off();
    vi.useRealTimers();
  });
  it('listens for the extended #125 event surface', async () => {
    const { fetchToken, resolvers } = deferredTokens();
    const p = startLive({ fetchToken, createSource: FakeES });
    resolvers[0]('t2');
    await p;
    for (const k of ['config', 'gate', 'heartbeat', 'mesh', 'federation', 'silence', 'ai']) {
      expect(sources.at(-1).handlers[k]).toBeTruthy();
    }
  });
});
