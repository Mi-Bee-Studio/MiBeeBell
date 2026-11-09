import { describe, it, expect } from 'vitest';
import {
  DEFAULT_QUIET, validQuietHours, blankSubscription, draftFrom, recipientFieldsFor,
  bodyFrom, validateSubscriptionDraft, destinationLabel, windowLabel,
} from './subscriptionForm.js';

const KEYS = { ntfy: ['topic'], bark: ['key'], smtp: ['to'], webhook: ['url'] };

describe('validQuietHours', () => {
  it('accepts strict in-range daily windows', () => {
    expect(validQuietHours('23:00-07:00')).toBe(true);
    expect(validQuietHours(' 09:30-17:45 ')).toBe(true);
  });
  it('rejects malformed or out-of-range windows', () => {
    for (const bad of ['', '23:00', '9:00-17:00', '24:00-07:00', '23:60-07:00', 'aa:bb-cc:dd', null]) {
      expect(validQuietHours(bad), String(bad)).toBe(false);
    }
  });
});

describe('blankSubscription', () => {
  it('starts with the owner-adopted defaults', () => {
    const b = blankSubscription();
    expect(b.CriticalBypass).toBe(true);
    expect(b.QuietDigest).toBe(true);
    expect(b.NotifyResolved).toBe(true);
    expect(b.Enabled).toBe(true);
    expect(b.QuietOn).toBe(false);
    expect(b.QuietHours).toBe(DEFAULT_QUIET);
  });
});

describe('draftFrom', () => {
  it('maps a server row into the editor shape', () => {
    const d = draftFrom({
      ID: 3, Name: '张三', Channel: 'ntfy-ops', Overrides: { topic: 'zhang' },
      Match: { source: 'mibee-nvr', tags: { zone: 'lab', __bell_expr__: '1' }, expr: 'x = 1' },
      QuietHours: '22:00-06:00', CriticalBypass: false, QuietDigest: true, NotifyResolved: true, Enabled: true,
    });
    expect(d.ID).toBe(3);
    expect(d.Match).toEqual({ source: 'mibee-nvr', type: '', severity_gte: '', expr: 'x = 1' });
    expect(d.TagsText).toBe('zone=lab');
    expect(d.QuietOn).toBe(true);
    expect(d.QuietHours).toBe('22:00-06:00');
    expect(d.CriticalBypass).toBe(false);
    expect(d.Overrides).toEqual({ topic: 'zhang' });
  });
  it('treats a missing window as quiet hours off (with the default prefilled)', () => {
    const d = draftFrom({ Name: 'x', QuietHours: '' });
    expect(d.QuietOn).toBe(false);
    expect(d.QuietHours).toBe(DEFAULT_QUIET);
    expect(d.Enabled).toBe(true);
  });
  it('copies overrides instead of aliasing the row', () => {
    const row = { Overrides: { topic: 'a' } };
    draftFrom(row).Overrides.topic = 'b';
    expect(row.Overrides.topic).toBe('a');
  });
});

describe('recipientFieldsFor', () => {
  it('labels server-declared fields from the channel schema', () => {
    const [f] = recipientFieldsFor('ntfy', KEYS);
    expect(f.key).toBe('topic');
    expect(f.label.zh).toBe('主题');
    expect(f.secret).toBe(false);
    expect(f.masked).toBe(false);
  });
  it('flags credential fields that come back masked', () => {
    const [f] = recipientFieldsFor('bark', KEYS);
    expect(f.secret).toBe(true);
    expect(f.masked).toBe(true);
    expect(recipientFieldsFor('webhook', KEYS)[0].masked).toBe(true);
  });
  it('is empty for types without a per-person field', () => {
    expect(recipientFieldsFor('wecom_robot', KEYS)).toEqual([]);
    expect(recipientFieldsFor('ntfy', null)).toEqual([]);
  });
  it('falls back to the raw key for types outside the schema', () => {
    expect(recipientFieldsFor('ext', { ext: ['addr'] })[0].label).toEqual({ zh: 'addr', en: 'addr' });
  });
});

describe('bodyFrom', () => {
  it('builds the API body and keeps only the channel type\'s recipient fields', () => {
    const d = { ...blankSubscription(), Name: ' 张三 ', Channel: 'ntfy-ops',
      Match: { source: '*', type: 'health.lost', severity_gte: 'error', expr: '' }, TagsText: 'zone=lab',
      Overrides: { topic: ' zhang ', to: 'left-over@example.com', key: '' }, QuietOn: true, QuietHours: ' 23:00-07:00 ' };
    const b = bodyFrom(d, 'ntfy', KEYS);
    expect(b.Name).toBe('张三');
    expect(b.Match).toEqual({ source: '', type: 'health.lost', severity_gte: 'error', tags: { zone: 'lab' }, expr: '' });
    expect(b.Overrides).toEqual({ topic: 'zhang' });
    expect(b.QuietHours).toBe('23:00-07:00');
  });
  it('sends no window when quiet hours are off', () => {
    const b = bodyFrom({ ...blankSubscription(), Name: 'x', Channel: 'c', QuietOn: false }, 'ntfy', KEYS);
    expect(b.QuietHours).toBe('');
    expect(b.CriticalBypass).toBe(true);
  });
  it('passes a masked credential through untouched (keep-if-masked)', () => {
    const b = bodyFrom({ ...blankSubscription(), Name: 'x', Channel: 'bark', Overrides: { key: '***' } }, 'bark', KEYS);
    expect(b.Overrides).toEqual({ key: '***' });
  });
});

describe('validateSubscriptionDraft', () => {
  it('requires a name and a channel', () => {
    expect(validateSubscriptionDraft(blankSubscription())).toEqual(['name', 'channel']);
    expect(validateSubscriptionDraft({ ...blankSubscription(), Name: 'a', Channel: 'c' })).toEqual([]);
  });
  it('checks the window only when quiet hours are on', () => {
    const d = { ...blankSubscription(), Name: 'a', Channel: 'c', QuietHours: 'nope' };
    expect(validateSubscriptionDraft(d)).toEqual([]);
    expect(validateSubscriptionDraft({ ...d, QuietOn: true })).toEqual(['quiet']);
  });
});

describe('labels', () => {
  it('destinationLabel shows the channel and any personal address', () => {
    expect(destinationLabel({ Channel: 'ntfy-ops', Overrides: { topic: 'zhang' } })).toBe('ntfy-ops → topic=zhang');
    expect(destinationLabel({ Channel: 'ntfy-ops', Overrides: {} })).toBe('ntfy-ops');
    expect(destinationLabel({ Channel: 'bark', Overrides: { key: '***' } })).toBe('bark → key=***');
    expect(destinationLabel(null)).toBe('');
  });
  it('windowLabel uses an en dash', () => {
    expect(windowLabel('23:00-07:00')).toBe('23:00–07:00');
    expect(windowLabel('')).toBe('');
  });
});
