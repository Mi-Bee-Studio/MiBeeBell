<script>
  // Live flow panel: entry → routing → channel as a three-column graph.
  // Topology (rules/channels) is loaded here. The notification center
  // passes its own list so counts stay in step with what the user sees
  // below; embeds on the rules/channels pages pass nothing and get a
  // recent window fetched here, scoped to their subject via `scope`.
  // Live SSE events become particles that travel the matching edge
  // (source→rule on `notification`, rule→channel on `delivery`, coloured
  // by outcome) and flash the node they land on.
  //
  // Interaction: each tier folds into one aggregate node (crowded tiers
  // fold automatically until the user touches them), a node click focuses
  // its one-hop neighbourhood, and the whole panel collapses to a header.
  // Flat 2D SVG is the only renderer — the three.js view was dropped in
  // the flat redesign (a 5×-main-bundle lazy chunk for a mode nobody
  // needed; one renderer, one visual language).
  import { onDestroy } from 'svelte';
  import { api } from '../lib/api.js';
  import { t, tf } from '../lib/i18n.js';
  import { deliveryLabel } from '../lib/api.js';
  import { live } from '../lib/live.js';
  import {
    buildFlow, scopeFlow, collapseTiers, layoutFlow, pulsesFor, remapId, focusSet,
    shortLabel, createPulseBus, pulseColor, TIERS, pick, ruleId, AI_ID, aiNode, withAINode,
    noteTone, buildRails,
  } from '../lib/flowModel.js';
  import { nodeTipParts } from '../lib/flowView.js';
  import { sceneFor, pipelineScene, switchyardScene, towerScene, attachRails } from '../lib/flowScene.js';
  import { toast } from '../lib/toast.js';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', notifications = null, scope = 'full', onopennotif = null } = $props();

  // The tier a scoped embed is about — drawn full strength while the
  // other tiers recede into context, and never auto-folded.
  let subject = $derived(scope === 'rules' ? 'rules' : scope === 'channels' ? 'channels' : null);

  // ── persisted panel state ───────────────────────────────────────
  // scope is read once here (props are stable for a mounted instance)
  // — wrapped in a function so the compiler doesn't flag the init-time
  // read as a captured-locally reference.
  const lsKey = () => (scope === 'full' ? 'mibeebell_flow' : `mibeebell_flow_${scope}`);
  function readLS() {
    try { return JSON.parse(globalThis.localStorage?.getItem(lsKey()) ?? '{}') || {}; } catch { return {}; }
  }
  const saved = readLS();
  let open = $state(saved.open ?? (globalThis.innerWidth ?? 1200) > 640);
  let collapsedUser = $state(saved.collapsed ?? {});   // tiers the user folded/unfolded explicitly
  // Historical sources without an ingest token are folded away by default so
  // the Sources column count matches Settings' configured entry sources.
  let showHistory = $state(saved.showHistory === true);
  let focus = $state(null);
  let cw = $state(1000);                               // container width (bind:clientWidth)
  let lastEvent = $state(null);
  // Renderer mode (#133): 2D is the default lightweight SVG view; 3D is an
  // explicit opt-in loaded as its own lazy chunk (never in the main bundle).
  let mode = $state(saved.mode === '3d' ? '3d' : '2d');
  let fullscreen = $state(false);
  let autoRotate = $state(false);
  function toggleFullscreen() { fullscreen = !fullscreen; if (fullscreen && mode === '3d') queueMicrotask(() => flow3dRef?.setView('panoramic')); }
  function toggleAutoRotate() { autoRotate = !autoRotate; flow3dRef?.setAutoRotate(autoRotate); }
  let Flow3D = $state(null);
  let flow3dRef = $state(null);
  let webglFail = $state('');
  let threeBusy = $state(false);
  let railSel = $state(null);

  function persist() {
    try { globalThis.localStorage?.setItem(lsKey(), JSON.stringify({ open, mode, collapsed: collapsedUser, showHistory })); } catch { /* quota */ }
  }

  // ── topology + notification window ──────────────────────────────
  let rules = $state([]);
  let channels = $state([]);
  let tokens = $state([]);     // configured ingest entries (Settings ↔ graph truth)
  let stats = $state(null);    // DB-backed full-retained traffic counts
  let subs = $state([]);       // per-person subscriptions (fan-out rail, #125)
  let fedSites = $state([]);   // federation M1 member sites
  let mesh = $state(null);     // mesh HA status
  async function loadTopo() {
    const [r, c, tk, st, sb, fs, ms] = await Promise.all([
      api.listRules().catch(() => ({})),
      api.listChannels().catch(() => ({})),
      api.listIngestTokens().catch(() => ({})),
      api.flowStats().catch(() => null),
      api.listSubscriptions().catch(() => ({})),
      api.federationSites().catch(() => ({})),
      api.mesh().catch(() => null),
    ]);
    rules = r.rules ?? [];
    channels = c.channels ?? [];
    tokens = tk.tokens ?? [];
    stats = st;
    subs = sb.subscriptions ?? [];
    fedSites = fs.sites ?? [];
    mesh = ms;
  }
  loadTopo();
  let cfgTimer = 0;
  function scheduleTopo() {
    clearTimeout(cfgTimer);
    cfgTimer = setTimeout(() => { loadTopo(); loadAI(); }, 150); // topology SSE refresh <1s (#125)
  }

  // Scoped embeds have no list of their own — pull the same recent
  // window the notification center shows, refreshed with the topology.
  let fetchedNotes = $state([]);
  const notes = $derived(Array.isArray(notifications) ? notifications : fetchedNotes);
  async function loadNotes() {
    try {
      const r = await api.notifications('?limit=50');
      fetchedNotes = r.notifications ?? [];
    } catch { /* flow degrades to config-only wiring */ }
  }
  $effect(() => { if (!Array.isArray(notifications)) loadNotes(); });

  // AI triage layer (notification center only): health + tier-2 budget
  // from /ai/status, polled with the topology. Null → no AI node at all.
  let ai = $state(null);
  async function loadAI() {
    if (scope !== 'full') return;
    try { ai = await api.aiStatus(); } catch { ai = null; }
  }
  loadAI();
  const topoTimer = setInterval(() => { loadTopo(); loadAI(); loadStats(); if (!Array.isArray(notifications)) loadNotes(); }, 120000);

  // Channel delivery outcome split for the towers view (#133).
  let dstats = $state([]);
  async function loadStats() {
    if (scope !== 'channels') return;
    try { const r = await api.deliveryStats(24); dstats = r.stats ?? []; } catch { /* height-only fallback */ }
  }
  loadStats();
  const statsByLabel = $derived(Object.fromEntries(
    dstats.map((s) => [s.Channel, { sent: s.Sent, failed: s.Failed, skipped: s.Skipped }]),
  ));
  // Live L0 gate drop counts from SSE gate events (#125).
  let gateStats = $state({});
  let lastGate = $state(null);
  const flowRails = $derived(buildRails({ gateCounts: gateStats, subscriptions: subs, federationSites: fedSites, mesh }));
  const flowRailsLocalized = $derived({
    gates: flowRails.gates.map((g) => ({ ...g, label: t(lang, 'gate_' + g.gate) })),
    fanout: flowRails.fanout.map((f) => ({ ...f, label: t(lang, 'rail_' + f.extra) })),
  });

  const AUTO_FOLD = 7; // tiers larger than this fold until the user says otherwise
  const flow = $derived(scopeFlow(buildFlow({ rules, channels, notifications: notes, tokens, stats }), scope));
  // Entry truth: tokens configured in Settings → distinct default sources are
  // the primary Sources tier (exact same count as Settings). Sources seen only
  // in historical events or rule selectors are separated behind an explicit
  // toggle instead of inflating the headline count.
  const configuredList = $derived(flow.sources.filter((s) => s.configured));
  const historyList = $derived(flow.sources.filter((s) => !s.configured));
  const configuredSources = $derived(configuredList.length);
  const unconfiguredSources = $derived(historyList.length);
  const configuredIds = $derived(new Set(configuredList.map((s) => s.id)));
  const shownFlow = $derived(showHistory || !historyList.length ? flow : {
    ...flow,
    sources: configuredList,
    s2r: flow.s2r.filter((e) => configuredIds.has(e.from)),
  });
  function toggleHistory() { showHistory = !showHistory; persist(); }
  const countScope = $derived(stats
    ? t(lang, 'flowScopeAll')
    : tf(lang, 'flowScopeWindow', { n: notes.length }));
  const collapsed = $derived.by(() => {
    const out = {};
    for (const tier of TIERS) {
      const auto = tier === subject ? false : shownFlow[tier].length > AUTO_FOLD;
      out[tier] = tier in collapsedUser ? !!collapsedUser[tier] : auto;
    }
    return out;
  });
  // Live count bumps: real SSE events tick the node badges up between
  // data refreshes; any refresh of the notification window resyncs
  // (its payload already contains those events).
  let liveBump = $state(new Map());
  function bump(id) {
    if (!id) return;
    liveBump = new Map(liveBump).set(id, (liveBump.get(id) ?? 0) + 1);
  }
  $effect(() => { notes; stats; liveBump = new Map(); });
  const flowLive = $derived.by(() => {
    if (!liveBump.size) return shownFlow;
    // A folded aggregate must sum every member's live bumps, not look up
    // its own (never-bumped) aggregate id.
    const sum = (tier) => shownFlow[tier].reduce((acc, n) => acc + (liveBump.get(n.id) ?? 0), 0);
    const mix = (list, tier) => list.map((n) => ({
      ...n, count: n.count + (n.agg ? sum(tier) : (liveBump.get(n.id) ?? 0)),
    }));
    return {
      ...shownFlow,
      sources: mix(shownFlow.sources, 'sources'),
      rules: mix(shownFlow.rules, 'rules'),
      channels: mix(shownFlow.channels, 'channels'),
    };
  });
  const view = $derived(collapseTiers(flowLive, collapsed));
  const narrow = $derived(cw < 640);
  const aiInfo = $derived(aiNode(ai));
  const layout = $derived.by(() => {
    const base = layoutFlow(view, narrow
      ? { width: 640, nodeW: 150, nodeH: 36, gap: 10, pad: 18, minHeight: 150 }
      : { width: 1000, nodeW: 196, nodeH: 40, gap: 14, pad: 26, minHeight: 190 });
    return aiInfo ? withAINode(base, { ...aiInfo, label: t(lang, 'flowAI') }) : base;
  });
  const keep = $derived(focusSet(view, focus));
  const sceneName = $derived(sceneFor(scope));
  const scene3d = $derived.by(() => {
    const base = sceneName === 'switchyard' ? switchyardScene(layout)
      : sceneName === 'towers' ? towerScene(layout, statsByLabel)
      : pipelineScene(layout);
    return attachRails(base, flowRailsLocalized);
  });
  async function setMode(m) {
    if (m === '3d') {
      if (layout.nodes.length > 220) { toast.bad(t(lang, 'flow3DTooBig')); return; }
      if (threeBusy) return;
      threeBusy = true;
      try {
        if (!Flow3D) {
          const mod = await import('./FlowGraph3D.svelte');
          Flow3D = mod.default;
        }
        mode = '3d'; webglFail = ''; persist();
      } catch { webglFail = t(lang, 'flowNoWebGL'); mode = '2d'; }
      finally { threeBusy = false; }
    } else { mode = '2d'; persist(); }
  }
  function on3dFail(msg) {
    webglFail = msg || t(lang, 'flowNoWebGL');
    mode = '2d'; persist();
  }
  async function drillLatest(node) {
    if (!onopennotif || !node) return;
    try {
      const r = await api.notifications('?limit=50');
      const list = r.notifications ?? [];
      let hit = null;
      if (node.kind === 'source') hit = list.find((x) => String(pick(x, 'Source')) === String(node.label));
      else if (node.kind === 'rule') hit = list.find((x) => ruleId(Number(pick(x, 'RuleID') ?? 0)) === node.id);
      if (!hit) hit = list[0];
      if (hit) onopennotif(pick(hit, 'ID'));
    } catch { /* ignore */ }
  }
  const empty = $derived(flow.sources.length + flow.rules.length + flow.channels.length === 0);
  const hasTraffic = $derived(flow.s2r.length > 0);

  $effect(() => {
    // a focused node that got folded away or removed clears the focus
    if (focus && !layout.byId.has(focus)) focus = null;
  });

  function toggleTier(tier) {
    collapsedUser = { ...collapsedUser, [tier]: !collapsed[tier] };
    persist();
  }
  function toggleFocus(id) { focus = focus === id ? null : id; }
  function toggleOpen() { open = !open; persist(); }

  const tierKey = { sources: 'flowSources', rules: 'flowRules', channels: 'flowChannels' };
  const tierLabel = (tier) => t(lang, tierKey[tier]);
  // Tooltip/title bits are normalized in lib/flowView.js so 2D and 3D
  // always describe a node the same way (ghost vs disabled order used
  // to drift between the two renderers).
  function nodeTitle(n) {
    if (n.kind === 'ai') {
      const bits = [n.label, n.budget > 0
        ? `${t(lang, 'flowAIBudget')} ${n.used}/${n.budget}`
        : `${n.used} · ${t(lang, 'aiTier2Off')}`];
      if (n.health === 'bad') bits.push(t(lang, 'flowAIDegraded'));
      const an = (n.analyzers ?? []).map((a) => `t${a.tier} ${a.name}·${a.state}`).join(' ');
      if (an) bits.push(an);
      return bits.join(' · ');
    }
    const p = nodeTipParts(n, tierLabel);
    if (!p) return '';
    const bits = [p.label, `${p.count}`, countScope];
    if (!n.agg && n.kind === 'source') {
      if (n.configured) bits.push(tf(lang, 'flowConfigured', { n: n.tokenCount ?? 1 }));
      else if (n.sel && !n.count) bits.push(t(lang, 'flowSelectorOnly'));
      else bits.push(t(lang, 'flowUnconfigured'));
    }
    if (p.state === 'ghost') bits.push(t(lang, 'flowGhost'));
    else if (p.state === 'disabled') bits.push(t(lang, 'disabled'));
    if (p.type) bits.push(p.type);
    if (p.health) bits.push(p.health);
    return bits.join(' · ');
  }
  function health(n) {
    if (n.kind === 'ai') return n.health; // ok | warn | bad
    if (n.kind !== 'channel' || n.agg || n.ghost) return '';
    return n.health === 'ok' ? 'ok' : n.health ? 'bad' : 'unknown';
  }

  // ── live pulses ─────────────────────────────────────────────────
  const bus = createPulseBus();
  const edgeEls = new Map();   // edge id → <path>
  const nodeEls = new Map();   // node id → <g>
  const flashTimers = new Map();
  let particleLayer = $state(null);
  let particles = [];
  let raf = 0;

  function registerEdge(el, id) {
    edgeEls.set(id, el);
    return { update(nid) { edgeEls.delete(id); id = nid; edgeEls.set(id, el); }, destroy() { edgeEls.delete(id); } };
  }
  function registerNode(el, id) {
    nodeEls.set(id, el);
    return { update(nid) { nodeEls.delete(id); id = nid; nodeEls.set(id, el); }, destroy() { nodeEls.delete(id); } };
  }

  function flashNode(id, tone = 'ok') {
    const el = nodeEls.get(id);
    if (!el) return;
    el.classList.remove('hit-ok', 'hit-bad', 'hit-info', 'hit-muted');
    void el.getBoundingClientRect(); // restart the CSS animation
    el.classList.add(`hit-${tone}`);
    clearTimeout(flashTimers.get(id));
    flashTimers.set(id, setTimeout(() => el.classList.remove(`hit-${tone}`), 760));
  }

  const NS = 'http://www.w3.org/2000/svg';
  function spawn(path, tone, toId) {
    if (!particleLayer || particles.length > 90) return;
    const len = path.getTotalLength();
    if (!len) return;
    const mk = (r, cls) => {
      const c = document.createElementNS(NS, 'circle');
      c.setAttribute('r', r);
      c.setAttribute('class', `particle ${cls} ${tone}`);
      particleLayer.appendChild(c);
      return c;
    };
    particles.push({ path, len, t0: performance.now(), dur: 950 + Math.min(len, 800) * 0.25, head: mk(3.6, 'head'), tail: mk(2.4, 'tail'), toId, tone });
    if (!raf) raf = requestAnimationFrame(step);
  }
  function step(now) {
    raf = 0;
    for (let i = particles.length - 1; i >= 0; i--) {
      const p = particles[i];
      const t = (now - p.t0) / p.dur;
      if (t >= 1) {
        p.head.remove(); p.tail.remove();
        particles.splice(i, 1);
        flashNode(p.toId, p.tone);
        continue;
      }
      const e = t * (2 - t); // ease-out
      const a = p.path.getPointAtLength(e * p.len);
      const b = p.path.getPointAtLength(Math.max(0, e - 0.07) * p.len);
      p.head.setAttribute('cx', a.x); p.head.setAttribute('cy', a.y);
      p.tail.setAttribute('cx', b.x); p.tail.setAttribute('cy', b.y);
    }
    if (particles.length) raf = requestAnimationFrame(step);
  }

  // Pulses reach the bus already folded into whatever is drawn (tier
  // aggregates when collapsed); `raw` keeps the real names for the footer.
  const bare = (id) => (id ?? '').replace(/^\w+:/, '');
  function toneOf(p) {
    if (p.kind === 'esc') return 'accent';
    if (p.kind === 's2r') return noteTone(p.sev, p.resolved);
    return pulseColor(p); // ok / bad / muted by delivery outcome
  }
  function setLast(p, fromOverride) {
    const labelOf = (id) => flow.rules.find((r) => r.id === id)?.label
      ?? flow.channels.find((c) => c.id === id)?.label ?? bare(id);
    liveSeen = true;
    lastEvent = {
      kind: p.kind, status: p.status, tone: toneOf(p), at: Date.now(),
      from: labelOf(fromOverride ?? p.from ?? p.node), to: p.to ? labelOf(p.to) : '',
    };
  }
  function handlePulse(p) {
    if (p.kind === 'esc') {
      liveSeen = true;
      lastEvent = { kind: 'esc', status: t(lang, 'escalated'), tone: 'accent', at: Date.now(), from: bare(p.raw.node), to: '' };
      if (open) flashNode(p.node, 'info');
      return;
    }
    const tone = pulseColor(p);
    setLast(p, p.raw.from);
    if (!open) return;
    flashNode(p.from, 'info');
    const path = edgeEls.get(`${p.from}→${p.to}`);
    if (path) spawn(path, tone, p.to);
    else flashNode(p.to, tone);
  }
  const offBus = bus.on(handlePulse);

  // The SSE hub replays its ring buffer on every fresh connect; those
  // are old events, not live traffic. Index them (so deliveries can be
  // attributed later), seed the footer ticker so the panel shows data
  // from the first second, but suppress the animation burst for a short
  // window after each (re)connect.
  let armedAt = 0;
  const offLive = live.subscribe((ev) => {
    if (ev.kind === 'status') { if (ev.connected) { armedAt = Date.now(); loadTopo(); } return; }
    if (ev.kind === 'config' || ev.kind === 'silence' || ev.kind === 'federation' || ev.kind === 'mesh') { scheduleTopo(); return; }
    if (ev.kind === 'gate') {
      const d = ev.data ?? {};
      const g = String(d.gate || 'routing');
      gateStats = { ...gateStats, [g]: (gateStats[g] ?? 0) + 1 };
      lastGate = { gate: g, reason: d.reason || '', outcome: d.outcome || 'dropped', at: Date.now() };
      liveSeen = true;
      lastEvent = { kind: 'gate', status: g + (d.reason ? ' · ' + d.reason : ''), tone: 'warn', at: Date.now(), from: d.source || '', to: '' };
      return;
    }
    if (ev.kind === 'heartbeat') {
      const d = ev.data ?? {};
      liveSeen = true;
      lastEvent = { kind: 'heartbeat', status: String(d.source || '') + ' ' + String(d.state || ''), tone: d.state === 'down' ? 'bad' : 'ok', at: Date.now(), from: String(d.source || ''), to: '' };
      return;
    }
    if (ev.kind !== 'notification' && ev.kind !== 'delivery' && ev.kind !== 'escalation') return;
    const pulses = pulsesFor(ev, flow.index);
    if (Date.now() - armedAt < 2500) {
      for (const p of pulses) setLast(p);
      return;
    }
    for (const p of pulses) {
      if (p.kind === 's2r') { bump(p.from); bump(p.to); }
      else if (p.kind === 'r2c') bump(p.to);
      // AI annotation surfacing: a notification built while an analyzer
      // was degraded, or a self-alert from the AI layer itself, lights
      // the AI node.
      if (ev.kind === 'notification' && open) {
        const st = String(pick(ev.data, 'AIStatus') ?? '');
        const degraded = st || (String(pick(ev.data, 'Source') ?? '') === 'mibee-bell'
          && String(pick(ev.data, 'Type') ?? '').startsWith('ai.'));
        if (degraded) flashNode(AI_ID, 'bad');
      }
      bus.emit({
        ...p,
        raw: { from: p.from, to: p.to, node: p.node },
        from: remapId(p.from, collapsed), to: remapId(p.to, collapsed), node: remapId(p.node, collapsed),
      });
    }
  });

  // Seed the footer ticker from the fetched list until the first live
  // event arrives: after a backend restart the hub's replay ring is
  // empty, so without this the panel would show no recent data at all
  // until the next alert. Re-seeds while the topology is still loading
  // (an early seed resolves rule names to ghost "#id" labels). The
  // liveSeen flag breaks the cycle — the effect must not read the
  // lastEvent state it writes (self-dependency kills the effect).
  let liveSeen = $state(false);
  $effect(() => {
    if (liveSeen || !notes.length) return;
    const n = notes[0];
    const rid = Number(pick(n, 'RuleID') ?? 0);
    const rule = rid ? flow.rules.find((r) => r.id === ruleId(rid)) : null;
    lastEvent = {
      kind: 's2r', status: '', tone: noteTone(pick(n, 'Severity'), pick(n, 'Resolved')),
      at: Date.parse(pick(n, 'CreatedAt') ?? '') || Date.now(),
      from: String(pick(n, 'Source') ?? '?'), to: rule ? rule.label : '',
    };
  });

  function onKey(e) { if (e.key === 'Escape' && fullscreen) fullscreen = false; }
  $effect(() => {
    if (typeof globalThis.addEventListener !== 'function') return;
    globalThis.addEventListener('keydown', onKey);
    return () => globalThis.removeEventListener('keydown', onKey);
  });

  onDestroy(() => {
    offLive(); offBus();
    clearInterval(topoTimer);
    clearTimeout(cfgTimer);
    if (raf) cancelAnimationFrame(raf);
    for (const tm of flashTimers.values()) clearTimeout(tm);
  });

  const C = { info: 'var(--info)', ok: 'var(--ok)', bad: 'var(--bad)', muted: 'var(--muted)' };
