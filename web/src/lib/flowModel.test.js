import { describe, it, expect } from 'vitest';
import {
  buildFlow, scopeFlow, collapseTiers, pulsesFor, indexNotification, remapId,
  layoutFlow, focusSet, edgeWidth, tierOf, pick, createPulseBus, pulseColor,
  AI_ID, aiNode, withAINode, noteTone, buildRails, GATE_LIST, gateId, extraId, railNodeIds,
} from './flowModel.js';

const RULES = [
  { ID: 1, Name: 'nvr-all', Match: { source: 'mibee-nvr' }, Channels: ['scout'], EscalateTo: ['sms'], Enabled: true, Priority: 10 },
  { ID: 2, Name: 'quiet', Match: {}, Channels: [], EscalateTo: [], Enabled: false },
];
const CHANNELS = [
  { ID: 1, Name: 'scout', Type: 'scout', Enabled: true, HealthStatus: 'ok' },
  { ID: 2, Name: 'sms', Type: 'twilio', Enabled: true, HealthStatus: '' },
];
const NOTIFS = [
  { ID: 'n1', Source: 'mibee-nvr', RuleID: 1, CreatedAt: '2026-11-02T10:00:00Z' },
  { ID: 'n2', Source: 'mibee-nvr', RuleID: 1, CreatedAt: '2026-11-02T10:01:00Z' },
  { ID: 'n3', Source: 'zabbix', RuleID: 7, CreatedAt: '2026-11-02T10:02:00Z' },
];

describe('buildFlow', () => {
  const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS });

  it('aggregates sources by Source with counts, sorted by count', () => {
    expect(f.sources.map((s) => [s.label, s.count])).toEqual([['mibee-nvr', 2], ['zabbix', 1]]);
  });

  it('counts per rule and adds ghost rules for deleted ones', () => {
    const r1 = f.rules.find((r) => r.id === 'rule:1');
    expect(r1.count).toBe(2);
    const ghost = f.rules.find((r) => r.id === 'rule:7');
    expect(ghost?.ghost).toBe(true);
    expect(ghost?.count).toBe(1);
  });

  it('keeps zero-count rules from the list', () => {
    expect(f.rules.find((r) => r.id === 'rule:2')?.count).toBe(0);
  });

  it('carries priority (default 100) for scene ordering', () => {
    expect(f.rules.find((r) => r.id === 'rule:1')?.priority).toBe(10);
    expect(f.rules.find((r) => r.id === 'rule:2')?.priority).toBe(100);
    const ghost = f.rules.find((r) => r.id === 'rule:7');
    expect(ghost?.priority).toBe(100, 'ghost rules fall back to the default priority');
  });

  it('builds s2r edges weighted by notifications', () => {
    expect(f.s2r).toContainEqual({ from: 'src:mibee-nvr', to: 'rule:1', count: 2 });
    expect(f.s2r).toContainEqual({ from: 'src:zabbix', to: 'rule:7', count: 1 });
  });

  it('builds r2c edges from targets, escalation edges dashed', () => {
    const plain = f.r2c.find((e) => e.from === 'rule:1' && e.to === 'ch:scout');
    expect(plain.count).toBe(2);
    expect(plain.esc).toBe(false);
    const esc = f.r2c.find((e) => e.from === 'rule:1' && e.to === 'ch:sms');
    expect(esc.esc).toBe(true);
  });

  it('adds ghost channels for rule targets that no longer exist', () => {
    const flow = buildFlow({ rules: [{ ID: 9, Name: 'x', Match: {}, Channels: ['gone'] }], channels: [], notifications: [] });
    expect(flow.channels.find((c) => c.id === 'ch:gone')?.ghost).toBe(true);
  });

  it('indexes notifications for later delivery attribution', () => {
    expect(f.index.get('n1')).toEqual({ source: 'mibee-nvr', ruleID: 1 });
  });

  it('accepts snake_case keys too (SSE shapes)', () => {
    const flow = buildFlow({ rules: [], channels: [], notifications: [{ id: 'x', source: 's', rule_id: 3 }] });
    expect(flow.s2r).toContainEqual({ from: 'src:s', to: 'rule:3', count: 1 });
  });
});

