// API client: token storage (localStorage), fetch wrappers, login flow.
const TOKEN_KEY = 'mibeebell_token';

export function getToken() {
  return globalThis.localStorage?.getItem(TOKEN_KEY) ?? '';
}

export function setToken(token) {
  globalThis.localStorage?.setItem(TOKEN_KEY, token);
}

export function clearToken() {
  globalThis.localStorage?.removeItem(TOKEN_KEY);
}

// ── session-loss bus ─────────────────────────────────────────────────
// The shell (App.svelte) subscribes so a 401 mid-session drops back to
// the Login page instead of leaving a dead shell full of failed fetches.
// A 401 with NO stored token is just a failed login/gateway probe —
// not a lost session — so it never signals.
let authLostSubs = [];

export function onAuthLost(fn) {
  authLostSubs = [...authLostSubs, fn];
  return () => { authLostSubs = authLostSubs.filter((f) => f !== fn); };
}

function signalAuthLost(reason) {
  for (const fn of authLostSubs) {
    try { fn(reason); } catch { /* one bad subscriber must not break the rest */ }
  }
}

// Explicit logout path (password change invalidates every session):
// clear the token and tell the shell in one step.
export function endSession(reason = 'password') {
  clearToken();
  signalAuthLost(reason);
}

export async function request(method, path, body, token) {
  const headers = { 'Content-Type': 'application/json' };
  const tok = token ?? getToken();
  if (tok) headers.Authorization = `Bearer ${tok}`;
  // Relative base: under the fnOS gateway the document lives at
  // /app/mibee-bell/, so 'api/v1/...' resolves inside the app prefix;
  // at the server root it resolves to /api/v1 as before. Never absolute.
  const resp = await fetch(`api/v1${path}`, {
    method,
    headers,
    // null body on a GET must stay bodyless too — JSON.stringify(null)
    // would trip "Request with GET/HEAD method cannot have body".
    body: body == null ? undefined : JSON.stringify(body),
  });
  if (resp.status === 401) {
    let msg = 'unauthorized';
    try {
      const data = await resp.json();
      msg = data?.error?.message ?? msg;
    } catch { /* keep default */ }
    // A 401 WITH a stored token means the session died mid-use (expiry /
    // revocation) — tell the shell to fall back to Login. With no token
    // it's just a wrong password or a gateway probe: not a loss.
    if (getToken()) {
      clearToken();
      signalAuthLost('expired');
    }
    const err = new Error(msg);
    err.status = 401;
    err.friendly = friendlyMessage(err);
    throw err;
  }
  if (!resp.ok) {
    let msg = `${resp.status}`;
    let body = null;
    try {
      const data = await resp.json();
      body = data?.error ?? null;
      msg = body?.message ?? msg;
    } catch { /* keep status */ }
    const err = new Error(msg);
    err.status = resp.status;
    // structured error ({code, message, ...extras}) for callers that render
    // more than the message — e.g. bad_expr carries expr_code/pos/detail
    err.body = body;
    err.friendly = friendlyMessage(err);
    throw err;
  }
  return resp.json();
}

// Base URL prefix for same-origin endpoints OUTSIDE api/v1 (the ingest
// webhooks): the same relative-base rule as fetch above — under the fnOS
// gateway the document lives at /app/mibee-bell/, so the current path
// prefix is part of the endpoint. No location (tests) → ''.
export function appBase(loc = globalThis.location) {
  const path = (loc?.pathname || '/').replace(/[^/]*$/, '');
  return `${loc?.origin || ''}${path}`;
}

