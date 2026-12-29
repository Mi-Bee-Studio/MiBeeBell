// First-run setup guide — pure logic behind the setup wizard and the
// notification-center checklist card. Everything the wizard writes goes
// through the regular management APIs (channels/rules/ingest-tokens),
// so this module only derives shapes: never fetches, never mutates.
import { appBase } from './api.js';
import { gateLabel } from './i18n.js';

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

// Maps the server-side setup state (GET /api/v1/setup/status) onto the four
// checklist items. Completion lives on the server (meta table), not only in
// localStorage (#108).
export function checklistFromServer(status = {}) {
  return [
    { key: 'channel', done: !!status.channel, route: '/channels' },
    { key: 'rule', done: !!status.rule, route: '/rules' },
    { key: 'token', done: !!status.token, route: '/settings' },
    { key: 'alert', done: !!status.notified, route: '/history' },
  ];
}

// Self-test waiting window: 4s + 8s + 13s = 25s (copied into the timeout copy).
export const TEST_POLL_DELAYS = [4000, 8000, 13000];
export const TEST_TIMEOUT_SECONDS = 25;

// The seeded default token makes its first appearance in the token list
// (only the masked value is listed); the wizard's self-test prefers it (or
// the first token that speaks the MiBee webhook protocol) and reveals the
// full value through /reveal instead of forcing the user to create a new
// token on re-entry.
export function pickTestToken(tokens = []) {
  if (!Array.isArray(tokens) || tokens.length === 0) return null;
  const mibee = tokens.find((t) => t.name === 'mibee');
  if (mibee) return mibee;
  const webhook = tokens.find((t) => Array.isArray(t.protocols) && (t.protocols.includes('webhook') || t.protocols.length === 0));
  return webhook ?? tokens[0];
}

export function findSetupRule(rules = []) {
  return (rules ?? []).find((r) => r.Name === 'setup-default' || r.name === 'setup-default') ?? null;
}

// diagnoseText turns GET /api/v1/setup/diagnose into a human explanation of
// why the setup self-test did not produce a notification (#108): which gate
// dropped it (silence / cooldown / dedup / persist_filter / routing ...).
export function diagnoseText(diag, lang = 'zh-CN') {
  const zh = lang === 'zh-CN';
  if (!diag || !diag.found) {
    return zh
      ? '测试事件尚未进入管道——请检查令牌、/hook 地址与协议是否启用。'
      : 'The test event never reached the pipeline — check the token, the /hook URL and its enabled protocols.';
  }
  const o = diag.outcome ?? diag;
  switch (o.outcome) {
    case 'notified':
      return zh
        ? `事件已进入通知中心（通知 ${o.notification_id || ''}）——若渠道没收到，请检查渠道配置。`
        : `The event reached the notification center (notification ${o.notification_id || ''}) — if no channel message arrived, check the channel config.`;
    case 'dropped':
      return zh
        ? `事件被「${gateLabel(lang, o.gate) || '未知'}」闸门拦下：${o.reason || '原因未知'}`
        : `The event was blocked by the ${gateLabel(lang, o.gate) || 'unknown'} gate: ${o.reason || 'unknown reason'}`;
    case 'degraded':
      return zh
        ? `管道发生降级，已改发降级通知（原因：${o.reason || '内部错误'}）。`
        : `The pipeline degraded and sent a fallback notification (reason: ${o.reason || 'internal error'}).`;
    case 'stored':
      return zh
        ? '事件已入库，但进程重启后不再保留诊断结论；检查规则与静默窗口。'
        : 'The event is stored, but its verdict did not survive a restart; check rules and silence windows.';
    default:
      return zh ? `事件状态：${o.outcome || '未知'}` : `Event state: ${o.outcome || 'unknown'}`;
  }
}

// Absolute ingest endpoint for a token. Mirrors api.js's relative fetch
// base: behind the fnOS gateway the app is served under /app/mibee-bell/,
// so the document's path prefix is part of the URL external systems need.
// Without a location (tests) the result stays relative — same contract
// as fetch('api/v1...').
export function ingestUrl(token, loc = globalThis.location) {
  return `${appBase(loc)}hook/${encodeURIComponent(token)}`;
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
    NotifyResolved: true,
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
  // the wizard only creates broadcast channels (#111)
  return { Name: name, Type: type, Mode: 'broadcast', Enabled: true, ConfigJSON: JSON.stringify(cfg) };
}

// Required schema keys still empty/whitespace (drives the save button).
export function missingChannelFields(schema, fields) {
  // Wizard channels are broadcast: a recipient field (subLabel) is required
  // exactly like a schema-required credential field (#111).
  return (schema?.fields ?? [])
    .filter((f) => (f.required || !!f.subLabel) && !String(fields?.[f.key] ?? '').trim())
    .map((f) => f.key);
}

// Wizard token form → POST /ingest-tokens body. The backend needs a name;
// defaulting it to the bound source (or "setup") keeps the UI to one field.
export function wizardTokenBody({ source = '' } = {}) {
  const s = source.trim();
  return { name: s || 'setup', default_source: s };
}
