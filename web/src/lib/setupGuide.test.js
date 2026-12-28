import { describe, expect, it } from 'vitest';
import {
  checklistFrom,
  checklistDone,
  ingestUrl,
  curlFor,
  testEvent,
  testEventRef,
  isTestNotification,
  wizardRuleBody,
  wizardChannelBody,
  missingChannelFields,
  wizardTokenBody,
  checklistFromServer,
  pickTestToken,
  findSetupRule,
  diagnoseText,
  TEST_TIMEOUT_SECONDS,
  TEST_POLL_DELAYS,
} from './setupGuide.js';

describe('checklistFrom', () => {
  it('marks all four items pending on a fresh install', () => {
    const items = checklistFrom({});
    expect(items.map((i) => i.key)).toEqual(['channel', 'rule', 'token', 'alert']);
    expect(items.every((i) => !i.done)).toBe(true);
  });
  it('flips items as the pieces appear', () => {
    const items = checklistFrom({ channels: [{}], rules: [{}], tokens: [{}], notifications: [{}] });
    expect(items.every((i) => i.done)).toBe(true);
  });
  it('is done only when every item is done', () => {
    const items = checklistFrom({ channels: [{}], rules: [], tokens: [{}], notifications: [{}] });
    expect(checklistDone(items)).toBe(false);
    expect(checklistDone(checklistFrom({ channels: [{}], rules: [{}], tokens: [{}], notifications: [{}] }))).toBe(true);
  });
});

describe('ingestUrl', () => {
  it('builds the root-served endpoint from origin + path base', () => {
    // 192.0.2.x = RFC 5737 documentation range — never a real host
    const loc = { origin: 'http://192.0.2.10:9080', pathname: '/' };
    expect(ingestUrl('bell-abc123', loc)).toBe('http://192.0.2.10:9080/hook/bell-abc123');
  });
  it('keeps the gateway prefix when the app is embedded (fnOS /app/...)', () => {
    const loc = { origin: 'https://nas.example.com', pathname: '/app/mibee-bell/history' };
    expect(ingestUrl('bell-abc123', loc)).toBe(
      'https://nas.example.com/app/mibee-bell/hook/bell-abc123',
    );
  });
  it('URL-encodes hostile token characters and degrades without location', () => {
    expect(ingestUrl('a b/c?', { origin: 'http://x', pathname: '/' })).toBe('http://x/hook/a%20b%2Fc%3F');
    // no location (node tests): path-only, same contract as fetch('api/v1…')
    expect(ingestUrl('t', undefined)).toBe('/hook/t');
  });
});

describe('curlFor', () => {
  it('renders a single-line POST with JSON payload', () => {
    const s = curlFor('http://x/hook/t', { type: 'setup.test' });
    expect(s).toBe(`curl -X POST 'http://x/hook/t' -H 'Content-Type: application/json' -d '{"type":"setup.test"}'`);
  });
});

describe('test event', () => {
  it('carries a unique source_ref used to match the returning notification', () => {
    const e = testEvent(1234, 'zh-CN');
    expect(e.type).toBe('setup.test');
    // error: the persist_filter gate drops isolated info/warning events —
    // the one-shot test must survive even under a pre-existing rule
    expect(e.severity).toBe('error');
    expect(e.source_ref).toBe(testEventRef(1234));
    expect(e.title).toContain('1234');
    expect(testEvent(7, 'en-US').body).not.toBe(testEvent(7, 'zh-CN').body);
  });
  it('matches notifications by SourceRef in either casing', () => {
    const ref = testEventRef(42);
    expect(isTestNotification({ SourceRef: ref }, 42)).toBe(true);
    expect(isTestNotification({ source_ref: ref }, 42)).toBe(true);
    expect(isTestNotification({ SourceRef: 'other' }, 42)).toBe(false);
    expect(isTestNotification({}, 42)).toBe(false);
  });
});