// Push one event through the public token-authenticated ingest endpoint
// (used by the setup wizard's end-to-end test alert).
export async function ingestWebhook(token, body) {
  const resp = await fetch(`${appBase()}hook/${encodeURIComponent(token)}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!resp.ok) {
    let msg = `${resp.status}`;
    try { msg = (await resp.json())?.error?.message ?? msg; } catch { /* keep status */ }
    throw new Error(msg);
  }
  return resp.json().catch(() => ({}));
}

// Gateway probe (fnOS desktop embed): when no token is stored, ask the
// backend how this caller is authenticated. 200 + via=gateway means the
// request arrived through the NAS unified gateway with a verified desktop
// session — no login screen needed. 401 falls through to the Login page.
export async function probeSession() {
  return request('GET', '/auth/session', undefined, '');
}

export async function login(password) {
  const data = await request('POST', '/auth/login', { password }, '');
  setToken(data.token);
  return data;
}

// First-run admin password creation (fresh install has no hash yet):
// same token contract as login, so the caller lands straight in.
export async function setupPassword(password) {
  const data = await request('POST', '/auth/setup', { password }, '');
  setToken(data.token);
  return data;
}

export async function setupStatus() {
  return request('GET', '/auth/setup-status', null, '');
}

export const api = {
  mesh: () => request('GET', '/mesh'),
  notificationTrace: (id) => request('GET', `/notifications/${encodeURIComponent(id)}/trace`),
  events: (q = '') => request('GET', `/events${q}`),
  getEvent: (id) => request('GET', `/events/${encodeURIComponent(id)}`),
  notifications: (q = '') => request('GET', `/notifications${q}`),
  deliveries: (id) => request('GET', `/deliveries?notification_id=${encodeURIComponent(id)}`),
  deliveryStats: (hours = 24) => request('GET', `/deliveries/stats?hours=${hours}`),
  // authoritative DB-backed counters (never truncated to a UI page window)
  overview: (dayStartMS = 0) => request('GET', `/overview?day_start_ms=${dayStartMS}`),
  flowStats: () => request('GET', '/flow/stats'),
  // server-side onboarding state + pipeline diagnosis for the setup self-test
  setupStatus: () => request('GET', '/setup/status'),
  putSetupStatus: (body) => request('POST', '/setup/status', body),
  setupDiagnose: (sourceRef) => request('GET', `/setup/diagnose?source_ref=${encodeURIComponent(sourceRef)}`),
  aiStatus: () => request('GET', '/ai/status'),
  aiQuery: (q, conversationId = '') => request('POST', '/ai/query', { q, conversation_id: conversationId }),
  aiCorrelate: (hours = 24) => request('GET', `/ai/correlate?hours=${hours}`),
  listRules: () => request('GET', '/rules'),
  createRule: (r) => request('POST', '/rules', r),
  updateRule: (id, r) => request('PUT', `/rules/${id}`, r),
  deleteRule: (id) => request('DELETE', `/rules/${id}`),
  // dry-run a selector against recent events (rule editor / silence form)
  previewRule: (body) => request('POST', '/rules/preview', body),
  listChannels: () => request('GET', '/channels'),
  createChannel: (c) => request('POST', '/channels', c),
  updateChannel: (id, c) => request('PUT', `/channels/${id}`, c),
  deleteChannel: (id) => request('DELETE', `/channels/${id}`),
  testChannel: (name) => request('POST', `/channels/${encodeURIComponent(name)}/test`, {}),
  startChannelQR: (payload) => request('POST', '/channels/qr/start', payload),
  getChannelQR: (id) => request('GET', `/channels/qr/${encodeURIComponent(id)}`),
  verifyChannelQR: (id, code) => request('POST', `/channels/qr/${encodeURIComponent(id)}/verify`, { code }),
  cancelChannelQR: (id) => request('DELETE', `/channels/qr/${encodeURIComponent(id)}`),
  notifyChannel: (name, payload) => request('POST', `/channels/${encodeURIComponent(name)}/notify`, payload),
  importChannelURLs: (payload) => request('POST', '/channels/import', payload),
  exportChannelURLs: (includeSecrets = false) => request('GET', `/channels/export?include_secrets=${includeSecrets ? 1 : 0}`),
  importAny: (format, content, apply = false) => request('POST', `/import?format=${encodeURIComponent(format)}${apply ? '&apply=1' : ''}`, content),
  // per-person subscriptions (P2): list carries recipient_keys + 24h stats
  listSubscriptions: () => request('GET', '/subscriptions'),
  createSubscription: (s) => request('POST', '/subscriptions', s),
  updateSubscription: (id, s) => request('PUT', `/subscriptions/${id}`, s),
  deleteSubscription: (id) => request('DELETE', `/subscriptions/${id}`),
  testSubscription: (id) => request('POST', `/subscriptions/${id}/test`, {}),
  listSilences: () => request('GET', '/silences'),
  // Explicit catch-all silence (v0.3: dedup_key is no longer a silence target)
  quickSilence: (duration = '1h') =>
    request('POST', '/silences', { global: true, duration }),
  createSilence: (body) => request('POST', '/silences', body),
  deleteSilence: (id) => request('DELETE', `/silences/${id}`),
  // federation M1: the aggregator's member-site overview (empty when this
  // station aggregates nobody)
  federationSites: () => request('GET', '/federation/sites'),
  markRead: (id) => request('POST', `/notifications/${encodeURIComponent(id)}/read`, {}),
  markAllRead: () => request('POST', '/notifications/read-all', {}),
  getAISettings: () => request('GET', '/settings/ai'),
  putAISettings: (body) => request('PUT', '/settings/ai', body),
  getAIStatus: () => request('GET', '/ai/status'),
  listIngestTokens: () => request('GET', '/ingest-tokens'),
  createIngestToken: (body) => request('POST', '/ingest-tokens', body),
  updateIngestToken: (id, body) => request('PUT', `/ingest-tokens/${id}`, body),
  deleteIngestToken: (id) => request('DELETE', `/ingest-tokens/${id}`),
  // full token value for rows whose create-time one-shot display is gone
  // (in practice the seeded default mibee token)
  revealIngestToken: (id) => request('POST', `/ingest-tokens/${id}/reveal`, {}),
  getTelemetrySettings: () => request('GET', '/settings/telemetry'),
  putTelemetrySettings: (body) => request('PUT', '/settings/telemetry', body),
  getIngestSettings: () => request('GET', '/settings/ingest'),
  putIngestSettings: (body) => request('PUT', '/settings/ingest', body),
  getDigestSettings: () => request('GET', '/settings/digest'),
  putDigestSettings: (body) => request('PUT', '/settings/digest', body),
  testDigest: () => request('POST', '/settings/digest/test', {}),
  getHealthCheckSettings: () => request('GET', '/settings/health-check'),
  putHealthCheckSettings: (body) => request('PUT', '/settings/health-check', body),
  getRenderSettings: () => request('GET', '/settings/render'),
  putRenderSettings: (body) => request('PUT', '/settings/render', body),
  getRetentionSettings: () => request('GET', '/settings/retention'),
  putRetentionSettings: (body) => request('PUT', '/settings/retention', body),
  changePassword: (current, next) => request('POST', '/auth/password', { current_password: current, new_password: next }),
  // 👍/👎 on a notification card map onto the endpoint's action vocabulary
  // (confirm | false_positive | ack); it never accepted {useful}.
  feedback: (eventId, useful) =>
    request('POST', `/events/${encodeURIComponent(eventId)}/feedback`, { action: useful ? 'confirm' : 'false_positive' }),
};


// friendlyMessage turns raw backend codes/errors into plain user language.
// The original error stays on err.message for the collapsible technical detail.
const ERRORS = {
  zh: [
    [/wrong password|bad_credentials/i, '密码不正确，请重新输入'],
    [/no reply session for this openid|user must message the bot first/i, '微信 ClawBot 需要由你先发起会话：请先在微信里给机器人发一条消息，再发送测试或通知'],
    [/reply window expired/i, 'ClawBot 回复窗口已过期（超过 24 小时）：请先在微信里再给机器人发一条消息'],
    [/reply quota exhausted/i, 'ClawBot 本次会话的回复额度已用完：请在微信里再给机器人发一条消息恢复额度'],
    [/context deadline exceeded|i\/o timeout|timed out|timeout/i, '目标在限定时间内没有响应，请检查网络后重试'],
    [/connection refused|dial tcp|no such host|network is unreachable/i, '无法连接目标地址，请检查地址和网络'],
    [/x509|certificate|tls:/i, 'HTTPS 证书校验失败，请检查证书配置'],
    [/unauthorized|token.*(expired|invalid)/i, '登录已失效，请重新登录'],
    [/no tier-2 LLM provider configured/i, '尚未配置云端 AI 分析器，请到「设置 → AI 与预算」新增'],
    [/duration must be a positive Go duration/i, '时长格式应为 30m、1h 这样的写法'],
    [/invalid_api_key|invalid API key/i, 'API Key 无效或已过期，请到供应商控制台重新创建'],
    [/protocol_disabled/i, '该令牌未启用此协议，请在「设置 → 接入与令牌」勾选'],
    [/unknown_token/i, '入口令牌不存在或已被删除'],
    [/rate_limited/i, '请求过于频繁，请稍后再试'],
    [/duplicate/i, '同名或同值记录已存在'],
    [/not_found/i, '记录不存在或已被删除'],
    [/already_configured/i, '管理员密码已设置，请直接登录'],
    [/too_short/i, '密码长度不足（至少 8 位）'],
  ],
  en: [
    [/wrong password|bad_credentials/i, 'Incorrect password'],
    [/no reply session for this openid|user must message the bot first/i, 'WeChat ClawBot only replies in a session you start: message the bot in WeChat first, then send the test or notification again'],
    [/reply window expired/i, 'ClawBot reply window expired (over 24 hours): message the bot in WeChat again first'],
    [/reply quota exhausted/i, 'ClawBot reply quota for this session is used up: message the bot in WeChat again to refresh it'],
    [/context deadline exceeded|i\/o timeout|timed out|timeout/i, 'Target did not respond in time — check the network and retry'],
    [/connection refused|dial tcp|no such host|network is unreachable/i, 'Cannot reach the target — check the address and network'],
    [/x509|certificate|tls:/i, 'HTTPS certificate verification failed — check the certificate'],
    [/unauthorized|token.*(expired|invalid)/i, 'Session expired — please sign in again'],
    [/no tier-2 LLM provider configured/i, 'No cloud AI analyzer configured yet — add one under Settings → AI'],
    [/duration must be a positive Go duration/i, 'Use a duration like 30m or 1h'],
    [/invalid_api_key|invalid API key/i, 'API key is invalid or expired'],
    [/protocol_disabled/i, 'This token does not have that protocol enabled'],
    [/unknown_token/i, 'Ingest token not found or deleted'],
    [/rate_limited/i, 'Too many requests — please retry shortly'],
    [/duplicate/i, 'A record with the same name/value already exists'],
    [/not_found/i, 'Record not found or already deleted'],
    [/already_configured/i, 'Admin password already set — sign in instead'],
    [/too_short/i, 'Password too short (minimum 8 characters)'],
  ],
};

export function friendlyMessage(err, lang = (typeof document !== 'undefined' ? document.documentElement.lang : 'zh-CN')) {
  const code = String(err?.body?.code ?? '');
  const raw = `${code} ${err?.message ?? ''}`;
  const list = ERRORS[lang === 'en-US' ? 'en' : 'zh'];
  const hit = list.find(([re]) => re.test(raw));
  if (hit) return hit[1];
  if (err?.status) return lang === 'en-US' ? `Request failed (${err.status}) — please retry` : `操作未能完成（${err.status}），请稍后重试`;
  return lang === 'en-US' ? 'Something went wrong — please retry' : '操作未能完成，请稍后重试';
}


export function deliveryLabel(lang, status) {
  const st = String(status ?? '');
  const zh = lang !== 'en-US';
  if (st === 'sent') return zh ? '已送达' : 'Sent';
  if (st === 'failed') return zh ? '发送失败' : 'Failed';
  if (st.startsWith('skipped')) {
    const reason = st.slice(8);
    const map = {
      zh: {
        cooldown: '冷却期暂缓', dedup: '去重合并', silence: '静默窗口跳过',
        unknown_channel: '目标渠道不存在', bad_target: '目标渠道不可用',
        queue_full: '投递队列已满', mesh_claim: '由集群其他节点投递',
        mesh_lease: '由集群其他节点投递', disabled: '渠道已停用',
      },
      en: {
        cooldown: 'Held by cooldown', dedup: 'Deduplicated', silence: 'Muted by silence',
        unknown_channel: 'Target channel missing', bad_target: 'Target channel unavailable',
        queue_full: 'Delivery queue full', mesh_claim: 'Delivered by another cluster node',
        mesh_lease: 'Delivered by another cluster node', disabled: 'Channel disabled',
      },
    };
    return map[zh ? 'zh' : 'en'][reason] ?? (zh ? `已跳过（${reason}）` : `Skipped (${reason})`);
  }
  return st;
}
// outcomeLabel names a pipeline verdict from the trace endpoint.
export function outcomeLabel(lang, outcome) {
  const zh = lang !== 'en-US';
  const map = zh
    ? { notified: '已放行，生成通知', dropped: '被闸门拦下', stored: '仅入库，未生成通知', degraded: '管道降级，已发降级通知' }
    : { notified: 'Passed — notification created', dropped: 'Blocked by a gate', stored: 'Stored only — no notification', degraded: 'Pipeline degraded — fallback notification sent' };
  return map[outcome] ?? outcome ?? '—';
}

// recipientLabel names a per-subscriber ledger outcome in the trace modal.
export function recipientLabel(lang, outcome) {
  const zh = lang !== 'en-US';
  const st = String(outcome ?? '');
  if (st.startsWith('skipped')) return deliveryLabel(lang, st);
  const map = zh
    ? { queued: '待发送', delivered: '已发送', failed: '发送失败', held: '免打扰暂存', 'dropped:quiet': '免打扰期间未发送' }
    : { queued: 'Queued', delivered: 'Delivered', failed: 'Failed', held: 'Held for quiet hours', 'dropped:quiet': 'Dropped during quiet hours' };
  return map[st] ?? st ?? '—';
}
export function sevLabel(lang, sev) {
  const map = lang === 'en-US'
    ? { info: 'INFO', warning: 'WARN', error: 'ERROR', critical: 'CRIT' }
    : { info: '提示', warning: '警告', error: '错误', critical: '严重' };
  return map[sev] ?? sev ?? '';
}
export function severityClass(sev) {
  return {
    info: 'sev-info',
    warning: 'sev-warning',
    error: 'sev-error',
    critical: 'sev-critical',
  }[sev] || 'sev-info';
}

// sevColor pairs a severity with the CSS color token used for the
// notification left bar and icon tint.
export function sevColor(sev) {
  return {
    info: 'var(--info)',
    warning: 'var(--warn)',
    error: '#ff9c6e',
    critical: 'var(--bad)',
  }[sev] || 'var(--muted)';
}

// sevIcon names the glyph (lib/icons.js) for a severity.
export function sevIcon(sev) {
  return {
    info: 'info',
    warning: 'alert',
    error: 'flag',
    critical: 'octagonAlert',
  }[sev] || 'bell';
}

// noteColor / noteIcon tint a notification: a recovery wears the ok tone
// and a check glyph whatever severity it carries (the severity only says
// what recovered) — a "心跳恢复" must never look like a fresh fault.
export function noteColor(sev, resolved) {
  return resolved ? 'var(--ok)' : sevColor(sev);
}

export function noteIcon(sev, resolved) {
  return resolved ? 'check' : sevIcon(sev);
}
