import { describe, it, expect } from 'vitest';
import { filterNotifications, pascal, unreadCount, dayStart, overviewStats, aiSummaryOf, aiStateOf } from './notifFilter.js';

const n = (o) => ({
  ID: o.id,
  Title: o.title,
  Severity: o.sev ?? 'info',
  Source: o.source,
  Body: o.body,
  SourceRef: o.ref,
  ReadAt: o.readAt,
});

const LIST = [
  n({ id: 1, title: 'Camera offline', sev: 'critical', source: 'nvr', body: 'cam-01 lost', ref: 'nvr.cam-01', readAt: null }),
  n({ id: 2, title: 'Low disk', sev: 'warning', source: 'steward', body: '92% used', ref: '' }),
  n({ id: 3, title: 'Nightly report', sev: 'info', source: 'nvr', body: 'ok', ref: 'nvr.report', readAt: '2026-11-01T00:00:00Z' }),
  n({ id: 4, title: 'CAM Offline', sev: 'error', source: 'scout', body: '', ref: 'scout.cam-09', readAt: null }),
];

describe('pascal', () => {
  it('reads PascalCase or snake_case fields', () => {
    expect(pascal({ Severity: 'crit' }, 'Severity')).toBe('crit');
    expect(pascal({ severity: 'info' }, 'Severity')).toBe('info');
    expect(pascal({}, 'Severity')).toBeUndefined();
  });
});

describe('filterNotifications', () => {
  it('returns everything with no filters', () => {
    expect(filterNotifications(LIST, {})).toHaveLength(4);
  });
  it('filters by severity', () => {
    expect(filterNotifications(LIST, { sev: 'critical' }).map((x) => x.ID)).toEqual([1]);
    expect(filterNotifications(LIST, { sev: 'error' }).map((x) => x.ID)).toEqual([4]);
  });
  it('filters unread only (ReadAt null/missing = unread)', () => {
    expect(filterNotifications(LIST, { unreadOnly: true }).map((x) => x.ID)).toEqual([1, 2, 4]);
  });
  it('search is case-insensitive across title/source/body/ref', () => {
    expect(filterNotifications(LIST, { search: 'CAM OFFLINE' }).map((x) => x.ID)).toEqual([4]);
    expect(filterNotifications(LIST, { search: 'camera' }).map((x) => x.ID)).toEqual([1]);
    expect(filterNotifications(LIST, { search: 'scout' }).map((x) => x.ID)).toEqual([4]);
    expect(filterNotifications(LIST, { search: 'cam-01' }).map((x) => x.ID)).toEqual([1]);
    expect(filterNotifications(LIST, { search: 'nvr.report' }).map((x) => x.ID)).toEqual([3]);
  });
  it('combines severity + unread + search', () => {
    expect(filterNotifications(LIST, { sev: 'error', unreadOnly: true, search: 'cam' }).map((x) => x.ID)).toEqual([4]);
  });
  it('exact source filter does not fall back to substring matching', () => {
    expect(filterNotifications(LIST, { source: 'nvr' }).map((x) => x.ID)).toEqual([1, 3]);
    expect(filterNotifications(LIST, { source: 'nv' })).toEqual([]);
  });
  it('yields empty on no match (drives the filtered empty state)', () => {
    expect(filterNotifications(LIST, { search: 'zzz' })).toEqual([]);
  });
});

describe('unreadCount', () => {
  it('counts items without ReadAt', () => {
    expect(unreadCount(LIST)).toBe(3);
    expect(unreadCount([])).toBe(0);
  });
});

describe('dayStart', () => {
  it('returns local midnight of the given instant', () => {
    const now = new Date(2026, 10, 3, 15, 30, 0).getTime(); // 2026-11-03 15:30 local
    expect(dayStart(now)).toBe(new Date(2026, 10, 3, 0, 0, 0, 0).getTime());
  });
  it('unparseable / missing input → 0 (never matches a "today" window)', () => {
    expect(dayStart('not-a-date')).toBe(0);
    expect(dayStart(undefined)).toBe(0);
  });
});

describe('overviewStats', () => {
  const NOW = new Date(2026, 10, 3, 15, 0, 0).getTime();
  const at = (y, m, d, h = 1) => new Date(y, m, d, h, 0, 0).getTime();
  const mk = (id, createdAt, sev = 'info', readAt = '2026-11-01T00:00:00Z') =>
    ({ ID: id, CreatedAt: createdAt, Severity: sev, ReadAt: readAt });

  it('counts today / today-critical / unread in one pass', () => {
    const list = [
      mk(1, at(2026, 10, 3), 'critical', null),   // today + critical + unread
      mk(2, at(2026, 10, 3), 'info'),             // today
      mk(3, at(2026, 10, 2), 'critical', null),   // yesterday critical, unread
      mk(4, at(2026, 10, 3, 20), 'warning'),      // later today (future hour still today)
    ];
    expect(overviewStats(list, NOW)).toEqual({ today: 3, critical: 1, unread: 2 });
  });
  it('empty list → all zeros', () => {
    expect(overviewStats([], NOW)).toEqual({ today: 0, critical: 0, unread: 0 });
  });
  it('uses local day boundary (23:59 counts, previous day does not)', () => {
    const list = [
      mk(1, at(2026, 10, 3, 23, ) , 'info'),
      mk(2, at(2026, 10, 2, 23), 'info'),
    ];
    const { today } = overviewStats(list, NOW);
    expect(today).toBe(1);
  });
  it('unparseable CreatedAt never counts as today', () => {
    expect(overviewStats([mk(1, 'garbage')], NOW).today).toBe(0);
  });
  it('unread ignores ReadAt value shape (null = unread, set = read)', () => {
    const list = [mk(1, at(2026, 10, 3), 'info', null), mk(2, at(2026, 10, 3), 'info', '2026-11-03T01:00:00Z')];
    expect(overviewStats(list, NOW).unread).toBe(1);
  });
  it('a recovery of a critical alert is not a critical alert', () => {
    const recovered = { ...mk(1, at(2026, 10, 3), 'critical'), Resolved: true };
    const firing = mk(2, at(2026, 10, 3), 'critical');
    expect(overviewStats([recovered, firing], NOW)).toEqual({ today: 2, critical: 1, unread: 0 });
  });
});

describe('ai truth per notification (#146 regression)', () => {
  it('pascal tolerates undefined rows (engine notifications may lack events)', () => {
    expect(pascal(undefined, 'Body')).toBe(undefined);
    expect(pascal(null, 'ID')).toBe(undefined);
  });
  it('aiSummaryOf splits the prepended summary from the original body', () => {
    const n = { Body: 'summary line\n\n原始正文' };
    const ev = { Body: '原始正文' };
    expect(aiSummaryOf(n, ev)).toBe('summary line');
    expect(aiSummaryOf({ Body: '原始正文' }, ev)).toBe('');
    expect(aiSummaryOf({ Body: 'x' }, undefined)).toBe('');
  });
  it('aiStateOf claims AI only when this notification carries AI output', () => {
    const raw = '原始正文';
    const ev = { Body: raw };
    expect(aiStateOf({ Body: raw }, ev)).toBe('none');
    expect(aiStateOf({ Body: `AI 摘要\n\n${raw}` }, ev)).toBe('applied');
    expect(aiStateOf({ Body: `${raw}\n\n[AI增强降级] x:error` }, ev)).toBe('degraded');
    expect(aiStateOf({ AIStatus: 'openai_compat/x:breaker_open' }, undefined)).toBe('degraded');
  });
});
