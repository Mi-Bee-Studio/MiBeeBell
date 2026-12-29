// Per-page 3D scene geometry: the flow panel renders three distinct
// worlds from the same layout data, so each page's 3D view has its own
// character and reading:
//
//   pipeline    — the classic three-tier glass flow (notification center)
//   switchyard  — rule tracks stacked by priority (rules page): you read
//                 evaluation order top-down, spot dead rules and escalations
//   towers      — channels as ground-standing columns sized by traffic and
//                 split by delivery outcome (channels page): load, success
//                 rate and health at a glance
//
// Pure math, no three.js — unit-tested in flowScene.test.js. All output
// is world-space: nodes {x,y,z,w,h,…} with bezier control points
// {p0,c1,c2,p3} per edge. S scales SVG-layout units to world units
// (same 0.05 the pipeline scene always used).

const S = 0.05;
const PIPE_Z = { sources: 5.5, rules: 0, channels: -5.5, ai: 2.75 };

export function sceneFor(scope) {
  if (scope === 'rules') return 'switchyard';
  if (scope === 'channels') return 'towers';
  return 'pipeline';
}

// ── shared helpers ────────────────────────────────────────────────
// left→right cubic bezier between two world points, horizontal ease.
function hEdge(a, b) {
  const p0 = [a.x, a.y, a.z];
  const p3 = [b.x, b.y, b.z];
  const dx = (p3[0] - p0[0]) * 0.45;
  return { p0, c1: [p0[0] + dx, p0[1], p0[2]], c2: [p3[0] - dx, p3[1], p3[2]], p3 };
}

// escalation variant: control points lift `lift` above the endpoints so
// the dashed upgrade path visibly arcs over the normal flow.
function escEdge(a, b, lift = 1.6) {
  const e = hEdge(a, b);
  const top = Math.max(e.p0[1], e.p3[1]) + lift;
  e.c1 = [e.c1[0], top, e.p0[2]];
  e.c2 = [e.c2[0], top, e.p3[2]];
  return e;
}

function linkEdges(layout, pos, mkEdge) {
  const out = [];
  for (const e of layout.edges ?? []) {
    const a = pos.get(e.from);
    const b = pos.get(e.to);
    if (!a || !b) continue;
    out.push({ ...e, id: `${e.from}→${e.to}`, ...mkEdge(a, b, e) });
  }
  return out;
}

// ── pipeline (notification center) ────────────────────────────────
// The original scene: SVG layout scaled into three Z-depth tiers.
export function pipelineScene(layout) {
  const hw = (layout.height ?? 300) * S;
  const pos = new Map();
  const nodes = (layout.nodes ?? []).map((n) => {
    const w = {
      ...n,
      x: (n.x - layout.width / 2) * S,
      y: -(n.y - layout.height / 2) * S,
      z: PIPE_Z[n.tier] ?? 0,
      w: n.w * S,
      h: n.h * S,
    };
    pos.set(n.id, w);
    return w;
  });
  const edges = linkEdges(layout, pos, (a, b) => hEdge(
    { x: a.x + a.w / 2, y: a.y, z: a.z },
    { x: b.x - b.w / 2, y: b.y, z: b.z },
  ));
  // the AI triage node's dashed annotation link (SVG-space points from
  // withAINode) joins the edge list as a dashed (esc) curve so the 3D
  // renderer draws it with the same material as escalation paths.
  if (layout.aiLinkPts) {
    const p = (x, y, z) => ({ x: (x - layout.width / 2) * S, y: -(y - layout.height / 2) * S, z });
    const a = p(layout.aiLinkPts.x1, layout.aiLinkPts.y1, PIPE_Z.ai);
    const b = p(layout.aiLinkPts.x2, layout.aiLinkPts.y2, 0);
    edges.push({ id: 'ai:pipeline→__rules', esc: true, ai: true, ...hEdge(a, b) });
  }
  return { kind: 'pipeline', nodes, edges, ground: -hw / 2 - 2.6, hw, ww: (layout.width ?? 1000) * S };
}

