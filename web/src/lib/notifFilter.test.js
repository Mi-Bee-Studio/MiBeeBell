import { describe, it, expect } from 'vitest';
import { filterNotifications, pascal, unreadCount } from './notifFilter.js';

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