describe('scopeFlow', () => {
  const R = [
    { ID: 1, Name: 'r1', Match: { source: 'edge-agent' }, Channels: ['c1'], EscalateTo: [], Enabled: true },
    { ID: 2, Name: 'idle', Match: {}, Channels: [], EscalateTo: [], Enabled: true }, // wired to nothing
  ];
  const C = [
    { Name: 'c1', Type: 'ntfy', Enabled: true, HealthStatus: 'ok' },
    { Name: 'spare', Type: 'smtp', Enabled: true, HealthStatus: '' }, // targeted by no rule
  ];
  const N = [
    { ID: 'a', Source: 'nvr', RuleID: 1 },
    { ID: 'b', Source: 'orphan', RuleID: 0 }, // never attributed to a rule
  ];
  const f = buildFlow({ rules: R, channels: C, notifications: N });

  it('passes the flow through untouched on full or unknown scope', () => {
    expect(scopeFlow(f, 'full')).toBe(f);
    expect(scopeFlow(f, 'weird')).toBe(f);
  });

  it('rules scope: every rule and every configured/observed source stays; untargeted channels drop', () => {
    const v = scopeFlow(f, 'rules');
    expect(v.rules.map((r) => r.id).sort()).toEqual(['rule:1', 'rule:2']);
    expect(v.channels.map((c) => c.id)).toEqual(['ch:c1']);
    expect(v.sources.map((s) => s.id)).toEqual(['src:nvr', 'src:orphan', 'src:edge-agent']); // full source tier
    expect(v.s2r).toEqual([{ from: 'src:nvr', to: 'rule:1', count: 1 }]);
    expect(v.r2c.map((e) => `${e.from}→${e.to}`)).toEqual(['rule:1→ch:c1']);
  });

  it('channels scope: every channel and full source tier stay; unwired rules and selector-only edges drop', () => {
    const v = scopeFlow(f, 'channels');
    expect(v.channels.map((c) => c.id).sort()).toEqual(['ch:c1', 'ch:spare']);
    expect(v.rules.map((r) => r.id)).toEqual(['rule:1']);
    expect(v.sources.map((s) => s.id)).toEqual(['src:nvr', 'src:orphan', 'src:edge-agent']);
    expect(v.s2r.every((e) => e.to === 'rule:1')).toBe(true);
  });

  it('ghost rules keep their history edges in rules scope but drop out of channels scope', () => {
    const flow = buildFlow({ rules: R, channels: C, notifications: [...N, { ID: 'c', Source: 'zbx', RuleID: 9 }] });
    const vr = scopeFlow(flow, 'rules');
    expect(vr.rules.find((r) => r.id === 'rule:9')?.ghost).toBe(true);
    expect(vr.sources.map((s) => s.id)).toContain('src:zbx');
    const vc = scopeFlow(flow, 'channels');
    expect(vc.rules.find((r) => r.id === 'rule:9')).toBeUndefined();
    expect(vc.sources.map((s) => s.id)).toEqual(['src:nvr', 'src:orphan', 'src:zbx', 'src:edge-agent']);
  });
});

describe('collapseTiers', () => {
  const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS });

  it('collapsed sources fold into one aggregate with merged edges', () => {
    const v = collapseTiers(f, { sources: true });
    expect(v.sources).toHaveLength(1);
    expect(v.sources[0].agg).toBe(2);
    const e = v.s2r.find((x) => x.to === 'rule:1');
    expect(e.from).toBe('agg:sources');
    expect(e.count).toBe(2);
  });

  it('collapsed rules remap both edge sets', () => {
    const v = collapseTiers(f, { rules: true });
    expect(v.rules[0].id).toBe('agg:rules');
    expect(v.s2r.every((e) => e.to === 'agg:rules')).toBe(true);
    expect(v.r2c.every((e) => e.from === 'agg:rules')).toBe(true);
    const merged = v.r2c.find((e) => e.to === 'ch:scout');
    expect(merged.count).toBe(2);
  });

  it('collapsed channels merge incoming edges, sums weights', () => {
    const v = collapseTiers(f, { channels: true });
    expect(v.channels[0].agg).toBe(2);
    const toScout = v.r2c.filter((e) => e.to === 'agg:channels');
    expect(toScout).toHaveLength(1);
    expect(toScout[0].count).toBe(4); // plain(2) + esc(2)
  });

  it('identity when nothing collapsed', () => {
    const v = collapseTiers(f, {});
    expect(v.sources).toBe(f.sources);
    expect(v.s2r).toHaveLength(f.s2r.length);
  });
});

