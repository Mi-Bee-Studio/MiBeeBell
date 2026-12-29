<script>
  // three.js renderer for the flow panel — three worlds from one model
  // (geometry computed in lib/flowScene, pure and unit-tested):
  //
  //   pipeline    three translucent tiers at their own depth with the
  //               live pulse bus riding the curves (notification center)
  //   switchyard  rule tracks stacked top-down by priority, P-chips on
  //               the left, dead rules dashed (rules page)
  //   towers      channels standing on the ground, body split by
  //               sent/failed/skipped, cap = health (channels page)
  //
  // Unlit materials only — no lights, no shadows — which keeps a
  // Raspberry-class browser happy and matches the 2D flat style.
  // Interaction mirrors 2D: raycast picking makes hovering a node
  // highlight it with a tooltip, and a click (not a drag) toggles the
  // same focus state the parent renders dimmed. This file is a lazy
  // chunk; nothing here loads until the user picks 3D.
  import { onMount, onDestroy } from 'svelte';
  import * as THREE from 'three';
  import { OrbitControls } from 'three/addons/controls/OrbitControls.js';
  import { t } from '../lib/i18n.js';
  import { pulseColor } from '../lib/flowModel.js';
  import { nodeTipParts, isDragGesture } from '../lib/flowView.js';

  let { scene, keep = null, bus, lang = 'zh-CN', tierLabel = (x) => x, subject = null, focusId = null, onpick, onfail } = $props();

  const HEX = { info: 0x5a9cf5, accent: 0xfb923c, ok: 0x3fb68b, bad: 0xe5656f, warn: 0xf59e0b, extra: 0x38bdf8, muted: 0x7d828f, ai: 0xa78bfa, border: 0x333851, grid: 0x262a38, grid2: 0x181b25 };
  const CSS = { info: '#5a9cf5', accent: '#fb923c', ok: '#3fb68b', bad: '#e5656f', warn: '#f59e0b', extra: '#38bdf8', muted: '#7d828f', ai: '#a78bfa', text: '#e9e7e2', text2: '#b4b8c4', card: 'rgba(25,28,38,0.94)' };
  const tierColor = { sources: 'info', rules: 'accent', gates: 'warn', channels: 'ok', extra: 'extra', ai: 'ai' };
  const SEG_CSS = { sent: CSS.ok, failed: CSS.bad, skipped: CSS.muted };
  const SEG_HEX = { sent: HEX.ok, failed: HEX.bad, skipped: HEX.muted };

  let host, tipEl;
  let renderer, stage, camera, controls;
  let graph = null;            // THREE.Group holding nodes + edges (rebuilt on scene change)
  let nodes = new Map();       // id → { group, wire, dim, soft, baseWireColor }
  let edges = new Map();       // id → { curve, mesh }
  let byId = new Map();        // id → world node (tooltip lookup)
  let picks = [];              // raycast targets (all node meshes)
  const particles = [];        // { mesh, curve, t0, dur, toId, tone }
  let ro, idleTimer, driftTimer = 0, offBus, running = false, ready = false;
  let raycaster, pointer;      // picking
  let hoverId = null, downAt = null;

  // ── texture helpers ─────────────────────────────────────────────
  function roundRect(g, x, y, w, h, r) {
    g.beginPath();
    g.moveTo(x + r, y); g.lineTo(x + w - r, y); g.quadraticCurveTo(x + w, y, x + w, y + r);
    g.lineTo(x + w, y + h - r); g.quadraticCurveTo(x + w, y + h, x + w - r, y + h);
    g.lineTo(x + r, y + h); g.quadraticCurveTo(x, y + h, x, y + h - r);
    g.lineTo(x, y + r); g.quadraticCurveTo(x, y, x + r, y); g.closePath();
  }

  function nodeTone(n) {
    if (n.ghost) return CSS.muted;
    if (n.track && (n.dead || n.enabled === false)) return CSS.muted;
    return CSS[tierColor[n.tier]] ?? CSS.text2;
  }

  // Card texture for pipeline nodes and switchyard tracks alike.
  // Tracks add a "P<n>" priority chip on the left and go dashed when
  // dead (enabled but never matched).
  function cardTexture(n, dim) {
    const W = 512, H = Math.max(64, Math.round(512 * n.h / n.w));
    const c = document.createElement('canvas');
    c.width = W; c.height = H;
    const g = c.getContext('2d');
    const tone = nodeTone(n);
    const alpha = dim ? 0.35 : n.dead ? 0.62 : n.enabled === false || n.ghost ? 0.6 : 1;
    g.globalAlpha = alpha;
    roundRect(g, 0, 0, W, H, Math.min(18, H / 4));
    g.fillStyle = CSS.card; g.fill();
    g.lineWidth = 4; g.strokeStyle = tone;
    g.setLineDash(n.dead ? [16, 11] : []);
    g.stroke();
    g.setLineDash([]);
    g.fillStyle = tone; g.fillRect(0, 8, 9, H - 16);

    // priority chip (switchyard tracks)
    let labelX = 34;
    if (n.track) {
      const chip = `P${n.priority ?? 100}`;
      g.font = `700 ${Math.round(H * 0.42)}px ui-monospace, "Cascadia Code", Consolas, monospace`;
      const cw = g.measureText(chip).width + 22;
      g.fillStyle = tone;
      roundRect(g, 22, H / 2 - H * 0.3, cw, H * 0.6, 8);
      g.fill();
      g.fillStyle = CSS.card;
      g.textBaseline = 'middle';
      g.fillText(chip, 33, H / 2 + 2);
      labelX = 22 + cw + 14;
    }

    if (n.agg) {
      g.setLineDash([10, 8]); g.lineWidth = 3; g.strokeStyle = tone;
      g.strokeRect(14, 12, W - 28, H - 24); g.setLineDash([]);
    }
    const label0 = n.agg ? `${tierLabel(n.tier)} ×${n.agg}` : n.label;
    g.fillStyle = CSS.text;
    g.font = `600 ${Math.round(H * 0.36)}px ui-monospace, "Cascadia Code", Consolas, "PingFang SC", "Microsoft YaHei", monospace`;
    g.textBaseline = 'middle';
    // keep the label clear of the right-aligned count badge: measure and
    // truncate on the actual canvas instead of a fixed char budget
    const maxW = W - labelX - 76;
    let label = String(label0);
    while (label.length > 1 && g.measureText(label).width > maxW) label = label.slice(0, -1);
    if (label !== String(label0)) label = `${label.slice(0, -1)}…`;
    g.fillText(label, labelX, H / 2 + 2);
    g.textAlign = 'right';
    g.fillStyle = tone;
    g.fillText(String(n.count), W - 28, H / 2 + 2);
    if (n.kind === 'channel' && !n.agg && !n.ghost) {
      const hw = g.measureText(String(n.count)).width;
      g.beginPath(); g.arc(W - 48 - hw, H / 2, Math.min(8, H * 0.18), 0, Math.PI * 2);
      g.fillStyle = n.health === 'ok' ? CSS.ok : n.health ? CSS.bad : CSS.muted; g.fill();
    }
    const tex = new THREE.CanvasTexture(c);
    tex.colorSpace = THREE.SRGBColorSpace;
    tex.anisotropy = renderer?.capabilities?.getMaxAnisotropy?.() ?? 1;
    return tex;
  }

  // Label plate floating above a tower: name + count, capped in health colour.
  function towerLabelTexture(n, dim) {
    const W = 512, H = 144;
    const c = document.createElement('canvas');
    c.width = W; c.height = H;
    const g = c.getContext('2d');
    const tone = CSS[n.cap] ?? CSS.muted;
    g.globalAlpha = dim ? 0.35 : 1;
    roundRect(g, 0, 0, W, H, 16);
    g.fillStyle = CSS.card; g.fill();
    g.lineWidth = 4; g.strokeStyle = tone; g.stroke();
    g.fillStyle = tone; g.fillRect(0, 10, 9, H - 20);
    g.fillStyle = tone;
    g.beginPath(); g.arc(34, H / 2, 9, 0, Math.PI * 2); g.fill();
    g.fillStyle = CSS.text;
    g.font = '700 64px ui-monospace, "Cascadia Code", Consolas, "PingFang SC", "Microsoft YaHei", monospace';
    g.textBaseline = 'middle';
    const maxW = W - 70 - 110;
    let label = String(n.label ?? '');
    while (label.length > 1 && g.measureText(label).width > maxW) label = label.slice(0, -1);
    if (label !== String(n.label ?? '')) label = `${label.slice(0, -1)}…`;
    g.fillText(label, 56, H / 2 + 2);
    g.textAlign = 'right';
    g.fillStyle = tone;
    g.fillText(String(n.count), W - 28, H / 2 + 2);
    const tex = new THREE.CanvasTexture(c);
    tex.colorSpace = THREE.SRGBColorSpace;
    tex.anisotropy = renderer?.capabilities?.getMaxAnisotropy?.() ?? 1;
    return tex;
  }

  function disposeGroup(grp) {
    grp?.traverse((o) => {
      o.geometry?.dispose?.();
      const mats = Array.isArray(o.material) ? o.material : o.material ? [o.material] : [];
      for (const m of mats) { m.map?.dispose?.(); m.dispose?.(); }
    });
  }

  function clearParticles() {
    for (const p of particles) { graph?.remove(p.mesh); p.mesh.geometry.dispose(); p.mesh.material.dispose(); }
    particles.length = 0;
  }

  // ── node builders ───────────────────────────────────────────────
  // Plain card (pipeline) / long track (switchyard): textured plane +
  // wire box, both raycast targets.
  function buildCard(n, dim, soft) {
    const grp = new THREE.Group();
    grp.position.set(n.x, n.y, n.z);
    const card = new THREE.Mesh(
      new THREE.PlaneGeometry(n.w, n.h),
      new THREE.MeshBasicMaterial({ map: cardTexture(n, dim), transparent: true, opacity: soft ? 0.7 : 1, side: THREE.DoubleSide }),
    );
    card.userData.id = n.id;
    grp.add(card);
    picks.push(card);
    if (n.track) {
      // wider bed behind the track so the yard reads as rail lines
      const bed = new THREE.Mesh(
        new THREE.PlaneGeometry(n.w * 1.03, n.h * 1.75),
        new THREE.MeshBasicMaterial({ color: HEX[n.dead || n.enabled === false ? 'muted' : tierColor[n.tier] ?? 'accent'], transparent: true, opacity: dim ? 0.04 : 0.1, side: THREE.DoubleSide, depthWrite: false }),
      );
      bed.position.z = -0.22;
      grp.add(bed);
    }
    const baseWireColor = HEX[n.ghost || (n.track && (n.dead || n.enabled === false)) ? 'muted' : tierColor[n.tier] ?? 'muted'];
    const wireMat = n.dead
      ? new THREE.LineDashedMaterial({ color: baseWireColor, dashSize: 0.5, gapSize: 0.35, transparent: true, opacity: dim ? 0.12 : 0.5 })
      : new THREE.LineBasicMaterial({ color: baseWireColor, transparent: true, opacity: dim ? 0.12 : soft ? 0.25 : 0.55 });
    const wire = new THREE.LineSegments(
      new THREE.EdgesGeometry(new THREE.BoxGeometry(n.w, n.h, 0.6)),
      wireMat,
    );
    if (n.dead) wire.computeLineDistances();
    wire.position.z = -0.3;
    grp.add(wire);
    return { group: grp, wire, baseWireColor, dim, soft };
  }

  // Ground-standing column: stacked outcome segments + health cap +
  // floating label plate. The whole column is a pick target.
  function buildTower(n, dim, soft) {
    const grp = new THREE.Group();
    grp.position.set(n.x, 0, n.z);
    const bodyOp = dim ? 0.22 : soft ? 0.55 : 0.92;
    let y = 0;
    if (n.segments.length) {
      for (const s of n.segments) {
        const hSeg = Math.max(0.08, s.frac * n.height);
        const m = new THREE.Mesh(
          new THREE.BoxGeometry(n.w, Math.max(0.05, hSeg - 0.06), n.w),
          new THREE.MeshBasicMaterial({ color: SEG_HEX[s.status] ?? HEX.muted, transparent: true, opacity: bodyOp }),
        );
        m.position.y = y + hSeg / 2;
        m.userData.id = n.id;
        grp.add(m); picks.push(m);
        y += hSeg;
      }
    } else {
      const m = new THREE.Mesh(
        new THREE.BoxGeometry(n.w, n.height, n.w),
        new THREE.MeshBasicMaterial({ color: HEX.muted, transparent: true, opacity: dim ? 0.18 : soft ? 0.45 : 0.5 }),
      );
      m.position.y = n.height / 2;
      m.userData.id = n.id;
      grp.add(m); picks.push(m);
    }
    // cap = health colour
    const capTone = HEX[n.cap] ?? HEX.muted;
    const cap = new THREE.Mesh(
      new THREE.BoxGeometry(n.w + 0.7, 0.5, n.w + 0.7),
      new THREE.MeshBasicMaterial({ color: capTone, transparent: true, opacity: dim ? 0.3 : 1 }),
    );
    cap.position.y = n.height + 0.25;
    cap.userData.id = n.id;
    grp.add(cap); picks.push(cap);
    // label plate above the cap
    const label = new THREE.Mesh(
      new THREE.PlaneGeometry(6.6, 1.86),
      new THREE.MeshBasicMaterial({ map: towerLabelTexture(n, dim), transparent: true, opacity: soft ? 0.7 : 1, side: THREE.DoubleSide }),
    );
    label.position.set(0, n.height + 2.2, 0);
    label.userData.id = n.id;
    grp.add(label); picks.push(label);
    // wire box around the column for hover / flash feedback
    const wire = new THREE.LineSegments(
      new THREE.EdgesGeometry(new THREE.BoxGeometry(n.w + 0.18, n.height, n.w + 0.18)),
      new THREE.LineBasicMaterial({ color: capTone, transparent: true, opacity: dim ? 0.12 : soft ? 0.25 : 0.55 }),
    );
    wire.position.y = n.height / 2;
    grp.add(wire);
    return { group: grp, wire, baseWireColor: capTone, dim, soft, tower: true };
  }

  // ── scene build ─────────────────────────────────────────────────
  function build() {
    if (!stage || !scene) return;
    if (graph) { clearParticles(); stage.remove(graph); disposeGroup(graph); }
    graph = new THREE.Group();
    nodes = new Map(); edges = new Map(); picks = [];
    byId = new Map(scene.nodes.map((n) => [n.id, n]));

    // floor grid
    const grid = new THREE.GridHelper(Math.max(scene.hw, 30) + 24, 28, HEX.grid, HEX.grid2);
    grid.position.y = scene.ground;
    graph.add(grid);

    // tier panes — the "layers" cue (pipeline world only)
    if (scene.kind === 'pipeline') {
      for (const tier of ['sources', 'rules', 'channels']) {
        const col = scene.nodes.find((n) => n.tier === tier);
        if (!col) continue;
        const pane = new THREE.Mesh(
          new THREE.PlaneGeometry(col.w * 1.35, scene.hw + 3.2),
          new THREE.MeshBasicMaterial({ color: HEX[tierColor[tier]], transparent: true, opacity: 0.045, side: THREE.DoubleSide, depthWrite: false }),
        );
        pane.position.set(col.x, 0, col.z - 0.35);
        graph.add(pane);
        const frame = new THREE.LineSegments(new THREE.EdgesGeometry(pane.geometry), new THREE.LineBasicMaterial({ color: HEX[tierColor[tier]], transparent: true, opacity: 0.22 }));
        frame.position.copy(pane.position);
        graph.add(frame);
      }
    }

    // nodes — non-subject tiers on a scoped page render softened
    for (const n of scene.nodes) {
      const dim = !!keep && !keep.has(n.id);
      const soft = !!subject && n.tier !== subject;
      const rec = n.tower ? buildTower(n, dim, soft) : buildCard(n, dim, soft);
      graph.add(rec.group);
      nodes.set(n.id, { ...rec, base: n });
    }

    // edges (control points come from the scene geometry)
    for (const e of scene.edges) {
      const p0 = new THREE.Vector3(...e.p0);
      const c1 = new THREE.Vector3(...e.c1);
      const c2 = new THREE.Vector3(...e.c2);
      const p3 = new THREE.Vector3(...e.p3);
      const curve = new THREE.CubicBezierCurve3(p0, c1, c2, p3);
      const dim = !!keep && !(keep.has(e.from) && keep.has(e.to));
      const fromTier = byId.get(e.from)?.tier ?? 'rules';
      const color = HEX[e.esc ? 'accent' : tierColor[fromTier] ?? 'info'];
      let mesh;
      if (e.esc) {
        const geo = new THREE.BufferGeometry().setFromPoints(curve.getPoints(48));
        mesh = new THREE.Line(geo, new THREE.LineDashedMaterial({ color, dashSize: 0.5, gapSize: 0.35, transparent: true, opacity: dim ? 0.08 : 0.65 }));
        mesh.computeLineDistances();
      } else {
        const radius = 0.035 + Math.min(e.count, 40) * 0.0045;
        mesh = new THREE.Mesh(
          new THREE.TubeGeometry(curve, 40, radius, 6, false),
          new THREE.MeshBasicMaterial({ color, transparent: true, opacity: dim ? 0.07 : 0.28 + Math.min(e.count, 30) * 0.012 }),
        );
      }
      graph.add(mesh);
      edges.set(e.id, { curve, mesh });
    }
    stage.add(graph);
    if (hoverId && !nodes.has(hoverId)) setHover(null); // focused/hovered node folded away
  }

  // ── picking: hover highlight + click-to-focus (drag = orbit) ──────
  function pickAt(ev) {
    if (!renderer || !camera) return null;
    const r = renderer.domElement.getBoundingClientRect();
    pointer.x = ((ev.clientX - r.left) / r.width) * 2 - 1;
    pointer.y = -((ev.clientY - r.top) / r.height) * 2 + 1;
    raycaster.setFromCamera(pointer, camera);
    const hits = raycaster.intersectObjects(picks, false);
    return hits.length ? hits[0].object.userData.id ?? null : null;
  }

  function setHover(id) {
    hoverId = id;
    if (renderer?.domElement) renderer.domElement.style.cursor = id ? 'pointer' : '';
    if (!id || !tipEl) { if (tipEl) tipEl.classList.remove('on'); return; }
    const n = byId.get(id);
    if (!n) return;
    // ADR-036 AI node: mirrors the 2D <title> (budget / analyzers / gates)
    if (n.kind === 'ai') {
      const bits = [n.label, n.budget > 0 ? `${t(lang, 'flowAIBudget')} ${n.used}/${n.budget}` : `${n.used}`];
      if (n.health === 'bad') bits.push(t(lang, 'flowAIDegraded'));
      const an = (n.analyzers ?? []).map((a) => `t${a.tier} ${a.name}·${a.state}`).join(' ');
      if (an) bits.push(an);
      tipEl.textContent = bits.join(' · ');
      tipEl.classList.add('on');
      return;
    }
    const p = nodeTipParts(n, tierLabel);
    if (!p) return;
    // same bit order as the 2D <title> (lib/flowView.nodeTipParts)
    const bits = [p.label, `${p.count}`];
    if (p.state === 'ghost') bits.push(t(lang, 'flowGhost'));
    else if (p.state === 'disabled') bits.push(t(lang, 'disabled'));
    if (p.type) bits.push(p.type);
    if (p.health === 'ok') bits.push(t(lang, 'healthOk'));
    else if (p.health) bits.push(t(lang, 'healthBad'));
    tipEl.textContent = bits.join(' · ');
    tipEl.classList.add('on');
  }

  function placeTip(ev) {
    if (!tipEl || !host) return;
    const r = host.getBoundingClientRect();
    const x = Math.min(ev.clientX - r.left + 14, r.width - tipEl.offsetWidth - 8);
    const y = Math.min(ev.clientY - r.top + 16, r.height - tipEl.offsetHeight - 8);
    tipEl.style.left = `${Math.max(8, x)}px`;
    tipEl.style.top = `${Math.max(8, y)}px`;
  }

  function onPointerDown(ev) {
    downAt = { x: ev.clientX, y: ev.clientY };
  }
  function onPointerMove(ev) {
    if (downAt && isDragGesture(downAt, ev)) return; // orbiting
    const id = pickAt(ev);
    if (id !== hoverId) setHover(id);
    if (id) placeTip(ev);
  }
  function onPointerUp(ev) {
    const wasDown = downAt;
    downAt = null;
    if (!wasDown || !onpick) return;
    if (isDragGesture(wasDown, ev)) return; // that was a drag
    const id = pickAt(ev);
    if (id) onpick(id);
  }
  function onPointerLeave() {
    downAt = null;
    setHover(null);
  }

  // ── pulses ──────────────────────────────────────────────────────
  function flash(id, tone) {
    const n = nodes.get(id);
    if (!n) return;
    n.flashUntil = performance.now() + 520;
    n.flashColor = HEX[tone] ?? HEX.ok;
  }
  function handlePulse(p) {
    if (!graph || !ready) return;
    if (p.kind === 'esc') { flash(p.node, 'info'); return; }
    const tone = pulseColor(p);
    flash(p.from, 'info');
    const e = edges.get(`${p.from}→${p.to}`);
    if (!e) { flash(p.to, tone); return; }
    if (particles.length > 90) return;
    const mesh = new THREE.Mesh(new THREE.SphereGeometry(0.34, 10, 10), new THREE.MeshBasicMaterial({ color: HEX[tone] ?? HEX.ok }));
    mesh.position.copy(e.curve.getPoint(0));
    graph.add(mesh);
    particles.push({ mesh, curve: e.curve, t0: performance.now(), dur: 1100, toId: p.to, tone });
  }

  // Ambient drifters: a dim particle wanders a random edge every second
  // or so, so the graph keeps moving between real events. Purely
  // decorative — they never flash a node (that would read as an alert).
  function spawnDrift() {
    if (!graph || !running || document.hidden) return;
    if (particles.length > 30) return;
    const list = [...edges.values()];
    if (!list.length) return;
    const e = list[Math.floor(Math.random() * list.length)];
    const mesh = new THREE.Mesh(
      new THREE.SphereGeometry(0.15, 8, 8),
      new THREE.MeshBasicMaterial({ color: 0x8a93a8, transparent: true, opacity: 0.42 }),
    );
    mesh.position.copy(e.curve.getPoint(0));
    graph.add(mesh);
    particles.push({ mesh, curve: e.curve, t0: performance.now(), dur: 2400 + Math.random() * 1000, drift: true });
  }

  // ── frame loop ──────────────────────────────────────────────────
  function frame() {
    if (!running) return;
    const now = performance.now();
    for (let i = particles.length - 1; i >= 0; i--) {
      const p = particles[i];
      const t = (now - p.t0) / p.dur;
      if (t >= 1) {
        graph.remove(p.mesh); p.mesh.geometry.dispose(); p.mesh.material.dispose();
        particles.splice(i, 1);
        if (!p.drift) flash(p.toId, p.tone);
        continue;
      }
      const e = t * (2 - t);
      p.mesh.position.copy(p.curve.getPoint(e));
      p.mesh.scale.setScalar(1 + Math.sin(e * Math.PI) * 0.35);
    }
    for (const [id, n] of nodes) {
      const flashK = n.flashUntil ? Math.max(0, (n.flashUntil - now) / 520) : 0;
      const hovK = id === hoverId ? 0.55 : 0;
      const k = Math.max(flashK, hovK);
      const baseOp = n.dim ? 0.12 : n.soft ? 0.25 : 0.55;
      n.group.scale.setScalar(1 + k * 0.09);
      if (flashK > 0) {
        n.wire.material.color.setHex(n.flashColor);
        n.wire.material.opacity = baseOp + flashK * 0.45;
      } else if (hovK > 0) {
        n.wire.material.color.setHex(0xf1f3f8);
        n.wire.material.opacity = baseOp + 0.4;
      } else {
        n.wire.material.color.setHex(n.baseWireColor);
        n.wire.material.opacity = baseOp;
      }
    }
    controls.update();
    renderer.render(stage, camera);
  }

  function fit() {
    if (!host || !renderer) return;
    const w = host.clientWidth || 600;
    const h = host.clientHeight || 360;
    renderer.setSize(w, h, false);
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
  }

  // Per-world starting camera: the pipeline looks down its diagonal,
  // the switchyard squares up to the track stack, the towers get a
  // low angle that makes height comparison natural.
  function camFor(s) {
    if (s.kind === 'switchyard') return { pos: [0, Math.max(2, s.hw * 0.22), Math.max(28, s.hw * 2.8)], target: [0, 0, 0] };
    if (s.kind === 'towers') return { pos: [0, 6, Math.max(26, s.hw * 0.65)], target: [0, 3.5, 0] };
    return { pos: [s.ww * 0.22, s.hw * 0.35 + 5, 36], target: [0, (s.hw ?? 12) * 0.12, 0] };
  }

  // Explicit zoom for the toolbar (+ / - buttons); wheel zoom also works.
  export function zoomBy(factor) {
    if (!camera || !controls) return;
    const v = camera.position.clone().sub(controls.target);
    const next = Math.min(controls.maxDistance, Math.max(controls.minDistance, v.length() * factor));
    camera.position.copy(controls.target).add(v.setLength(next));
    controls.update();
  }

  export function setAutoRotate(on) {
    if (controls) controls.autoRotate = !!on;
  }

  // Camera presets (#133): panoramic overview, top-down routing order, and
  // focus on the selected node. Exposed to the toolbar via bind:this.
  export function setView(name) {
    if (!camera || !controls || !scene) return;
    if (name === 'top') {
      const dist = Math.max(30, (scene.hw ?? 15) * 2.2);
      camera.position.set(0.01, dist, 0.01);
      controls.target.set(0, 0, 0);
    } else if (name === 'focus' && focusId) {
      const n = scene.nodes.find((x) => x.id === focusId);
      if (n) {
        controls.target.set(n.x, n.y, n.z);
        camera.position.set(n.x + 10, n.y + 3, n.z + 14);
      }
    } else {
      const cam = camFor(scene);
      camera.position.set(...cam.pos);
      controls.target.set(...cam.target);
    }
    controls.update();
  }

  onMount(() => {
    try {
      renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true, powerPreference: 'low-power' });
    } catch {
      onfail?.(t(lang, 'flowNoWebGL'));
      return;
    }
    renderer.setPixelRatio(Math.min(globalThis.devicePixelRatio || 1, 2));
    renderer.setClearColor(0x000000, 0);
    renderer.domElement.style.display = 'block';
    renderer.domElement.style.width = '100%';
    renderer.domElement.style.height = '100%';
    host.appendChild(renderer.domElement);

    stage = new THREE.Scene();
    camera = new THREE.PerspectiveCamera(38, 16 / 9, 0.1, 500);
    const cam = camFor(scene);
    camera.position.set(...cam.pos);
    // one reduced-motion check drives every autonomous movement: camera
    // auto-orbit and the ambient drift particles (spawned below).
    const reduceMotion = !!globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    controls = new OrbitControls(camera, renderer.domElement);
    controls.target.set(...cam.target);
    controls.enableDamping = true;
    controls.dampingFactor = 0.08;
    controls.enablePan = true;           // right-drag / Shift+drag pans up-down & left-right
    controls.screenSpacePanning = true;
    controls.enableZoom = true;          // wheel / pinch zoom
    controls.autoRotate = false;         // off by default so labels stay readable
    controls.autoRotateSpeed = 0.4;
    controls.minDistance = 4;
    controls.maxDistance = 180;
    controls.addEventListener('start', () => { clearTimeout(idleTimer); });

    raycaster = new THREE.Raycaster();
    pointer = new THREE.Vector2();
    const el = renderer.domElement;
    el.addEventListener('pointerdown', onPointerDown);
    el.addEventListener('pointermove', onPointerMove);
    el.addEventListener('pointerup', onPointerUp);
    el.addEventListener('pointerleave', onPointerLeave);

    ready = true;
    build();
    fit();
    ro = new ResizeObserver(fit);
    ro.observe(host);
    offBus = bus?.on?.(handlePulse);
    running = true;
    renderer.setAnimationLoop(frame);
    if (!reduceMotion) {
      driftTimer = setInterval(spawnDrift, 900);
    }
  });

  // rebuild when the scene or the focus set changes (both change the
  // textures / opacities, cheap at these node counts)
  $effect(() => {
    scene; keep;
    if (ready) build();
  });

  onDestroy(() => {
    running = false;
    offBus?.();
    clearInterval(driftTimer);
    clearTimeout(idleTimer);
    ro?.disconnect();
    if (renderer?.domElement) {
      const el = renderer.domElement;
      el.removeEventListener('pointerdown', onPointerDown);
      el.removeEventListener('pointermove', onPointerMove);
      el.removeEventListener('pointerup', onPointerUp);
      el.removeEventListener('pointerleave', onPointerLeave);
    }
    renderer?.setAnimationLoop(null);
    controls?.dispose();
    if (graph) { clearParticles(); disposeGroup(graph); }
    renderer?.dispose();
    renderer?.domElement?.remove();
    renderer = stage = camera = controls = graph = null;
  });
</script>

<div class="flow-3d" bind:this={host} role="img" aria-label={t(lang, 'flowAria3D')}>
  <div class="tip3d" bind:this={tipEl}></div>
  <span class="hint3d muted">{t(lang, 'flow3DHint')}</span>
</div>
