import { describe, it, expect } from 'vitest';
import { pipelineScene, switchyardScene, towerScene, sceneFor, attachRails } from './flowScene.js';

// Minimal layout stubs shaped like layoutFlow() output (world-space
// scene functions consume node/edge records, not SVG paths).
const node = (over) => ({ id: 'x', tier: 'rules', label: 'x', count: 0, w: 4, h: 1, ...over });
const edge = (over) => ({ id: 'a→b', from: 'a', to: 'b', count: 1, esc: false, ...over });

describe('sceneFor', () => {
  it('maps scope → scene name', () => {
    expect(sceneFor('full')).toBe('pipeline');
    expect(sceneFor('rules')).toBe('switchyard');
    expect(sceneFor('channels')).toBe('towers');
    expect(sceneFor(undefined)).toBe('pipeline');
    expect(sceneFor('bogus')).toBe('pipeline');
  });
});

describe('pipelineScene', () => {
  const nodes = [
    node({ id: 'src:a', tier: 'sources', x: 100, y: 50, w: 196, h: 40 }),
    node({ id: 'rule:1', tier: 'rules', x: 500, y: 50, w: 196, h: 40 }),
    node({ id: 'ch:c', tier: 'channels', x: 900, y: 50, w: 196, h: 40 }),
  ];
  const layout = { width: 1000, height: 300, nodes, edges: [edge({ from: 'src:a', to: 'rule:1' })] };
  const s = pipelineScene(layout);

  it('keeps the three Z-depth tiers (sources front, channels back)', () => {
    const z = Object.fromEntries(s.nodes.map((n) => [n.id, n.z]));
    expect(z['src:a']).toBeGreaterThan(z['rule:1']);
    expect(z['rule:1']).toBeGreaterThan(z['ch:c']);
  });

  it('centers the graph on the origin', () => {
    const src = s.nodes.find((n) => n.id === 'src:a');
    expect(src.x).toBeCloseTo((100 - 500) * 0.05);
    expect(src.y).toBeCloseTo(-(50 - 150) * 0.05);
  });

  it('emits bezier control points for every edge with both ends present', () => {
    expect(s.edges).toHaveLength(1);
    const e = s.edges[0];
    expect(e.p0[0]).toBeLessThan(e.p3[0], 'left → right flow');
    expect(e.c1).toBeDefined();
    expect(e.c2).toBeDefined();
  });

  it('drops edges whose endpoints are missing', () => {
    const s2 = pipelineScene({ width: 1000, height: 300, nodes: [nodes[0]], edges: [edge({ from: 'src:a', to: 'rule:1' })] });
    expect(s2.edges).toHaveLength(0);
  });
});

describe('switchyardScene', () => {
  const rules = [
    node({ id: 'rule:1', tier: 'rules', label: 'catch-all', priority: 200, count: 9 }),
    node({ id: 'rule:2', tier: 'rules', label: 'first', priority: 10, count: 5 }),
    node({ id: 'rule:3', tier: 'rules', label: 'dead', priority: 100, count: 0, enabled: true }),
    node({ id: 'rule:4', tier: 'rules', label: 'off', priority: 100, count: 2, enabled: false }),
  ];
  const layout = {
    width: 1000, height: 400,
    nodes: [
      node({ id: 'src:a', tier: 'sources', label: 'nvr', count: 14 }),
      ...rules,
      node({ id: 'ch:c', tier: 'channels', label: 'ops', count: 16 }),
    ],
    edges: [
      edge({ from: 'src:a', to: 'rule:2', count: 5 }),
      edge({ from: 'rule:2', to: 'ch:c', count: 5 }),
      edge({ from: 'rule:1', to: 'ch:c', count: 9, esc: true }),
    ],
  };
  const s = switchyardScene(layout);

  it('stacks rule tracks by priority ascending (top = matched first)', () => {
    const tracks = s.nodes.filter((n) => n.tier === 'rules');
    const ys = tracks.map((t) => t.y);
    const byPriority = [...tracks].sort((a, b) => a.priority - b.priority);
    expect(tracks.map((t) => t.id)).toEqual(byPriority.map((t) => t.id));
    // top of the screen = largest world y; strictly decreasing rows
    for (let i = 1; i < ys.length; i++) expect(ys[i]).toBeLessThan(ys[i - 1]);
  });

  it('gives each rule a long horizontal track (w > 3h)', () => {
    const t = s.nodes.find((n) => n.id === 'rule:2');
    expect(t.w).toBeGreaterThan(t.h * 3);
    expect(t.track).toBe(true);
  });

  it('marks dead rules (no hits) and disabled rules for the renderer', () => {
    expect(s.nodes.find((n) => n.id === 'rule:3')).toMatchObject({ dead: true });
    expect(s.nodes.find((n) => n.id === 'rule:4')).toMatchObject({ dead: false, enabled: false });
    expect(s.nodes.find((n) => n.id === 'rule:2')).toMatchObject({ dead: false });
  });

  it('puts sources on the left and channels on the right of the tracks', () => {
    const trackX = s.nodes.find((n) => n.id === 'rule:2').x;
    expect(s.nodes.find((n) => n.id === 'src:a').x).toBeLessThan(trackX);
    expect(s.nodes.find((n) => n.id === 'ch:c').x).toBeGreaterThan(trackX);
  });

  it('routes plain edges track-ward and lifts escalation edges above', () => {
    const plain = s.edges.find((e) => e.from === 'rule:2' && e.to === 'ch:c');
    const esc = s.edges.find((e) => e.from === 'rule:1' && e.to === 'ch:c');
    expect(plain.esc).toBe(false);
    expect(esc.esc).toBe(true);
    // escalation arcs visibly above its endpoints
    expect(Math.max(esc.c1[1], esc.c2[1])).toBeGreaterThan(Math.max(esc.p0[1], esc.p3[1]) + 0.5);
    // plain edge does not arc above
    expect(Math.max(plain.c1[1], plain.c2[1])).toBeLessThanOrEqual(Math.max(plain.p0[1], plain.p3[1]) + 0.01);
  });
});