describe('pulsesFor', () => {
  it('notification → s2r pulse and index entry', () => {
    const idx = new Map();
    const pulses = pulsesFor({ kind: 'notification', data: { ID: 'n9', Source: 's', RuleID: 4 } }, idx);
    expect(pulses).toEqual([{ kind: 's2r', from: 'src:s', to: 'rule:4', status: 'sent', sev: 'info', noteId: 'n9' }]);
    expect(idx.get('n9')).toEqual({ source: 's', ruleID: 4 });
    const warned = pulsesFor({ kind: 'notification', data: { ID: 'n10', Source: 's', RuleID: 4, Severity: 'critical' } }, idx);
    expect(warned[0].sev).toBe('critical');
    expect(warned[0].resolved).toBeUndefined();
    const back = pulsesFor({ kind: 'notification', data: { ID: 'n11', Source: 's', RuleID: 4, Severity: 'critical', Resolved: true } }, idx);
    expect(back[0].resolved).toBe(true);
  });

  it('noteTone: a recovery reads ok whatever its severity; faults by severity', () => {
    expect(noteTone('critical', true)).toBe('ok');
    expect(noteTone('critical', false)).toBe('bad');
    expect(noteTone('error')).toBe('bad');
    expect(noteTone('warning')).toBe('warn');
    expect(noteTone('info')).toBe('info');
    expect(noteTone('weird')).toBe('info');
  });

  it('delivery → r2c pulse with status via the index', () => {
    const idx = new Map([['n9', { source: 's', ruleID: 4 }]]);
    expect(pulsesFor({ kind: 'delivery', data: { notification_id: 'n9', channel: 'scout', status: 'sent' } }, idx))
      .toEqual([{ kind: 'r2c', from: 'rule:4', to: 'ch:scout', status: 'sent', noteId: 'n9' }]);
    expect(pulsesFor({ kind: 'delivery', data: { notification_id: 'n9', channel: 'scout', status: 'failed' } }, idx)[0].status).toBe('failed');
    expect(pulsesFor({ kind: 'delivery', data: { notification_id: 'n9', channel: 'scout', status: 'skipped:cooldown' } }, idx)[0].status).toBe('skipped');
  });

  it('unknown notification / missing fields → no pulse', () => {
    const idx = new Map();
    expect(pulsesFor({ kind: 'delivery', data: { notification_id: 'zz', channel: 'x', status: 'sent' } }, idx)).toEqual([]);
    expect(pulsesFor({ kind: 'delivery', data: {} }, idx)).toEqual([]);
    expect(pulsesFor(null, idx)).toEqual([]);
  });

  it('escalation → node pulse on the owning rule', () => {
    const idx = new Map([['n9', { source: 's', ruleID: 4 }]]);
    expect(pulsesFor({ kind: 'escalation', data: { notification_id: 'n9' } }, idx))
      .toEqual([{ kind: 'esc', node: 'rule:4', noteId: 'n9' }]);
  });
});