// ── switchyard (rules page) ───────────────────────────────────────
// Rules become long horizontal tracks stacked top-down by priority
// (ascending — the lowest number matches first). Sources sit left of
// the yard, channels right; escalation edges arc above the tracks.
export function switchyardScene(layout) {
  const rules = (layout.nodes ?? []).filter((n) => n.tier === 'rules')
    .sort((a, b) => (a.priority ?? 100) - (b.priority ?? 100)
      || String(a.id).localeCompare(String(b.id)));
  const others = (layout.nodes ?? []).filter((n) => n.tier !== 'rules');

  const TRACK_W = 15;
  const TRACK_H = 2.2;
  const ROW_GAP = 1.5;
  const pos = new Map();
  const nodes = [];

  let y = ((rules.length - 1) * (TRACK_H + ROW_GAP)) / 2;
  for (const r of rules) {
    const w = {
      ...r, x: 0, y, z: 0,
      w: TRACK_W, h: TRACK_H, track: true,
      dead: r.count === 0 && r.enabled !== false,
    };
    y -= TRACK_H + ROW_GAP;
    pos.set(r.id, w);
    nodes.push(w);
  }

  const side = (list, x, z) => {
    const step = 2.6;
    let sy = ((list.length - 1) * step) / 2;
    for (const n of list) {
      const w = { ...n, x, y: sy, z, w: 5.4, h: 1.9 };
      sy -= step;
      pos.set(n.id, w);
      nodes.push(w);
    }
  };
  side(others.filter((n) => n.tier === 'sources'), -TRACK_W / 2 - 7, 3.2);
  side(others.filter((n) => n.tier === 'channels'), TRACK_W / 2 + 7, -3.2);
  // any stray node (folded aggregates land here) parks below the yard
  side(others.filter((n) => n.tier !== 'sources' && n.tier !== 'channels'), 0, -6);

  const edges = linkEdges(layout, pos, (a, b, e) => {
    const p0 = { x: a.x + a.w / 2, y: a.y, z: a.z };
    const p3 = { x: b.x - b.w / 2, y: b.y, z: b.z };
    return e.esc ? escEdge(p0, p3) : hEdge(p0, p3);
  });

  const yardH = Math.max(rules.length, 1) * (TRACK_H + ROW_GAP);
  return { kind: 'switchyard', nodes, edges, ground: -yardH / 2 - 3, hw: yardH };
}

// ── towers (channels page) ────────────────────────────────────────
// Each channel stands on the ground as a column: height = traffic share
// (a silent channel keeps a stub), the body splits into sent / failed /
// skipped segments from the delivery stats, and the cap carries the
// health colour (ok / bad / muted). Rules fan in behind the row.
export function towerScene(layout, stats = {}) {
  const chans = (layout.nodes ?? []).filter((n) => n.tier === 'channels');
  const rules = (layout.nodes ?? []).filter((n) => n.tier === 'rules');
  const rest = (layout.nodes ?? []).filter(
    (n) => n.tier !== 'channels' && n.tier !== 'rules',
  );

  const maxCount = Math.max(1, ...chans.map((c) => c.count ?? 0));
  const STEP = 7;
  const pos = new Map();
  const nodes = [];

  let cx = ((chans.length - 1) * STEP) / 2;
  for (const c of chans) {
    const height = 1 + 9 * ((c.count ?? 0) / maxCount);
    const st = stats[c.label];
    const total = st ? st.sent + st.failed + st.skipped : 0;
    const segments = st && total > 0
      ? [['sent', st.sent], ['failed', st.failed], ['skipped', st.skipped]]
        .filter(([, v]) => v > 0)
        .map(([status, v]) => ({ status, frac: v / total }))
      : [];
    const cap = !c.health ? 'muted' : c.health === 'ok' ? 'ok' : 'bad';
    const w = {
      ...c, x: cx, y: height / 2, z: 0,
      w: 2.4, h: height, height, segments, cap, tower: true,
    };
    cx += STEP;
    pos.set(c.id, w);
    nodes.push(w);
  }

  // rules fan in behind the tower row, elevated so their edges arc in
  const row = (list, x0, z, y, step, w, h) => {
    let x = ((list.length - 1) * step) / 2 + x0;
    for (const n of list) {
      const wn = { ...n, x, y, z, w, h };
      x -= step;
      pos.set(n.id, wn);
      nodes.push(wn);
    }
  };
  row(rules, 0, -6, 3.5, 6, 4.6, 1.6);
  row(rest, 0, 6, 3.5, 6, 5.4, 1.9);

  const edges = linkEdges(layout, pos, (a, b) => hEdge(
    { x: a.x + a.w / 2, y: a.y, z: a.z },
    { x: b.x - b.w / 2, y: b.y, z: b.z },
  ));
  const hw = Math.max(12, chans.length * STEP);
  return { kind: 'towers', nodes, edges, ground: 0, hw };
}

// attachRails adds the full-chain gate and fan-out rail nodes (#125) to a
// 3D scene as static nodes above/below the main graph. They have no edges
// (drops/side-paths are not routing wires), but are pick targets with the
// same tooltip + click semantics as every other node.
export function attachRails(scene, rails) {
  if (!scene || !rails) return scene;
  const nodes = [...scene.nodes];
  const span = Math.max(18, (scene.ww ?? 50) * 0.85);
  const place = (list, y, z) => {
    const n = list?.length ?? 0;
    list?.forEach((item, i) => {
      const x = n === 1 ? 0 : ((i / (n - 1)) - 0.5) * span;
      nodes.push({ ...item, x, y, z, w: 5.2, h: 1.55 });
    });
  };
  place(rails.gates, (scene.hw ?? 12) + 2.2, 0);
  place(rails.fanout, -((scene.hw ?? 12) - 2.2), 0);
  return { ...scene, nodes };
}