</script>

<section class="flow card" class:folded={!open} class:fullscreen={fullscreen} class:scope-rules={subject === 'rules'} class:scope-channels={subject === 'channels'} bind:clientWidth={cw}>
  <header class="flow-head">
    <button class="ghost sm fold" onclick={toggleOpen} aria-expanded={open} aria-controls="flow-body">
      <Icon name={open ? 'chevronDown' : 'chevronRight'} size={15} />
    </button>
    <span class="ttl"><Icon name="flow" size={17} /> {t(lang, 'flowTitle')}</span>
    <span class="sub muted">{t(lang, scope === 'rules' ? 'flowSubRules' : scope === 'channels' ? 'flowSubChannels' : 'flowSub')}</span>
    {#if hasTraffic && live.connected}<span class="chip accent live"><Icon name="zap" size={12} /> {t(lang, 'liveOn')}</span>{/if}
    <span class="spacer"></span>
    {#if open && focus}
      <button class="ghost sm" onclick={() => (focus = null)}><Icon name="x" size={13} /> {t(lang, 'flowClearFocus')}</button>
    {/if}
    {#if open}
      <div class="seg flow-mode" role="group" aria-label={t(lang, 'flowRenderMode')}>
        <button class:on={mode === '2d'} onclick={() => setMode('2d')} aria-pressed={mode === '2d'}>2D</button>
        <button class:on={mode === '3d'} onclick={() => setMode('3d')} disabled={threeBusy} aria-pressed={mode === '3d'}>3D</button>
      </div>
      {#if mode === '3d' && Flow3D}
        <div class="seg flow-cam" role="group" aria-label={t(lang, 'flowCameraPreset')}>
          <button class="sm" onclick={() => flow3dRef?.setView('panoramic')} title={t(lang, 'flowResetView')}>{t(lang, 'flowCamPanoramic')}</button>
          <button class="sm" onclick={() => flow3dRef?.setView('top')}>{t(lang, 'flowCamTop')}</button>
          <button class="sm" onclick={() => flow3dRef?.setView('focus')} disabled={!focus && !railSel}>{t(lang, 'flowCamFocus')}</button>
          <button class="sm" onclick={() => flow3dRef?.zoomBy(0.8)} aria-label={t(lang, 'flowZoomIn')} title={t(lang, 'flowZoomIn')}>+</button>
          <button class="sm" onclick={() => flow3dRef?.zoomBy(1.25)} aria-label={t(lang, 'flowZoomOut')} title={t(lang, 'flowZoomOut')}>−</button>
          <button class="sm" class:on={autoRotate} onclick={toggleAutoRotate} title={t(lang, 'flowAutoRotate')}>{t(lang, 'flowAutoRotate')}</button>
        </div>
      {/if}
      <button class="ghost sm" onclick={toggleFullscreen} title={t(lang, fullscreen ? 'flowExitFullscreen' : 'flowFullscreen')}>
        <Icon name={fullscreen ? 'minimize' : 'maximize'} size={13} /> {t(lang, fullscreen ? 'flowExitFullscreen' : 'flowFullscreen')}
      </button>
    {/if}
  </header>

  {#if open}
    <div class="flow-body" id="flow-body">
      {#if webglFail}<p class="hint" role="status" style="color:var(--warn);margin:0 0 8px">{webglFail}</p>{/if}
      {#if empty}
        <p class="flow-empty muted">{t(lang, 'flowEmpty')}</p>
      {:else}
        <div class="flow-cols">
          {#each TIERS as tier}
            <div class="col {tier}">
              <span class="sw"></span>
              <span class="nm">{tierLabel(tier)}</span>
              <span class="n mono">{shownFlow[tier].length}</span>
              {#if tier === 'sources'}
                <span class="chip sm entry" title={tf(lang, 'flowIngressSummary', {
                  tokens: tokens.length, sources: configuredSources, extra: unconfiguredSources,
                }) + ' · ' + t(lang, 'flowHistoryHint')}>{tf(lang, 'flowEntryCount', { n: configuredSources })}</span>
                {#if unconfiguredSources}
                  <button type="button" class="chip sm history" title={t(lang, 'flowHistoryHint')} onclick={toggleHistory}>
                    {tf(lang, showHistory ? 'flowHistoryExpanded' : 'flowHistorySources', { n: unconfiguredSources })}
                  </button>
                {/if}
              {/if}
              {#if shownFlow[tier].length > 1}
                <button class="ghost sm" onclick={() => toggleTier(tier)} title={t(lang, collapsed[tier] ? 'flowExpandTier' : 'flowCollapseTier')}>
                  <Icon name={collapsed[tier] ? 'maximize' : 'minimize'} size={13} />
                </button>
              {/if}
            </div>
          {/each}
        </div>

        <!-- Full-chain rails (#125): L0 gate drops + fan-out paths -->
        <div class="flow-rails" aria-label={t(lang, 'flowRailsLabel')}>
          <div class="rail-row gates">
            <span class="rail-k muted">{t(lang, 'flowGatesRail')}</span>
            {#each flowRails.gates as g (g.id)}
              <button class="rail-node {g.gate}" class:on={railSel?.id === g.id}
                title={`${t(lang, 'gate_' + g.gate)} · ${g.count}`}
                onclick={() => (railSel = g)}>
                {t(lang, 'gate_' + g.gate)} <b class="mono">{g.count}</b>
              </button>
            {/each}
          </div>
          {#if flowRails.fanout.length}
            <div class="rail-row fanout">
              <span class="rail-k muted">{t(lang, 'flowFanoutRail')}</span>
              {#each flowRails.fanout as f (f.id)}
                <button class="rail-node {f.extra}" class:on={railSel?.id === f.id}
                  title={`${t(lang, 'rail_' + f.extra)} · ${f.count}`}
                  onclick={() => (railSel = f)}>
                  {t(lang, 'rail_' + f.extra)} <b class="mono">{f.count}</b>
                </button>
              {/each}
            </div>
          {/if}
        </div>

        {#if mode === '3d' && Flow3D}
          <Flow3D bind:this={flow3dRef} scene={scene3d} {keep} {bus} {lang} {tierLabel} {subject} focusId={focus}
            onpick={toggleFocus} onfail={on3dFail} />
        {:else}
        <div class="flow-svg-wrap">
            <svg class="flow-svg" viewBox="0 {layout.vbY ?? 0} {layout.width} {layout.vbH ?? layout.height}" role="img" aria-label={t(lang, 'flowTitle')}>
              <g class="edges">
                {#each layout.edges as e (e.id)}
                  <path
                    class="fedge"
                    class:esc={e.esc}
                    class:dim={keep && !(keep.has(e.from) && keep.has(e.to))}
                    d={e.d}
                    stroke-width={e.width}
                    use:registerEdge={e.id}
                  >
                    <title>{e.from.replace(/^\w+:/, '')} → {e.to.replace(/^\w+:/, '')} · {e.count}{e.esc ? ` · ${t(lang, 'escalated')}` : ''}</title>
                  </path>
                  <path
                    class="fedge-flow"
                    class:s2r={e.from.startsWith('src:')}
                    class:esc={e.esc}
                    class:dim={keep && !(keep.has(e.from) && keep.has(e.to))}
                    d={e.d}
                  />
                {/each}
                {#if layout.aiLink}
                  <path class="fedge ai-link" class:dim={keep && !keep.has(AI_ID)} d={layout.aiLink} />
                {/if}
              </g>
              <g class="particles" bind:this={particleLayer}></g>
              <g class="nodes">
                {#each layout.nodes as n (n.id)}
                  <!-- mouse-only visual node: keyboard equivalents are the flow-kbd buttons below (#133 a11y) -->
                  <!-- svelte-ignore a11y_no_static_element_interactions -->
                  <g
                    class="fnode {n.tier}"
                    class:off={n.enabled === false}
                    class:ghost={n.ghost}
                    class:agg={n.agg}
                    class:unconfigured={!n.agg && n.kind === 'source' && !n.configured}
                    class:dim={keep && !keep.has(n.id)}
                    class:focus={focus === n.id}
                    transform="translate({n.x - n.w / 2},{n.y - n.h / 2})"
                    onmouseup={() => n.kind !== 'ai' && toggleFocus(n.id)}
                    use:registerNode={n.id}
                  >
                    <title>{nodeTitle(n)}</title>
                    {#if n.agg}
                      <rect class="stack" x="8" y="-8" width={n.w - 16} height={n.h} rx="6" />
                      <rect class="stack" x="4" y="-4" width={n.w - 8} height={n.h} rx="6" />
                    {/if}
                    <rect class="box" width={n.w} height={n.h} rx="6" />
                    <rect class="bar" width="3" height={n.h} rx="1.5" />
                    <text class="lbl" x="13" y={n.h / 2 + 4.5}>
                      {n.agg ? `${tierLabel(n.tier)} ×${n.agg}` : shortLabel(n.label, narrow ? 13 : 19)}
                    </text>
                    {#if health(n)}<circle class="hdot {health(n)}" cx={n.w - 40} cy={n.h / 2} r="3.4" />{/if}
                    <text class="cnt mono" x={n.w - 11} y={n.h / 2 + 4.5} text-anchor="end">{n.count}</text>
                  </g>
                {/each}
              </g>
            </svg>
          </div>
          <!-- keyboard-equivalent node buttons (#133 a11y) -->
          <div class="flow-kbd" aria-label={t(lang, 'flowKeyboardNodes')}>
            {#each layout.nodes.filter((n) => n.kind !== 'ai') as n (n.id)}
              <button class="sm ghost" aria-pressed={focus === n.id} onclick={() => toggleFocus(n.id)}>
                {n.agg ? `${tierLabel(n.tier)} ×${n.agg}` : (n.label || n.id)}<span class="mono"> · {n.count}</span>
              </button>
            {/each}
          </div>
        {/if}

        <footer class="flow-foot muted">
          <span class="lg"><i style="background:{C.info}"></i>{tierLabel('sources')} → <i style="background:var(--accent)"></i>{tierLabel('rules')} → <i style="background:{C.ok}"></i>{tierLabel('channels')}</span>
          <span class="lg"><i class="line"></i>{t(lang, 'flowLegendPlain')} · <i class="line dashed"></i>{t(lang, 'flowLegendEsc')}</span>
          <span class="lg"><i style="background:{C.bad}"></i>{t(lang, 'failed')}</span>
          <span class="lg ai-leg" title={t(lang, 'flowAI')}>{t(lang, 'flowAI')}</span>
          <span class="lg ingress" title={countScope + ' · ' + t(lang, 'flowHistoryHint')}>{tf(lang, 'flowIngressSummary', {
            tokens: tokens.length, sources: configuredSources, extra: unconfiguredSources,
          })}</span>
          {#if stats?.pruned_sources}
            <span class="lg" title={tf(lang, 'flowPrunedTitle', { days: 30 })}>{tf(lang, 'flowPruned', { n: stats.pruned_sources })}</span>
          {/if}
          <span class="spacer"></span>
          {#if focus && onopennotif}
            <button class="sm ghost" onclick={() => drillLatest(layout.byId.get(focus))}><Icon name="activity" size={12} /> {t(lang, 'traceOpen')}</button>
          {/if}
          {#if lastEvent}
            {#key lastEvent.at}
              <span class="mono last"><i class="dot {lastEvent.tone}"></i>{t(lang, 'flowLast')} {new Date(lastEvent.at).toTimeString().slice(0, 8)} · {lastEvent.from}{#if lastEvent.to} → {lastEvent.to}{/if}{#if lastEvent.kind !== 's2r' && lastEvent.status} · {deliveryLabel(lang, lastEvent.status)}{/if}</span>
            {/key}
          {:else}
            <span>{t(lang, 'flowFocusHint')}</span>
          {/if}
        </footer>
      {/if}
    </div>
  {/if}
</section>