describe('aiNode / withAINode', () => {
  it('null when AI is off (no snapshot / no analyzers)', () => {
    expect(aiNode(null)).toBeNull();
    expect(aiNode({})).toBeNull();
    expect(aiNode({ analyzers: [] })).toBeNull();
  });

  it('maps health: degraded → bad, budget exhausted → warn, else ok', () => {
    const ok = aiNode({ daily_budget: 100, tier2_used_today: 3, analyzers: [{ name: 'a', tier: 2, state: 'ok' }] });
    expect(ok.health).toBe('ok');
    expect(ok.count).toBe(3);
    expect(aiNode({ analyzers: [{ name: 'a', tier: 1, state: 'breaker_open' }], degraded: true }).health).toBe('bad');
    expect(aiNode({ daily_budget: 100, tier2_used_today: 100, analyzers: [{ name: 'a', tier: 2, state: 'ok' }] }).health).toBe('warn');
  });

  it('withAINode floats the node above the stack, keeps everything else', () => {
    const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS });
    const layout = layoutFlow(collapseTiers(f, {}), { width: 1000 });
    const ai = aiNode({ daily_budget: 100, tier2_used_today: 7, analyzers: [{ name: 'embedded', tier: 1, state: 'ok' }] });
    const out = withAINode(layout, ai);
    expect(out.nodes).toHaveLength(layout.nodes.length + 1);
    const node = out.nodes.find((n) => n.id === AI_ID);
    expect(node.label).toBe('AI');
    expect(node.count).toBe(7);
    const top = Math.min(...layout.nodes.map((n) => n.y - n.h / 2));
    expect(node.y + node.h / 2).toBeLessThanOrEqual(top);
    expect(out.aiLink).toMatch(/^M/);
    expect(out.aiLinkPts.x2).toBeGreaterThan(out.aiLinkPts.x1);
    // the AI card sits above y=0 → the layout carries the viewBox shift
    expect(out.vbY).toBeLessThanOrEqual(0);
    expect(out.vbH).toBe(layout.height - out.vbY);
    // untouched passthroughs
    expect(out.edges).toEqual(layout.edges);
    expect(withAINode(layout, null)).toBe(layout);
    expect(out.nodes.find((n) => n.id === 'rule:1')).toEqual(layout.nodes.find((n) => n.id === 'rule:1'));
  });

  it('tierOf knows the AI id and remapId leaves it standalone', () => {
    expect(tierOf(AI_ID)).toBe('ai');
    expect(remapId(AI_ID, { sources: true, rules: true, channels: true })).toBe(AI_ID);
  });
});

describe('helpers', () => {
  it('pick falls through PascalCase → camelCase → snake_case', () => {
    expect(pick({ Source: 1 }, 'Source')).toBe(1);
    expect(pick({ source: 2 }, 'Source')).toBe(2);
    expect(pick({ RuleID: 3 }, 'RuleID')).toBe(3);
    expect(pick({ ruleID: 4 }, 'RuleID')).toBe(4);
    expect(pick({ rule_id: 5 }, 'RuleID')).toBe(5);
    expect(pick({ notification_id: 'a' }, 'NotificationID')).toBe('a');
    expect(pick({}, 'Source')).toBeUndefined();
    expect(pick(null, 'Source')).toBeUndefined();
  });

  it('remapId folds into tier aggregates', () => {
    expect(remapId('src:a', { sources: true })).toBe('agg:sources');
    expect(remapId('src:a', {})).toBe('src:a');
    expect(remapId('rule:1', { rules: true })).toBe('agg:rules');
    expect(remapId('ch:x', { channels: true })).toBe('agg:channels');
  });

  it('tierOf classifies ids', () => {
    expect(tierOf('src:a')).toBe('sources');
    expect(tierOf('agg:rules')).toBe('rules');
    expect(tierOf('ch:x')).toBe('channels');
  });

  it('edgeWidth is linear and capped', () => {
    expect(edgeWidth(0)).toBeCloseTo(1.2);
    expect(edgeWidth(40)).toBeCloseTo(edgeWidth(400));
    expect(edgeWidth(10)).toBeGreaterThan(edgeWidth(5));
  });

  it('focusSet keeps the node plus one hop both ways', () => {
    const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS });
    const keep = focusSet(f, 'rule:1');
    expect(keep.has('rule:1')).toBe(true);
    expect(keep.has('src:mibee-nvr')).toBe(true);
    expect(keep.has('ch:scout')).toBe(true);
    expect(keep.has('ch:sms')).toBe(true);
    expect(keep.has('rule:2')).toBe(false);
    expect(focusSet(f, null)).toBeNull();
  });

  it('pulse bus fans out and unsubscribes', () => {
    const bus = createPulseBus();
    const got = [];
    const off = bus.on((p) => got.push(p));
    bus.emit({ kind: 's2r' });
    expect(got).toHaveLength(1);
    expect(bus.size).toBe(1);
    off();
    bus.emit({ kind: 's2r' });
    expect(got).toHaveLength(1);
    expect(bus.size).toBe(0);
  });

  it('pulseColor: hop colour for s2r, outcome colour for r2c', () => {
    expect(pulseColor({ kind: 's2r' })).toBe('info');
    expect(pulseColor({ kind: 'r2c', status: 'sent' })).toBe('ok');
    expect(pulseColor({ kind: 'r2c', status: 'failed' })).toBe('bad');
    expect(pulseColor({ kind: 'r2c', status: 'skipped' })).toBe('muted');
  });
});

