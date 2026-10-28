import { describe, it, expect } from 'vitest';
import { streamURL, backoffMs } from './live.js';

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
