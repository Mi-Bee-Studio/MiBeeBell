// First-run setup guide — pure logic behind the setup wizard and the
// notification-center checklist card. Everything the wizard writes goes
// through the regular management APIs (channels/rules/ingest-tokens),
// so this module only derives shapes: never fetches, never mutates.
import { appBase } from './api.js';

// The four onboarding milestones. `route` is where the user lands when
// clicking a pending item (matches App.svelte NAV hashes).
export function checklistFrom({ channels = [], rules = [], tokens = [], notifications = [] } = {}) {
  return [
    { key: 'channel', done: channels.length > 0, route: '/channels' },
    { key: 'rule', done: rules.length > 0, route: '/rules' },
    { key: 'token', done: tokens.length > 0, route: '/settings' },
    { key: 'alert', done: notifications.length > 0, route: '/history' },
  ];
}

export function checklistDone(items) {
  return items.every((i) => i.done);
}

// Absolute ingest endpoint for a token. Mirrors api.js's relative fetch
// base: behind the fnOS gateway the app is served under /app/mibee-bell/,
// so the document's path prefix is part of the URL external systems need.
// Without a location (tests) the result stays relative — same contract
// as fetch('api/v1...').
export function ingestUrl(token, loc = globalThis.location) {
  return `${appBase(loc)}api/ingest/webhook/${encodeURIComponent(token)}`;
}

// One-line copyable curl for wiring an external sender.
export function curlFor(url, body) {
  return `curl -X POST '${url}' -H 'Content-Type: application/json' -d '${JSON.stringify(body)}'`;
}

// The wizard's end-to-end test alert. `seq` (caller-generated) makes each
// run unique; source_ref is the stable join key for recognizing the very
// notification that comes back over SSE. severity is deliberately "error":
// the L0 persist_filter gate drops isolated info/warning events (sustained-N
// anti-flap), and the test must arrive even when it rides a pre-existing
// rule the wizard did not create (whose PersistFilter is the default 3).
export function testEvent(seq, lang = 'zh-CN') {
  const zh = lang === 'zh-CN';
  return {
    type: 'setup.test',
    severity: 'error',
    title: zh ? `MiBeeBell 初始化测试 #${seq}` : `MiBeeBell setup test #${seq}`,
    body: zh ? '收到这条通知，说明整条告警管道已经通了。' : 'If you can read this, the whole alert pipeline works.',
    source_ref: testEventRef(seq),
  };
}

export function testEventRef(seq) {
  return `setup/${seq}`;
}

// Notifications may arrive PascalCase (Go JSON) or snake_case; match the
// test event's source_ref in either shape.
export function isTestNotification(n, seq) {
  return (n?.SourceRef ?? n?.source_ref) === testEventRef(seq);
}

// Simplified wizard rule → full POST /rules DTO. The wizard deliberately
// offers only a catch-all (optional severity floor); fine-grained match
// conditions belong to the Rules page, which this prefill seeds into.
// PersistFilter is 1 ("persist every event"): the wizard rule is a
// catch-all where the user expects to SEE each test/single alert — the
// sustained-N anti-flap filter (default 3) is a refinement to opt into
// later, and would otherwise eat the one-shot setup test event.
export function wizardRuleBody({ name = 'setup-default', channels = [], severity = '', cooldown = 300, dedup = 60 } = {}) {
  return {
    Name: name,
    Match: { source: '', type: '', severity_gte: severity || '' },
    Channels: channels,
    CooldownSeconds: cooldown,
    DedupSeconds: dedup,
    EscalateAfterSeconds: 0,
    EscalateTo: [],
    PersistFilter: 1,
    NotifyResolved: false,
    Enabled: true,
    Priority: 100,
  };
}

// Wizard channel form → POST /channels body. Empty field values are
// dropped so server-side defaults (api_base, group, …) apply.
export function wizardChannelBody({ name, type, fields }) {
  const cfg = {};
  for (const [k, v] of Object.entries(fields ?? {})) {
    if (v !== '') cfg[k] = v;
  }
  return { Name: name, Type: type, Enabled: true, ConfigJSON: JSON.stringify(cfg) };
}

// Required schema keys still empty/whitespace (drives the save button).
export function missingChannelFields(schema, fields) {
  return (schema?.fields ?? [])
    .filter((f) => f.required && !String(fields?.[f.key] ?? '').trim())
    .map((f) => f.key);
}

// Wizard token form → POST /ingest-tokens body. The backend needs a name;
// defaulting it to the bound source (or "setup") keeps the UI to one field.
export function wizardTokenBody({ source = '' } = {}) {
  const s = source.trim();
  return { name: s || 'setup', default_source: s };
}