describe('towerScene', () => {
  const layout = {
    width: 1000, height: 300,
    nodes: [
      node({ id: 'rule:1', tier: 'rules', label: 'r1', count: 8 }),
      node({ id: 'ch:a', tier: 'channels', label: 'ops', count: 10, health: 'ok' }),
      node({ id: 'ch:b', tier: 'channels', label: 'bark', count: 5, health: 'degraded' }),
      node({ id: 'ch:c', tier: 'channels', label: 'idle', count: 0, health: '' }),
    ],
    edges: [edge({ from: 'rule:1', to: 'ch:a', count: 10 })],
  };
  const stats = { ops: { sent: 8, failed: 2, skipped: 0 }, bark: { sent: 0, failed: 0, skipped: 5 } };
  const s = towerScene(layout, stats);

  it('stands channel towers on the ground with height from traffic', () => {
    const a = s.nodes.find((n) => n.id === 'ch:a');
    const b = s.nodes.find((n) => n.id === 'ch:b');
    const c = s.nodes.find((n) => n.id === 'ch:c');
    expect(a.tower).toBe(true);
    expect(a.y - a.height / 2).toBeCloseTo(0, 1, 'base sits on y=0');
    expect(a.height).toBeGreaterThan(b.height);
    expect(b.height).toBeGreaterThan(c.height);
    expect(c.height).toBeGreaterThan(0, 'even a silent channel keeps a stub');
  });

  it('segments the tower body by delivery outcome', () => {
    const a = s.nodes.find((n) => n.id === 'ch:a');
    expect(a.segments).toEqual([
      { status: 'sent', frac: 0.8 },
      { status: 'failed', frac: 0.2 },
    ]);
    const b = s.nodes.find((n) => n.id === 'ch:b');
    expect(b.segments).toEqual([{ status: 'skipped', frac: 1 }]);
    const c = s.nodes.find((n) => n.id === 'ch:c');
    expect(c.segments).toEqual([]);
  });

  it('caps each tower with its health colour', () => {
    expect(s.nodes.find((n) => n.id === 'ch:a').cap).toBe('ok');
    expect(s.nodes.find((n) => n.id === 'ch:b')).toMatchObject({ cap: 'bad' });
    expect(s.nodes.find((n) => n.id === 'ch:c').cap).toBe('muted');
  });

  it('fans rules in behind the towers', () => {
    const r = s.nodes.find((n) => n.id === 'rule:1');
    const a = s.nodes.find((n) => n.id === 'ch:a');
    expect(r.z).toBeLessThan(a.z, 'rules recede behind the tower row');
    const e = s.edges.find((x) => x.from === 'rule:1' && x.to === 'ch:a');
    expect(e.p3[2]).toBeCloseTo(a.z);
  });
});

describe('attachRails (#125)', () => {
  it('adds gate and fan-out nodes above/below without touching edges', () => {
    const layout = { width: 1000, height: 300, nodes: [node({ id: 'rule:1', tier: 'rules', x: 500, y: 50, w: 196, h: 40 })], edges: [] };
    const base = pipelineScene(layout);
    const out = attachRails(base, {
      gates: [{ id: 'gate:dedup', label: 'dedup', tier: 'gates', count: 2 }],
      fanout: [{ id: 'x:subscriptions', label: 'subscriptions', tier: 'extra', count: 1 }],
    });
    expect(out.edges).toBe(base.edges);
    expect(out.nodes.find((n) => n.id === 'gate:dedup').y).toBeGreaterThan(0);
    expect(out.nodes.find((n) => n.id === 'x:subscriptions').y).toBeLessThan(0);
  });
  it('is a no-op without rails', () => {
    const layout = { width: 1000, height: 300, nodes: [], edges: [] };
    const base = pipelineScene(layout);
    expect(attachRails(base, null)).toBe(base);
  });
});