describe('wizardRuleBody', () => {
  it('maps the simplified form onto the full rule DTO (catch-all default)', () => {
    const r = wizardRuleBody({ channels: ['scout'] });
    expect(r).toMatchObject({
      Name: 'setup-default',
      Match: { source: '', type: '', severity_gte: '' },
      Channels: ['scout'],
      CooldownSeconds: 300,
      DedupSeconds: 60,
      Enabled: true,
      Priority: 100,
    });
    expect(r.EscalateAfterSeconds).toBe(0);
    expect(r.EscalateTo).toEqual([]);
    // catch-all must persist every event — the sustained-N anti-flap
    // default would eat one-shot test alerts
    expect(r.PersistFilter).toBe(1);
    expect(r.NotifyResolved).toBe(true);
  });
  it('passes through severity floor and cooldown overrides', () => {
    const r = wizardRuleBody({ channels: ['c'], severity: 'warning', cooldown: 60 });
    expect(r.Match.severity_gte).toBe('warning');
    expect(r.CooldownSeconds).toBe(60);
  });
});

describe('wizardChannelBody', () => {
  it('drops empty field values so defaults kick in server-side', () => {
    const b = wizardChannelBody({ name: 'my-ntfy', type: 'ntfy', fields: { topic: 'home', server: '', token: '' } });
    expect(b.Name).toBe('my-ntfy');
    expect(b.Type).toBe('ntfy');
    expect(b.Mode).toBe('broadcast');
    expect(b.Enabled).toBe(true);
    expect(JSON.parse(b.ConfigJSON)).toEqual({ topic: 'home' });
  });
});

describe('missingChannelFields', () => {
  const schema = { fields: [
    { key: 'url', required: true },
    { key: 'proxy', required: false },
    { key: 'chat_id', subLabel: { zh: 'Chat ID', en: 'Chat ID' } },
  ] };
  it('requires recipient fields (subLabel) on broadcast wizard channels', () => {
    expect(missingChannelFields(schema, { url: 'https://x', proxy: '', chat_id: ' ' })).toEqual(['chat_id']);
  });
  it('lists required keys that are empty or whitespace', () => {
    expect(missingChannelFields(schema, { url: '  ', proxy: '', chat_id: '42' })).toEqual(['url']);
    expect(missingChannelFields(schema, { url: 'https://x', chat_id: '42' })).toEqual([]);
    expect(missingChannelFields(null, {})).toEqual([]);
  });
});

describe('wizardTokenBody', () => {
  it('defaults the name when only a source is given (backend requires one)', () => {
    expect(wizardTokenBody({ source: 'mibee-nvr' })).toEqual({ name: 'mibee-nvr', default_source: 'mibee-nvr' });
    expect(wizardTokenBody({})).toEqual({ name: 'setup', default_source: '' });
  });
});

describe('#108 setup guide helpers', () => {
  it('derives checklist items from the server-side setup status', () => {
    expect(checklistFromServer({}).map((i) => i.done)).toEqual([false, false, false, false]);
    expect(checklistFromServer({ channel: true, rule: true, token: true, notified: true }).every((i) => i.done)).toBe(true);
  });
  it('prefers the seeded default token for the existing-token self-test', () => {
    expect(pickTestToken([])).toBeNull();
    const toks = [{ id: 1, name: 'other' }, { id: 2, name: 'mibee' }];
    expect(pickTestToken(toks).id).toBe(2);
    expect(pickTestToken([{ id: 3, name: 'x', protocols: ['webhook'] }]).id).toBe(3);
  });
  it('finds an existing setup-default rule for idempotent re-entry', () => {
    expect(findSetupRule([])).toBeNull();
    const r = { Name: 'setup-default', ID: 5 };
    expect(findSetupRule([{ Name: 'a' }, r]).ID).toBe(5);
  });
  it('diagnoses a silenced self-test with the exact gate and reason', () => {
    const zh = diagnoseText({ found: true, outcome: { outcome: 'dropped', gate: 'silence', reason: 'silence #1' } }, 'zh-CN');
    expect(zh).toContain('silence');
    expect(zh).toContain('silence #1');
    const en = diagnoseText({ found: true, outcome: { outcome: 'dropped', gate: 'cooldown', reason: 'cooldown 5s' } }, 'en-US');
    expect(en).toContain('cooldown');
    expect(diagnoseText({ found: false }, 'zh-CN')).toContain('尚未进入管道');
    expect(diagnoseText({ found: true, outcome: { outcome: 'notified', notification_id: 'n1' } }, 'en-US')).toContain('n1');
  });
  it('pins the 25-second self-test waiting window', () => {
    expect(TEST_POLL_DELAYS.reduce((a, b) => a + b, 0)).toBe(TEST_TIMEOUT_SECONDS * 1000);
  });
});
