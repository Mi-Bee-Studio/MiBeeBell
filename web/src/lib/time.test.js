import { describe, it, expect } from 'vitest';
import { relTime, absTime, parseTs, fmtDuration } from './time.js';

describe('relTime', () => {
  it('renders just-now under 10s', () => {
    expect(relTime(Date.now() - 3000, 'zh-CN')).toBe('刚刚');
    expect(relTime(Date.now() - 3000, 'en-US')).toBe('just now');
  });
  it('renders seconds / minutes / hours / days', () => {
    expect(relTime(Date.now() - 30_000)).toBe('30 秒前');
    expect(relTime(Date.now() - 5 * 60_000)).toBe('5 分钟前');
    expect(relTime(Date.now() - 3 * 3600_000)).toBe('3 小时前');
    expect(relTime(Date.now() - 2 * 86400_000)).toBe('2 天前');
    expect(relTime(Date.now() - 90_000, 'en-US')).toBe('1m ago');
  });
  it('falls back to absTime beyond a week and on future timestamps', () => {
    const old = new Date('2020-01-02T03:04:05');
    expect(relTime(old.getTime())).toBe(absTime(old.getTime()));
    expect(relTime(Date.now() + 5000)).toBe(absTime(Date.now() + 5000));
  });
  it('returns empty for unparseable input', () => {
    expect(relTime('')).toBe('');
    expect(relTime('not-a-date')).toBe('');
  });
});

describe('parseTs', () => {
  it('parses ISO strings and epoch ms', () => {
    expect(parseTs('2026-10-27T00:00:00Z')).toBe(Date.parse('2026-10-27T00:00:00Z'));
    expect(parseTs(123456)).toBe(123456);
  });
  it('returns 0 for junk', () => {
    expect(parseTs(undefined)).toBe(0);
    expect(parseTs('junk')).toBe(0);
  });
});

describe('fmtDuration', () => {
  it('renders go durations bilingually', () => {
    expect(fmtDuration('1h30m')).toBe('1 小时 30 分钟');
    expect(fmtDuration('1h30m', 'en-US')).toBe('1h 30m');
    expect(fmtDuration('45m')).toBe('45 分钟');
    expect(fmtDuration('30s')).toBe('30 秒');
    expect(fmtDuration('')).toBe('');
  });
});