describe('layoutFlow', () => {
  const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS });

  it('places the three tiers in ordered columns', () => {
    const l = layoutFlow(f, {});
    const xOf = (tier) => l.nodes.filter((n) => n.tier === tier).map((n) => n.x);
    expect(Math.min(...xOf('sources'))).toBeLessThan(Math.min(...xOf('rules')));
    expect(Math.min(...xOf('rules'))).toBeLessThan(Math.min(...xOf('channels')));
    const xs = l.nodes.map((n) => n.x);
    for (const x of xs) {
      expect(x).toBeGreaterThan(0);
      expect(x).toBeLessThan(l.width);
    }
  });

  it('grows height with the tallest tier and honors minHeight', () => {
    const tall = { sources: Array.from({ length: 12 }, (_, i) => ({ id: `src:${i}`, label: `s${i}`, kind: 'source', count: 0 })), rules: [], channels: [], s2r: [], r2c: [] };
    expect(layoutFlow(tall, {}).height).toBeGreaterThan(12 * 40);
    expect(layoutFlow({ sources: [], rules: [], channels: [], s2r: [], r2c: [] }, {}).height).toBeGreaterThanOrEqual(190);
  });

  it('edge paths run from the from-node right edge to the to-node left edge', () => {
    const v = collapseTiers(f, {});
    const l = layoutFlow(v, { nodeW: 196 });
    const e = l.edges.find((x) => x.id === 'src:mibee-nvr→rule:1');
    expect(e.d.startsWith('M')).toBe(true);
    expect(e.d).toContain('C');
    expect(e.x1).toBeCloseTo(26 + 196); // right edge of the left column
    const e2 = l.edges.find((x) => x.id === 'rule:1→ch:sms');
    expect(e2.x2).toBeCloseTo(1000 - 26 - 196); // left edge of the right column
  });

  it('drops edges whose endpoints are missing', () => {
    const v = { sources: [], rules: [], channels: [], s2r: [{ from: 'src:x', to: 'rule:9', count: 1 }], r2c: [] };
    expect(layoutFlow(v, {}).edges).toHaveLength(0);
  });
});

