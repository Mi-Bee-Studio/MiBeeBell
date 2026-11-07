import { describe, it, expect } from 'vitest';
import { streamURL, backoffMs, liveChipState } from './live.js';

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
