<script>
  // three.js renderer for the flow panel — same layout + pulse bus as
  // the SVG view, so switching modes never changes what the data means.
  // Flat "glass pane" look: each tier is a translucent vertical pane at
  // its own depth, nodes are textured cards with a wire box, edges are
  // thin tubes (dashed lines for escalation), live pulses are spheres
  // riding the curve. Unlit materials only — no lights, no shadows —
  // which keeps a Raspberry-class browser happy and matches the 2D flat
  // style. This file is a lazy chunk; nothing here loads until the user
  // picks 3D.
  import { onMount, onDestroy } from 'svelte';
  import * as THREE from 'three';
  import { OrbitControls } from 'three/addons/controls/OrbitControls.js';
  import { t } from '../lib/i18n.js';
  import { pulseColor } from '../lib/flowModel.js';

  let { layout, keep = null, bus, lang = 'zh-CN', tierLabel = (x) => x, onfail } = $props();

  const S = 0.05;                                  // svg units → world units
  const Z = { sources: 5.5, rules: 0, channels: -5.5 };
  const HEX = { info: 0x5a9cf5, accent: 0xfb923c, ok: 0x3fb68b, bad: 0xe5656f, muted: 0x7d828f, border: 0x333851, grid: 0x262a38, grid2: 0x181b25 };
  const CSS = { info: '#5a9cf5', accent: '#fb923c', ok: '#3fb68b', bad: '#e5656f', muted: '#7d828f', text: '#e9e7e2', text2: '#b4b8c4', card: 'rgba(25,28,38,0.94)' };
  const tierColor = { sources: 'info', rules: 'accent', channels: 'ok' };

  let host;
  let renderer, scene, camera, controls;
  let graph = null;            // THREE.Group holding nodes + edges (rebuilt on layout change)
  let nodes = new Map();       // id → { group, card, wire, base:{x,y,z} }
  let edges = new Map();       // id → { curve, mesh }
  const particles = [];        // { mesh, curve, t0, dur, toId, tone }
  let ro, idleTimer, offBus, running = false, ready = false;

  // ── helpers ─────────────────────────────────────────────────────
  function world(n) {
    return { x: (n.x - layout.width / 2) * S, y: -(n.y - layout.height / 2) * S, z: Z[n.tier] ?? 0, w: n.w * S, h: n.h * S };
  }

  function cardTexture(n, dim) {
    const W = 512, H = Math.round(512 * n.h / n.w);
    const c = document.createElement('canvas');
    c.width = W; c.height = H;
    const g = c.getContext('2d');
    const tone = n.ghost ? CSS.muted : CSS[tierColor[n.tier]];
    const alpha = dim ? 0.35 : n.enabled === false || n.ghost ? 0.6 : 1;
    g.globalAlpha = alpha;
    const r = 18;
    g.beginPath();
    g.moveTo(r, 0); g.lineTo(W - r, 0); g.quadraticCurveTo(W, 0, W, r);
    g.lineTo(W, H - r); g.quadraticCurveTo(W, H, W - r, H);
    g.lineTo(r, H); g.quadraticCurveTo(0, H, 0, H - r);
    g.lineTo(0, r); g.quadraticCurveTo(0, 0, r, 0); g.closePath();
    g.fillStyle = CSS.card; g.fill();
    g.lineWidth = 4; g.strokeStyle = tone; g.stroke();
    g.fillStyle = tone; g.fillRect(0, 10, 9, H - 20);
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
    const maxW = W - 34 - 76;
    let label = String(label0);
    while (label.length > 1 && g.measureText(label).width > maxW) label = label.slice(0, -1);
    if (label !== String(label0)) label = `${label.slice(0, -1)}…`;
    g.fillText(label, 34, H / 2 + 2);
    g.textAlign = 'right';
    g.fillStyle = tone;
    g.fillText(String(n.count), W - 28, H / 2 + 2);
    if (n.kind === 'channel' && !n.agg && !n.ghost) {
      const hw = g.measureText(String(n.count)).width;
      g.beginPath(); g.arc(W - 48 - hw, H / 2, 8, 0, Math.PI * 2);
      g.fillStyle = n.health === 'ok' ? CSS.ok : n.health ? CSS.bad : CSS.muted; g.fill();
    }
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

  // ── scene build ─────────────────────────────────────────────────
  function build() {
    if (!scene) return;
    if (graph) { clearParticles(); scene.remove(graph); disposeGroup(graph); }
    graph = new THREE.Group();
    nodes = new Map(); edges = new Map();
    const hw = layout.height * S;
    const ww = layout.width * S;

    // tier panes — the "layers" cue
    for (const tier of ['sources', 'rules', 'channels']) {
      const col = layout.nodes.find((n) => n.tier === tier);
      if (!col) continue;
      const p = world(col);
      const pane = new THREE.Mesh(
        new THREE.PlaneGeometry(p.w * 1.35, hw + 3.2),
        new THREE.MeshBasicMaterial({ color: HEX[tierColor[tier]], transparent: true, opacity: 0.045, side: THREE.DoubleSide, depthWrite: false }),
      );
      pane.position.set(p.x, 0, p.z - 0.35);
      graph.add(pane);
      const frame = new THREE.LineSegments(new THREE.EdgesGeometry(pane.geometry), new THREE.LineBasicMaterial({ color: HEX[tierColor[tier]], transparent: true, opacity: 0.22 }));
      frame.position.copy(pane.position);
      graph.add(frame);
    }

    // floor grid
    const gridH = new THREE.GridHelper(Math.max(ww, 40) + 24, 28, HEX.grid, HEX.grid2);
    gridH.position.y = -hw / 2 - 2.6;
    graph.add(gridH);

    // nodes
    for (const n of layout.nodes) {
      const p = world(n);
      const dim = !!keep && !keep.has(n.id);
      const grp = new THREE.Group();
      grp.position.set(p.x, p.y, p.z);
      const card = new THREE.Mesh(
        new THREE.PlaneGeometry(p.w, p.h),
        new THREE.MeshBasicMaterial({ map: cardTexture(n, dim), transparent: true, side: THREE.DoubleSide }),
      );
      grp.add(card);
      const wire = new THREE.LineSegments(
        new THREE.EdgesGeometry(new THREE.BoxGeometry(p.w, p.h, 0.6)),
        new THREE.LineBasicMaterial({ color: HEX[n.ghost ? 'muted' : tierColor[n.tier]], transparent: true, opacity: dim ? 0.12 : 0.55 }),
      );
      wire.position.z = -0.3;
      grp.add(wire);
      graph.add(grp);
      nodes.set(n.id, { group: grp, card, wire, base: p, dim });
    }

    // edges
    for (const e of layout.edges) {
      const a = nodes.get(e.from)?.base;
      const b = nodes.get(e.to)?.base;
      if (!a || !b) continue;
      const p0 = new THREE.Vector3(a.x + a.w / 2, a.y, a.z);
      const p1 = new THREE.Vector3(b.x - b.w / 2, b.y, b.z);
      const dx = (p1.x - p0.x) * 0.45;
      const curve = new THREE.CubicBezierCurve3(p0, new THREE.Vector3(p0.x + dx, p0.y, p0.z), new THREE.Vector3(p1.x - dx, p1.y, p1.z), p1);
      const dim = !!keep && !(keep.has(e.from) && keep.has(e.to));
      const color = HEX[e.esc ? 'accent' : tierColor[nodes.get(e.from) ? layout.byId.get(e.from).tier : 'rules']];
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
    scene.add(graph);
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
        flash(p.toId, p.tone);
        continue;
      }
      const e = t * (2 - t);
      p.mesh.position.copy(p.curve.getPoint(e));
      p.mesh.scale.setScalar(1 + Math.sin(e * Math.PI) * 0.35);
    }
    for (const n of nodes.values()) {
      if (n.flashUntil) {
        const k = Math.max(0, (n.flashUntil - now) / 520);
        n.group.scale.setScalar(1 + k * 0.08);
        n.wire.material.color.setHex(n.flashColor);
        n.wire.material.opacity = (n.dim ? 0.12 : 0.55) + k * 0.45;
        if (k === 0) { n.flashUntil = 0; n.wire.material.color.setHex(HEX[tierColor[layout.byId.get(n.id)?.tier] ?? 'accent']); }
      }
    }
    controls.update();
    renderer.render(scene, camera);
  }

  function fit() {
    if (!host || !renderer) return;
    const w = host.clientWidth || 600;
    const h = host.clientHeight || 360;
    renderer.setSize(w, h, false);
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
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

    scene = new THREE.Scene();
    camera = new THREE.PerspectiveCamera(38, 16 / 9, 0.1, 500);
    const hw = layout.height * S;
    camera.position.set(layout.width * S * 0.28, hw * 0.45 + 5, 46);
    controls = new OrbitControls(camera, renderer.domElement);
    controls.target.set(0, 0, 0);
    controls.enableDamping = true;
    controls.dampingFactor = 0.08;
    controls.autoRotate = true;
    controls.autoRotateSpeed = 0.55;
    controls.minDistance = 8;
    controls.maxDistance = 160;
    controls.addEventListener('start', () => { controls.autoRotate = false; clearTimeout(idleTimer); });
    controls.addEventListener('end', () => { clearTimeout(idleTimer); idleTimer = setTimeout(() => { if (controls) controls.autoRotate = true; }, 9000); });

    ready = true;
    build();
    fit();
    ro = new ResizeObserver(fit);
    ro.observe(host);
    offBus = bus?.on?.(handlePulse);
    running = true;
    renderer.setAnimationLoop(frame);
  });

  // rebuild when the layout or the focus set changes (both change the
  // textures / opacities, cheap at these node counts)
  $effect(() => {
    layout; keep;
    if (ready) build();
  });

  onDestroy(() => {
    running = false;
    offBus?.();
    clearTimeout(idleTimer);
    ro?.disconnect();
    renderer?.setAnimationLoop(null);
    controls?.dispose();
    if (graph) { clearParticles(); disposeGroup(graph); }
    renderer?.dispose();
    renderer?.domElement?.remove();
    renderer = scene = camera = controls = graph = null;
  });
</script>

<div class="flow-3d" bind:this={host} role="img" aria-label="3D">
  <span class="hint3d muted">{t(lang, 'flowHint3D')}</span>
</div>