describe('configured ingress sources + DB-backed stats', () => {
  const TOKENS = [
    { id: 1, name: 'nvr', default_source: 'mibee-nvr', protocols: ['webhook'] },
    { id: 2, name: 'nvr-b', default_source: 'mibee-nvr', protocols: ['webhook'] },
    { id: 3, name: 'blank', default_source: '', protocols: ['webhook'] },
  ];
  const STATS = {
    sources: { 'mibee-nvr': 5, zabbix: 1, custom: 2 },
    rules: { '1': 5, '7': 1 },
    edges: [
      { source: 'mibee-nvr', rule_id: 1, count: 5 },
      { source: 'zabbix', rule_id: 7, count: 1 },
    ],
  };

  it('seeds source nodes from ingest tokens, marking configured vs observed-only', () => {
    const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS, tokens: TOKENS, stats: STATS });
    const nvr = f.sources.find((s) => s.label === 'mibee-nvr');
    expect(nvr.configured).toBe(true);
    expect(nvr.tokenCount).toBe(2);
    expect(nvr.count).toBe(5);
    const custom = f.sources.find((s) => s.label === 'custom');
    expect(custom.configured).toBe(true);
    expect(custom.tokenCount).toBe(1);
    expect(custom.count).toBe(2);
    const zbx = f.sources.find((s) => s.label === 'zabbix');
    expect(zbx.configured).toBe(false);
    expect(zbx.count).toBe(1);
    // configured sources come first, plus observed-only zabbix
    expect(f.sources.map((s) => s.label)).toEqual(['mibee-nvr', 'custom', 'zabbix']);
  });

  it('uses full-retained DB stats instead of truncating to the notifications window', () => {
    const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: [], tokens: TOKENS, stats: STATS });
    expect(f.sources.find((s) => s.label === 'mibee-nvr').count).toBe(5);
    expect(f.rules.find((r) => r.id === 'rule:1').count).toBe(5);
    expect(f.rules.find((r) => r.id === 'rule:7').ghost).toBe(true);
    expect(f.rules.find((r) => r.id === 'rule:7').count).toBe(1);
    expect(f.s2r).toContainEqual({ from: 'src:mibee-nvr', to: 'rule:1', count: 5 });
    expect(f.channels.find((c) => c.id === 'ch:scout').count).toBe(5);
  });

  it('marks rule-selector-only sources as selected without inventing traffic', () => {
    const f = buildFlow({ rules: RULES, channels: CHANNELS, notifications: [], tokens: [] });
    const sel = f.sources.find((s) => s.label === 'mibee-nvr');
    expect(sel.sel).toBe(true);
    expect(sel.configured).toBe(false);
    expect(sel.count).toBe(0);
  });

  it('keeps the full configured source tier on both scoped pages so counts never diverge', () => {
    const base = buildFlow({ rules: RULES, channels: CHANNELS, notifications: NOTIFS, tokens: TOKENS, stats: STATS });
    const vr = scopeFlow(base, 'rules');
    const vc = scopeFlow(base, 'channels');
    expect(vr.sources.map((s) => s.id)).toEqual(base.sources.map((s) => s.id));
    expect(vc.sources.map((s) => s.id)).toEqual(base.sources.map((s) => s.id));
    expect(vr.sources.filter((s) => s.configured).length).toBe(2);
    expect(vc.sources.filter((s) => s.configured).length).toBe(2);
  });
});
describe('buildRails (#125)', () => {
  it('always exposes the five L0 gate nodes with live counts', () => {
    const r = buildRails({ gateCounts: { dedup: 3, silence: 1 } });
    expect(r.gates.map((g) => g.gate)).toEqual(GATE_LIST);
    expect(r.gates.find((g) => g.id === gateId('dedup')).count).toBe(3);
    expect(r.gates.find((g) => g.id === gateId('silence')).count).toBe(1);
    expect(r.gates.find((g) => g.id === gateId('cooldown')).count).toBe(0);
  });
  it('adds fan-out nodes only for configured paths and counts real rows', () => {
    expect(buildRails({}).fanout.map((n) => n.id)).toEqual([extraId('escalation')]);
    const r = buildRails({
      subscriptions: [{ ID: 1 }, { ID: 2 }],
      federationSites: [{ Name: 'site-a' }],
      mesh: { enabled: true, members: ['a', 'b'] },
    });
    expect(r.fanout.map((n) => n.extra)).toEqual(['escalation', 'subscriptions', 'federation', 'mesh']);
    expect(r.fanout.find((n) => n.extra === 'subscriptions').count).toBe(2);
    expect(r.fanout.find((n) => n.extra === 'mesh').count).toBe(2);
    expect(railNodeIds(r)).toContain(gateId('cooldown'));
  });
  it('tierOf maps rail ids so collapse/remap never folds them into a column', () => {
    expect(tierOf(gateId('dedup'))).toBe('gates');
    expect(tierOf(extraId('federation'))).toBe('extra');
    expect(remapId(gateId('dedup'), { channels: true })).toBe(gateId('dedup'));
  });
});
