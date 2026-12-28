// Flow-graph model: entry (source) → routing (rule) → channel.
//
// Pure data, no DOM — shared by the 2D SVG renderer and the 3D three.js
// renderer and covered by vitest. Inputs are the plain API shapes the
// pages already hold (rules / channels / notifications lists, PascalCase
// or snake_case keys), outputs are nodes + weighted edges plus a layout
// helper that turns a view into column/row coordinates and bezier paths.

const lower = (k) => k.charAt(0).toLowerCase() + k.slice(1);
const snake = (k) => k.replace(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase();

// pick reads a field by PascalCase name with lowercase / snake_case
// fallbacks (the API serializes Go structs without json tags, SSE
// payloads from the dispatcher are snake_case maps).
export function pick(o, k) {
  if (!o) return undefined;
  if (o[k] !== undefined) return o[k];
  if (o[lower(k)] !== undefined) return o[lower(k)];
  return o[snake(k)];
}

export const TIERS = ['sources', 'rules', 'channels'];
// Full-chain rails (#125): L0 gates and output fan-out sit outside the
// three routing columns but share the same model, SSE bus and node ids.
export const GATE_LIST = ['silence', 'inhibition', 'persist_filter', 'dedup', 'cooldown', 'routing'];
export const gateId = (g) => `gate:${g}`;
export const extraId = (x) => `x:${x}`;
export const AGG = { sources: 'agg:sources', rules: 'agg:rules', channels: 'agg:channels' };
export const AI_ID = 'ai:pipeline';

export const srcId = (name) => `src:${name || '?'}`;
export const ruleId = (id) => `rule:${id}`;
export const chId = (name) => `ch:${name}`;

export function tierOf(id) {
  if (id.startsWith('src:') || id === AGG.sources) return 'sources';
  if (id.startsWith('rule:') || id === AGG.rules) return 'rules';
  if (id.startsWith('gate:')) return 'gates';
  if (id.startsWith('x:')) return 'extra';
  if (id === AI_ID) return 'ai';
  return 'channels';
}

// aiNode turns a GET /ai/status snapshot into the AI triage node of the
// notification-center pipeline. null when AI is off (no analyzers) so
// the graph stays three-tier. Count = tier-2 cloud calls today (the
// only metered part of the AI layer); health: degraded/breaker → bad,
// budget exhausted → warn, else ok.
export function aiNode(status) {
  if (!status || !Array.isArray(status.analyzers) || status.analyzers.length === 0) return null;
  const budget = Number(status.daily_budget ?? 0);
  const used = Number(status.tier2_used_today ?? 0);
  const health = (status.degraded || status.breaker_open) ? 'bad'
    : (budget > 0 && used >= budget) ? 'warn' : 'ok';
  return {
    id: AI_ID, label: 'AI', kind: 'ai', tier: 'ai', count: used,
    enabled: !(status.degraded || status.breaker_open),
    health, budget, used,
    analyzers: status.analyzers.map((a) => ({
      name: a.name ?? '?', tier: Number(a.tier ?? 0),
      state: a.state ?? 'ok', fails: Number(a.consecutive_errors ?? 0),
    })),
  };
}

// withAINode floats the AI triage node above the pipeline (between the
// sources and rules columns) and draws a dashed link down to the rules
// column anchor. Purely additive: returns a new layout, everything else
// untouched — the AI layer annotates dispatch, it never gates traffic,
// so it must not sit on any real edge path. The node sits at negative y,
// so the layout carries vbY/vbH: the 2D viewBox must shift up to keep
// it in frame (3D has no clipping and reads the node directly).
export function withAINode(layout, node) {
  if (!node || !layout?.nodes?.length) return layout;
  const col0 = layout.nodes.find((n) => n.tier === 'sources');
  const col1 = layout.nodes.find((n) => n.tier === 'rules');
  if (!col0 || !col1) return layout;
  const w = Math.round(col1.w * 0.72);
  const h = Math.round(col1.h * 0.8);
  const x = (col0.x + col1.x) / 2;
  const top = Math.min(...layout.nodes.map((n) => n.y - n.h / 2));
  const y = top - h;
  const ai = { ...node, x, y, w, h };
  const anchorY = y + h + (rulesCenter(layout) - (y + h)) / 2;
  const dx = (col1.x - col1.w / 2 - x) * 0.5;
  const vbY = Math.min(0, y - 8);
  return {
    ...layout,
    nodes: [...layout.nodes, ai],
    byId: new Map(layout.byId).set(AI_ID, ai),
    vbY,
    vbH: layout.height - vbY,
    aiLinkPts: { x1: x + w / 2 - 8, y1: y + h / 2, x2: col1.x - col1.w / 2, y2: anchorY },
    aiLink: `M${x + w / 2 - 8} ${y + h / 2}C${x + w / 2 + dx} ${y + h / 2},${col1.x - col1.w / 2 - dx} ${anchorY},${col1.x - col1.w / 2} ${anchorY}`,
  };
}

function rulesCenter(layout) {
  const ys = layout.nodes.filter((n) => n.tier === 'rules').map((n) => n.y);
  if (!ys.length) return layout.height / 2;
  return (Math.min(...ys) + Math.max(...ys)) / 2;
}

// buildFlow aggregates the three tiers and the two edge sets.
//   sources  — configured ingest entry sources (from tokens; empty source
//              normalizes to "custom"), plus distinct notification Source
//              values and sources named by a rule selector but not yet seen.
//              Each node carries configured/tokenCount/sel so the UI can
//              tell real configuration from historical/selector-only traffic.
//   rules    — every rule, count = notifications it produced; a RuleID
//              referenced by a notification but absent from the list
//              becomes a "ghost" (deleted rule) so its edges still land
//   channels — every channel; a rule target that no longer exists is a
//              ghost too
//   s2r      — source → rule, weight = notifications (DB stats when given)
//   r2c      — rule → channel from rule.Channels (weight = rule count)
//              and rule.EscalateTo (esc: true, drawn dashed)
//   index    — notification id → {source, ruleID}: lets a later delivery
//              SSE event (which only names the notification) find its edge
export function buildFlow({ rules = [], channels = [], notifications = [], tokens = [], stats = null } = {}) {
  // Configured ingress entries come from the same /ingest-tokens table the
  // Settings page renders — this is the single source of truth for "入口".
  const configuredMap = new Map();
  for (const tk of tokens ?? []) {
    const name = String(pick(tk, 'DefaultSource') || 'custom');
    const entry = configuredMap.get(name) ?? { tokenCount: 0 };
    entry.tokenCount += 1;
    configuredMap.set(name, entry);
  }
  const mkSource = (name) => {
    const cfg = configuredMap.get(name);
    return {
      id: srcId(name), label: name, kind: 'source', count: 0,
      configured: !!cfg, tokenCount: cfg?.tokenCount ?? 0, sel: false,
    };
  };
  const srcMap = new Map();
  for (const name of configuredMap.keys()) srcMap.set(name, mkSource(name));

  const ruleCount = new Map();
  const s2rMap = new Map();
  const index = new Map();

  // DB-backed stats cover every retained notification, not just the
  // truncated window passed to the browser. When absent, fall back to the
  // provided notifications list (unit tests / degraded mode).
  if (stats) {
    for (const [source, count] of Object.entries(stats.sources ?? {})) {
      const s = srcMap.get(source) ?? mkSource(source);
      s.count = Number(count) || 0;
      srcMap.set(source, s);
    }
    for (const [rid, count] of Object.entries(stats.rules ?? {})) {
      ruleCount.set(Number(rid), Number(count) || 0);
    }
    for (const e of stats.edges ?? []) {
      const source = String(pick(e, 'Source') || '?');
      const rid = Number(pick(e, 'RuleID') ?? 0);
      if (!rid) continue;
      const s = srcMap.get(source) ?? mkSource(source);
      srcMap.set(source, s);
      const k = `${s.id}→${ruleId(rid)}`;
      s2rMap.set(k, { from: s.id, to: ruleId(rid), count: Number(pick(e, 'Count') ?? 0) || 0 });
    }
  } else {
    for (const n of notifications) {
      const source = String(pick(n, 'Source') || '?');
      const rid = Number(pick(n, 'RuleID') ?? 0);
      const id = pick(n, 'ID');
      if (id !== undefined) index.set(String(id), { source, ruleID: rid });
      const s = srcMap.get(source) ?? mkSource(source);
      s.count += 1;
      srcMap.set(source, s);
      if (rid) {
        ruleCount.set(rid, (ruleCount.get(rid) ?? 0) + 1);
        const k = `${s.id}→${ruleId(rid)}`;
        const e = s2rMap.get(k) ?? { from: s.id, to: ruleId(rid), count: 0 };
        e.count += 1;
        s2rMap.set(k, e);
      }
    }
  }
  // The notification window is still indexed for live delivery attribution
  // even when authoritative counts come from stats.
  if (stats) {
    for (const n of notifications) {
      const id = pick(n, 'ID');
      if (id !== undefined) index.set(String(id), {
        source: String(pick(n, 'Source') || '?'), ruleID: Number(pick(n, 'RuleID') ?? 0),
      });
    }
  }

  const ruleNodes = [];
  const seenRules = new Set();
  for (const r of rules) {
    const id = Number(pick(r, 'ID'));
    seenRules.add(id);
    const src = pick(pick(r, 'Match'), 'source') || '';
    if (src) {
      const s = srcMap.get(src) ?? mkSource(src);
      s.sel = true;
      srcMap.set(src, s);
    }
    ruleNodes.push({
      id: ruleId(id), label: pick(r, 'Name') || `#${id}`, kind: 'rule',
      count: ruleCount.get(id) ?? 0,
      enabled: pick(r, 'Enabled') !== false,
      escalates: (pick(r, 'EscalateTo') ?? []).length > 0,
      channels: pick(r, 'Channels') ?? [],
      escalateTo: pick(r, 'EscalateTo') ?? [],
      priority: Number(pick(r, 'Priority') ?? 100), // scene ordering (switchyard)
    });
  }
  for (const [rid, count] of ruleCount) {
    if (!seenRules.has(rid)) {
      ruleNodes.push({ id: ruleId(rid), label: `#${rid}`, kind: 'rule', count, enabled: false, ghost: true, channels: [], escalateTo: [], priority: 100 });
    }
  }

  const chMap = new Map();
  for (const c of channels) {
    const name = pick(c, 'Name');
    chMap.set(name, {
      id: chId(name), label: name, kind: 'channel', count: 0,
      enabled: pick(c, 'Enabled') !== false,
      health: pick(c, 'HealthStatus') || '',
      type: pick(c, 'Type') || '',
    });
  }

  const r2cMap = new Map();
  const addR2C = (rule, name, esc) => {
    if (!chMap.has(name)) chMap.set(name, { id: chId(name), label: name, kind: 'channel', count: 0, enabled: false, ghost: true, health: '', type: '' });
    const ch = chMap.get(name);
    ch.count += rule.count;
    const k = `${rule.id}→${ch.id}:${esc ? 'e' : 'n'}`;
    const e = r2cMap.get(k) ?? { from: rule.id, to: ch.id, count: 0, esc };
    e.count += rule.count;
    r2cMap.set(k, e);
  };
  for (const r of ruleNodes) {
    for (const name of r.channels) addR2C(r, name, false);
    for (const name of r.escalateTo) addR2C(r, name, true);
  }

  // Configured entries first (stable, matches Settings order), then by
  // retained-notification volume, then by name.
  const sources = [...srcMap.values()].sort((a, b) =>
    Number(b.configured) - Number(a.configured) || b.count - a.count || a.label.localeCompare(b.label));
  return {
    sources, rules: ruleNodes, channels: [...chMap.values()],
    s2r: [...s2rMap.values()], r2c: [...r2cMap.values()], index,
  };
}

// scopeFlow narrows a flow to the part one page owns. The notification
// center draws the full graph; the rules page keeps every rule and the
// channels they target; the channels page keeps every channel and the rules
// wired into it. The SOURCE tier is deliberately kept whole on every page:
// it represents configured ingress entries (plus any observed/selector-only
// sources), so the entry count shown on Rules, Channels and History always
// matches the real ingest configuration in Settings — pruning it per page
// was what made those numbers disagree. Only rules/channels/edges are scoped.
export function scopeFlow(flow, scope = 'full') {
  if (scope !== 'rules' && scope !== 'channels') return flow;
  if (scope === 'rules') {
    const ruleIds = new Set(flow.rules.map((r) => r.id));
    const chIds = new Set(flow.r2c.map((e) => e.to));
    return {
      ...flow,
      channels: flow.channels.filter((c) => chIds.has(c.id)),
      s2r: flow.s2r.filter((e) => ruleIds.has(e.to)),
      r2c: flow.r2c,
    };
  }
  const ruleIds = new Set(flow.r2c.map((e) => e.from));
  const s2r = flow.s2r.filter((e) => ruleIds.has(e.to));
  return {
    ...flow,
    rules: flow.rules.filter((r) => ruleIds.has(r.id)),
    s2r,
    r2c: flow.r2c,
  };
}
// indexNotification records a live notification so its deliveries can be
// attributed. Returns the pulse descriptor for the source→rule hop (or
// null when the payload lacks a rule).
export function indexNotification(index, n) {
  const source = pick(n, 'Source') || '?';
  const rid = Number(pick(n, 'RuleID') ?? 0);
  const id = pick(n, 'ID');
  if (id !== undefined) index.set(String(id), { source, ruleID: rid });
  if (!rid) return null;
  return {
    kind: 's2r', from: srcId(source), to: ruleId(rid), status: 'sent',
    sev: String(pick(n, 'Severity') ?? 'info'), noteId: id !== undefined ? String(id) : '',
    ...(pick(n, 'Resolved') ? { resolved: true } : {}),
  };
}

// SEV_TONE maps a fault severity to its ticker / flash tone.
const SEV_TONE = { info: 'info', warning: 'warn', error: 'bad', critical: 'bad' };

// noteTone is the tone a notification shows in the flow ticker: a recovery
// reads ok whatever severity it carries (the severity says what recovered).
export function noteTone(sev, resolved) {
  if (resolved) return 'ok';
  return SEV_TONE[sev] ?? 'info';
}

// pulsesFor maps one live bus event to zero or more edge pulses.
//   notification → source→rule (and indexes it)
//   delivery     → rule→channel, status sent|failed (needs the index)
//   escalation   → a node pulse on the rule (no edge)
export function pulsesFor(ev, index) {
  if (!ev || !ev.data) return [];
  if (ev.kind === 'notification') {
    const p = indexNotification(index, ev.data);
    return p ? [p] : [];
  }
  if (ev.kind === 'delivery') {
    const d = ev.data;
    const noteId = String(pick(d, 'notification_id') ?? pick(d, 'NotificationID') ?? '');
    const hit = index.get(noteId);
    const channel = pick(d, 'channel') ?? pick(d, 'ChannelName');
    if (!hit || !hit.ruleID || !channel) return [];
    const status = String(pick(d, 'status') ?? 'sent');
    return [{ kind: 'r2c', from: ruleId(hit.ruleID), to: chId(channel), status: status === 'sent' ? 'sent' : status.startsWith('skipped') ? 'skipped' : 'failed', noteId }];
  }
  if (ev.kind === 'escalation') {
    const noteId = String(pick(ev.data, 'notification_id') ?? '');
    const hit = index.get(noteId);
    if (!hit || !hit.ruleID) return [];
    return [{ kind: 'esc', node: ruleId(hit.ruleID), noteId }];
  }
  return [];
}

// remapId folds a node id into its tier aggregate when that tier is
// collapsed, so pulses keep landing on whatever is drawn.
export function remapId(id, collapsed = {}) {
  if (!id) return id;
  const tier = tierOf(id);
  if (tier === 'ai') return id; // the AI node is standalone, never folded
  return collapsed[tier] ? AGG[tier] : id;
}

function mergeEdges(edges) {
  const m = new Map();
  for (const e of edges) {
    const k = `${e.from}→${e.to}`;
    const cur = m.get(k);
    if (cur) {
      cur.count += e.count;
      cur.esc = cur.esc && !!e.esc; // any plain edge wins over dashed
    } else {
      m.set(k, { ...e, esc: !!e.esc });
    }
  }
  return [...m.values()];
}

// collapseTiers returns the drawable view for a collapse state: a
// collapsed tier becomes one aggregate node carrying the member count,
// and edges touching it are merged (weights summed).
export function collapseTiers(flow, collapsed = {}) {
  const agg = (tier, nodes, kind) => ({
    id: AGG[tier], kind, agg: nodes.length, label: '',
    count: nodes.reduce((s, n) => s + n.count, 0),
    enabled: true,
  });
  const view = {
    sources: collapsed.sources ? [agg('sources', flow.sources, 'source')] : flow.sources,
    rules: collapsed.rules ? [agg('rules', flow.rules, 'rule')] : flow.rules,
    channels: collapsed.channels ? [agg('channels', flow.channels, 'channel')] : flow.channels,
  };
  view.s2r = mergeEdges(flow.s2r.map((e) => ({ ...e, from: remapId(e.from, collapsed), to: remapId(e.to, collapsed) })));
  view.r2c = mergeEdges(flow.r2c.map((e) => ({ ...e, from: remapId(e.from, collapsed), to: remapId(e.to, collapsed) })));
  return view;
}

// edgeWidth maps a weight to a stroke width — linear, capped so a hot
// path never swallows its neighbours.
export function edgeWidth(count) {
  return 1.2 + Math.min(Math.max(count, 0), 40) * 0.11;
}

export function shortLabel(s, max = 18) {
  const str = String(s ?? '');
  return str.length > max ? `${str.slice(0, max - 1)}…` : str;
}

// layoutFlow assigns column/row coordinates (three centered columns,
// rows vertically centered per tier) and bezier path strings for edges.
// All numbers are in the SVG user space of a `width`-wide viewBox.
export function layoutFlow(view, opts = {}) {
  const { width = 1000, nodeW = 196, nodeH = 40, gap = 14, pad = 26, minHeight = 190 } = opts;
  const rows = Math.max(view.sources.length, view.rules.length, view.channels.length, 1);
  const height = Math.max(minHeight, rows * (nodeH + gap) - gap + pad * 2);
  const colX = [pad + nodeW / 2, width / 2, width - pad - nodeW / 2];
  const nodes = [];
  const byId = new Map();
  [view.sources, view.rules, view.channels].forEach((list, ci) => {
    const total = list.length * (nodeH + gap) - gap;
    const y0 = (height - total) / 2 + nodeH / 2;
    list.forEach((n, i) => {
      const node = { ...n, tier: TIERS[ci], x: colX[ci], y: y0 + i * (nodeH + gap), w: nodeW, h: nodeH };
      nodes.push(node);
      byId.set(node.id, node);
    });
  });
  const mkEdge = (e) => {
    const a = byId.get(e.from);
    const b = byId.get(e.to);
    if (!a || !b) return null;
    const x1 = a.x + a.w / 2;
    const x2 = b.x - b.w / 2;
    const dx = (x2 - x1) * 0.45;
    return {
      ...e, id: `${e.from}→${e.to}`, x1, y1: a.y, x2, y2: b.y,
      d: `M${x1} ${a.y}C${x1 + dx} ${a.y},${x2 - dx} ${b.y},${x2} ${b.y}`,
      width: edgeWidth(e.count),
    };
  };
  const edges = [...view.s2r.map(mkEdge), ...view.r2c.map(mkEdge)].filter(Boolean);
  return { width, height, nodes, edges, byId };
}

// focusSet returns the ids visible when `focusId` is selected: itself
// plus everything one hop upstream/downstream along drawn edges.
export function focusSet(view, focusId) {
  if (!focusId) return null;
  const keep = new Set([focusId]);
  for (const e of [...view.s2r, ...view.r2c]) {
    if (e.from === focusId) keep.add(e.to);
    if (e.to === focusId) keep.add(e.from);
  }
  return keep;
}

// createPulseBus is the tiny fan-out the panel uses to hand live pulses
// to whichever renderer (2D / 3D) is mounted; subscribers are plain
// functions, unsubscribe via the returned closure.
export function createPulseBus() {
  const subs = new Set();
  return {
    on(fn) { subs.add(fn); return () => subs.delete(fn); },
    emit(p) { for (const fn of subs) fn(p); },
    get size() { return subs.size; },
  };
}

// pulseColor picks the CSS token / hex for a pulse: hop colour for the
// source→rule leg, delivery outcome for rule→channel.
export function pulseColor(p) {
  if (p.kind === 's2r') return 'info';
  if (p.status === 'failed') return 'bad';
  if (p.status === 'skipped') return 'muted';
  return 'ok';
}

// buildRails derives the full-chain side rails (#125) from real data:
// L0 gate drop counts (live SSE gate events) and the fan-out destinations
// (escalation, per-person subscriptions, federation sites, mesh peers).
// Gate nodes are always present so their counters/flash work before the
// first drop arrives; fan-out nodes only appear when configured (or for
// escalation/subscriptions whenever that path exists).
export function buildRails({ gateCounts = {}, subscriptions = [], federationSites = [], mesh = null } = {}) {
  const gates = GATE_LIST.map((g) => ({
    id: gateId(g), label: g, kind: 'gate', tier: 'gates', gate: g,
    count: Number(gateCounts[g] ?? 0),
  }));
  const fanout = [
    { id: extraId('escalation'), label: 'escalation', kind: 'extra', tier: 'extra', extra: 'escalation',
      count: Number(mesh?.escalations ?? subscriptions.escalations ?? 0) },
  ];
  if (Array.isArray(subscriptions) && subscriptions.length) {
    fanout.push({ id: extraId('subscriptions'), label: 'subscriptions', kind: 'extra', tier: 'extra', extra: 'subscriptions', count: subscriptions.length });
  }
  if (Array.isArray(federationSites) && federationSites.length) {
    fanout.push({ id: extraId('federation'), label: 'federation', kind: 'extra', tier: 'extra', extra: 'federation', count: federationSites.length });
  }
  if (mesh && (mesh.enabled !== false) && (mesh.members?.length || mesh.node_name || mesh.state)) {
    fanout.push({ id: extraId('mesh'), label: 'mesh', kind: 'extra', tier: 'extra', extra: 'mesh', count: Number(mesh.members?.length ?? 0) });
  }
  return { gates, fanout };
}

// railNodeIds is the full-chain node id set used for keyboard lists / tests.
export function railNodeIds(rails) {
  return [...(rails?.gates ?? []), ...(rails?.fanout ?? [])].map((n) => n.id);
}
