<script>
  import { api, endSession, appBase } from '../lib/api.js';
  import { t, tf } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { parseHeaders, formatHeaders } from '../lib/headers.js';
  import { sortedStringify } from '../lib/editSnap.js';
  import Modal from '../components/Modal.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';
  import { enrichPresets } from '../lib/enrichPresets.js';
  import ClusterCard from '../components/ClusterCard.svelte';

  let { lang = 'zh-CN' } = $props();

  let ai = $state({ daily_budget: 100, cache_ttl_seconds: 600, decision: {}, providers: [] });
  let aiStatus = $state(null); // /api/v1/ai/status snapshot (ADR-032)
  let tokens = $state([]);
  let editToken = $state(null);   // create/edit-modal state
  let revealed = $state(null);    // full token + URLs (create-time once / row reveal)
  let otel = $state(null);
  let render = $state(null);
  let retention = $state(null);
  let healthchk = $state(null);   // channel probe cadence (P0-2)
  let digest = $state(null);      // daily summary (P0-3)
  let channelsList = $state([]);  // for the digest channel picker
  let editPwd = $state(null);      // change-password modal
  let enrich = $state([]);
  let loaded = $state(false);
  let saving = $state(false);
  let needRestart = $state(false);
  let editProvider = $state(null);   // aiProviderDTO under edit
  let editService = $state(null);    // enrichDTO under edit (+ headersText)
  let confirmDel = $state(null);     // {kind:'provider'|'service', name}
  let modalSnap = '';                // open-time snapshot → Modal discard guard
  let tab = $state('overview');      // sectioned page: overview | ai | ingest | system

  async function load() {
    try {
      const [s, st, toks, t, r, rt, hc, dg, chs] = await Promise.all([
        api.getAISettings(), api.getAIStatus().catch(() => null), api.listIngestTokens().catch(() => null),
        api.getTelemetrySettings().catch(() => null),
        api.getRenderSettings().catch(() => null), api.getRetentionSettings().catch(() => null),
        api.getHealthCheckSettings().catch(() => null),
        api.getDigestSettings().catch(() => null), api.listChannels().catch(() => null),
      ]);
      aiStatus = st;
      tokens = toks?.tokens ?? [];
      otel = t ?? { enabled: false, endpoint: '', protocol: 'grpc', insecure: true, headers: {}, sample_ratio: 1 };
      otel._headersText = formatHeaders(otel.headers ?? {});
      render = r ?? { default_lang: 'zh-CN', timezone: 'Asia/Shanghai' };
      retention = rt ?? { events: '30d', notifications: '90d', deliveries: '30d', stale_sources: '30d' };
      healthchk = hc ?? { enabled: false, interval_seconds: 21600, timeout_seconds: 10 };
      digest = dg ?? { enabled: false, hour: 8, channels: [], min_count: 1 };
      digest.channels = digest.channels ?? [];  // unconfigured digest GETs back channels:null
      channelsList = (chs?.channels ?? []).map((c) => c.Name);
      ai = { daily_budget: 100, cache_ttl_seconds: 600, breaker_failure_threshold: 3, breaker_cooldown_seconds: 60, decision: {}, ...s.ai };
      if (!ai.decision) ai.decision = {};
      if (!ai.providers) ai.providers = [];
      if (!ai.gates) ai.gates = { enabled: false, shadow: true, suppress: false, aggregate: false, dispatch: false, min_confidence: 0.8 };
      if (!ai.rewrite) ai.rewrite = { enabled: false, instructions: '' };
      enrich = s.enrich ?? [];
    } catch (e) { toast.bad(e.message); }
    finally { loaded = true; } // even on error: stop the skeleton (toast explains)
  }

  // Modal openers all capture an open-time snapshot so Modal's dirty
  // guard can intercept Esc / overlay / X instead of losing input.
  function startProvider() {
    editProvider = { name: '', base_url: '', api_key: '', model: '', timeout_seconds: 2, lang: 'zh-CN' };
    modalSnap = sortedStringify(editProvider);
  }
  function editP(p) { editProvider = { ...p }; modalSnap = sortedStringify(editProvider); }

  function startService() {
    editService = { name: '', url: '', headersText: '', timeout_seconds: 10, stage: '' };
    modalSnap = sortedStringify(editService);
  }
  // Prefill from a known-bridge preset (ai-roadmap vision-bridge): the
  // operator fills the instance URL/credentials — presets carry no hosts.
  function startServicePreset(presetId) {
    const p = enrichPresets.find((x) => x.id === presetId);
    if (!p) return;
    editService = {
      name: p.name, url: p.urlHint, headersText: p.headersHint ?? '',
      timeout_seconds: p.timeoutSeconds, stage: p.stage,
    };
    modalSnap = sortedStringify(editService);
  }
  function editS(s) {
    editService = { ...s, headersText: formatHeaders(s.headers ?? {}) };
    modalSnap = sortedStringify(editService);
  }

  // dirty check for whichever edit modal is open (single-modal-at-a-time)
  function modalDirty() {
    if (editPwd) return sortedStringify(editPwd) !== modalSnap;
    if (editToken) return sortedStringify(editToken) !== modalSnap;
    if (editProvider) return sortedStringify(editProvider) !== modalSnap;
    if (editService) return sortedStringify(editService) !== modalSnap;
    return false;
  }

  // persistAI: single write path for AI settings + enrich services —
  // used by the global save AND by immediate provider/service ops.
  async function persistAI() {
    const r = await api.putAISettings({ ai, enrich });
    needRestart = !!r.restart_required;
    return r;
  }

  async function save() {
    saving = true;
    try {
      await persistAI();
      toast.ok(t(lang, 'settingsSaved'));
      await load();
    } catch (e) { toast.bad(e.message); }
    finally { saving = false; }
  }

  // Delete persists immediately: the old code only filtered the in-memory
  // array while toasting "deleted" — a reload brought it right back (P0).
  async function doDelete() {
    const snap = { ai: JSON.stringify(ai), enrich: JSON.stringify(enrich) };
    const kind = confirmDel?.kind;
    const name = confirmDel?.name;
    confirmDel = null;
    if (kind === 'provider') {
      ai.providers = ai.providers.filter((p) => p.name !== name);
    } else {
      enrich = enrich.filter((s) => s.name !== name);
    }
    try {
      await persistAI();
      toast.info(t(lang, 'deleted'));
    } catch (e) {
      // rollback to the pre-delete state so the list never lies
      ai = JSON.parse(snap.ai);
      enrich = JSON.parse(snap.enrich);
      toast.bad(e.message);
    }
  }

  // Provider / service create-edit persists immediately too — the old
  // modal only mutated memory, so "confirm" silently needed a second
  // trip through the global Save (and was lost on reload if skipped).
  async function saveProvider() {
    if (!editProvider.name.trim() || !editProvider.base_url.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    const snap = JSON.stringify(ai);
    const exists = ai.providers.some((p) => p.name === editProvider.name);
    ai.providers = exists
      ? ai.providers.map((p) => (p.name === editProvider.name ? editProvider : p))
      : [...ai.providers, editProvider];
    try {
      await persistAI();
      editProvider = null;
      toast.ok(t(lang, 'settingsSaved'));
    } catch (e) {
      ai = JSON.parse(snap);
      toast.bad(e.message);
    }
  }

  async function saveService() {
    if (!editService.name.trim() || !editService.url.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    const snap = JSON.stringify(enrich);
    const item = {
      name: editService.name, url: editService.url,
      headers: parseHeaders(editService.headersText),
      timeout_seconds: editService.timeout_seconds, stage: editService.stage,
    };
    const exists = enrich.some((s) => s.name === item.name);
    enrich = exists ? enrich.map((s) => (s.name === item.name ? item : s)) : [...enrich, item];
    try {
      await persistAI();
      editService = null;
      toast.ok(t(lang, 'settingsSaved'));
    } catch (e) {
      enrich = JSON.parse(snap);
      toast.bad(e.message);
    }
  }

  async function saveSection(kind) {
    try {
      let r;
      if (kind === 'otel') {
        const headers = parseHeaders(otel._headersText);
        r = await api.putTelemetrySettings({ ...otel, headers, });
        otel._headersText = '';
        await load();
      } else if (kind === 'healthchk') { r = await api.putHealthCheckSettings(healthchk); }
      else if (kind === 'digest') { r = await api.putDigestSettings(digest); }
      else if (kind === 'render') { r = await api.putRenderSettings(render); }
      else if (kind === 'retention') { r = await api.putRetentionSettings(retention); }
      if (r?.restart_required) toast.ok(t(lang, 'restartHintShort'));
      else toast.ok(t(lang, 'settingsSaved'));
    } catch (e) { toast.bad(e.message); }
  }

  // open-time snapshots for the two simple modals (password / token)
  function openPwd() { editPwd = { current: '', next: '', confirm: '' }; modalSnap = sortedStringify(editPwd); }
  // The nine payload shapes /hook/{token} can decode (internal/ingest/protocol),
  // split by how they can share one URL:
  //  - MULTI_PROTOCOLS feature-detect without collisions → lit-up tag toggles
  //  - wecom/dingtalk minimal text is byte-identical → a radio pair, one or none
  const MULTI_PROTOCOLS = ['webhook', 'alertmanager', 'grafana', 'pagerduty', 'simple', 'bark', 'feishu'];
  const ROBOT_PROTOCOLS = ['wecom', 'dingtalk'];
  function openToken() {
    editToken = { name: '', default_source: '', token: '', protocols: ['webhook'], heartbeat_timeout_s: 0, bot_secret: '', has_bot_secret: false, clear_bot_secret: false };
    modalSnap = sortedStringify(editToken);
  }
  // edit an existing token's metadata (name / source / protocols / bot
  // secret / heartbeat timeout); the token value itself is immutable by
  // design — rotate via recreate. bot_secret stays out of the editable
  // snapshot: an untouched field must not silently clear a configured
  // secret, so saveToken omits it from the PUT body unless the user typed
  // a replacement or ticked clear. An empty stored protocol set is the
  // legacy "every protocol" — display the full list for editing.
  function editTokenRow(tk) {
    editToken = {
      id: tk.id, name: tk.name, default_source: tk.default_source || '',
      token: '', protocols: tokenProtocols(tk),
      heartbeat_timeout_s: tk.heartbeat?.timeout_s ?? 0,
      bot_secret: '', has_bot_secret: !!tk.has_bot_secret, clear_bot_secret: false,
    };
    // a legacy dual-enabled wecom+dingtalk row displays as wecom (the
    // hook's default resolution) — converge the in-memory set to match,
    // so a passive save doesn't keep the impossible double enablement.
    // Legacy nil rows (hand-edited, "every protocol") stay untouched.
    if (tk.protocols?.length) setRobotPick(robotPick());
    modalSnap = sortedStringify(editToken);
  }
  // legacy rows (pre-migration-014) store no protocol set = everything on
  function tokenProtocols(tk) {
    return tk.protocols?.length ? tk.protocols : [...MULTI_PROTOCOLS, ...ROBOT_PROTOCOLS];
  }
  function toggleProtocol(p) {
    editToken.protocols = editToken.protocols.includes(p)
      ? editToken.protocols.filter((x) => x !== p)
      : [...editToken.protocols, p];
  }
  // the wecom/dingtalk radio pair derives from and writes back into the
  // flat protocol set; a legacy token that enabled BOTH displays wecom
  // (the hook's default resolution) and saving converges the set
  function robotPick() {
    if (editToken.protocols.includes('wecom')) return 'wecom';
    if (editToken.protocols.includes('dingtalk')) return 'dingtalk';
    return '';
  }
  function setRobotPick(p) {
    const rest = editToken.protocols.filter((x) => x !== 'wecom' && x !== 'dingtalk');
    editToken.protocols = p ? [...rest, p] : rest;
  }
  // ── ingest URLs: the addresses pasted into senders ─────────
  // One universal hook URL decodes every enabled protocol.
  function hookUrlOf(token) { return `${appBase()}hook/${encodeURIComponent(token)}`; }
  function internalUrlOf(token) { return `${appBase()}api/ingest/webhook/${encodeURIComponent(token)}`; }
  function heartbeatUrlOf(token) { return `${appBase()}api/ingest/heartbeat/${encodeURIComponent(token)}`; }
  // navigator.clipboard exists only in secure contexts — the typical
  // self-hosted deployment is plain http, where the optional chain used to
  // silently no-op while the toast claimed success. Fall back to the legacy
  // execCommand path (synchronous: it needs the click's user gesture) and
  // report honestly.
  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(
        () => toast.ok(t(lang, 'copied')),
        () => toast.bad(t(lang, 'copyFail')),
      );
      return;
    }
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* deprecated but the only insecure-context path */ }
    ta.remove();
    if (ok) toast.ok(t(lang, 'copied'));
    else toast.bad(t(lang, 'copyFail'));
  }
  // Create-time one-shot reveal: the fresh token + its URLs, shown once.
  // Row-level "show URLs" resolves the full value through the JWT-gated
  // reveal endpoint (in practice the seeded default mibee token, which
  // has no create moment left).
  function revealCreated(tk, protocols) {
    revealed = { token: tk.token, protocols: protocols?.length ? protocols : [...MULTI_PROTOCOLS, ...ROBOT_PROTOCOLS], heartbeat: false, once: true };
  }
  async function showUrls(tk) {
    try {
      const r = await api.revealIngestToken(tk.id);
      revealed = { token: r.token, protocols: tokenProtocols(tk), heartbeat: (tk.heartbeat?.timeout_s ?? 0) > 0, once: false };
    } catch (e) { toast.bad(e.message); }
  }
  function toggleDigestChannel(name) {
    digest.channels = digest.channels.includes(name)
      ? digest.channels.filter((n) => n !== name)
      : [...digest.channels, name];
  }
  async function testDigestNow() {
    try {
      await api.putDigestSettings(digest); // save first so the runner sees current targets
      const res = await api.testDigest();
      if (res?.status === 'sent') toast.ok(t(lang, 'digestTestSent'));
      else toast.info(tf(lang, `digestTestSkipped_${res?.reason || 'error'}`, { n: res?.notifications ?? 0 }));
    } catch (e) { toast.bad(e.message); }
  }

  // heartbeat chip state for a token row ("" = not monitored)
  function hbState(tk) {
    const hb = tk.heartbeat;
    if (!hb || !hb.timeout_s) return '';
    if (hb.state === 'alerted') return 'alerted';
    if (!hb.last_beat_ms) return 'never';
    return 'ok';
  }

  async function submitPassword() {
    try {
      await api.changePassword(editPwd.current, editPwd.next);
      editPwd = null;
      toast.ok(t(lang, 'passwordChanged'));
      // Server invalidates every session on a password change: end ours
      // in-app (token cleared + shell drops to Login). Never
      // location.assign('/') — under the fnOS gateway prefix that
      // escapes the app path and lands on a white screen.
      endSession('password');
    } catch (e) { toast.bad(e.message); }
  }

  async function saveToken() {
    try {
      const body = {
        name: editToken.name, default_source: editToken.default_source,
        protocols: editToken.protocols,
        heartbeat_timeout_s: Number(editToken.heartbeat_timeout_s) || 0,
      };
      if (editToken.id) {
        // bot_secret rides along only when the user typed a replacement or
        // ticked clear — an untouched field keeps the configured secret.
        if (editToken.clear_bot_secret) body.bot_secret = '';
        else if (editToken.bot_secret) body.bot_secret = editToken.bot_secret;
        await api.updateIngestToken(editToken.id, body);
      } else {
        const tk = await api.createIngestToken({ ...body, token: editToken.token || '', bot_secret: editToken.bot_secret || '' });
        revealCreated(tk, body.protocols);
      }
      editToken = null;
      toast.ok(t(lang, 'saved'));
      await load();
    } catch (e) { toast.bad(e.message); }
  }
  async function delToken(id) {
    try {
      await api.deleteIngestToken(id);
      toast.info(t(lang, 'deleted'));
      await load();
    } catch (e) { toast.bad(e.message); }
  }

  const providerCount = $derived(ai.providers?.length ?? 0);

  function aiStateClass(a) {
    switch (a?.state) {
      case 'ok': return 'var(--ok, #4caf50)';
      case 'degraded': return 'var(--warn)';
      case 'half_open': return 'var(--warn)';
      default: return 'var(--bad, #ff5252)';
    }
  }
  function aiStateLabel(a) {
    switch (a?.state) {
      case 'ok': return t(lang, 'aiStateOk');
      case 'degraded': return t(lang, 'aiStateDegraded');
      case 'half_open': return t(lang, 'aiStateHalfOpen');
      default: return t(lang, 'aiStateBreakerOpen');
    }
  }
  load();
</script>

<div class="page-head">
  <div>
    <h1><Icon name="sliders" size={19} /> {t(lang, 'settings')}</h1>
    <div class="sub">{t(lang, 'clusterSection')} · {t(lang, 'aiProviders')} · {t(lang, 'enrichServices')}</div>
  </div>
  <div class="row" style="gap:8px">
    <button onclick={openPwd}><Icon name="key" size={14} /> {t(lang, 'changePassword')}</button>
    <button class="primary" onclick={save} disabled={saving || !loaded}>
      {saving ? t(lang, 'loading') : t(lang, 'save')}
    </button>
  </div>
</div>

{#if needRestart}
  <div class="card" style="border-color:var(--warn);margin-bottom:14px">
    <span style="color:var(--warn)"><Icon name="clock" size={14} /></span> {t(lang, 'restartHint')}
  </div>
{/if}

<!-- sectioned page: four tabs instead of one endless scroll -->
<nav class="tabs" aria-label="settings sections">
  {#each [['overview', 'tabOverview'], ['ai', 'tabAI'], ['ingest', 'tabIngest'], ['system', 'tabSystem']] as [k, lk] (k)}
    <button class="tab" class:on={tab === k} onclick={() => (tab = k)} aria-current={tab === k ? 'page' : undefined}>
      {t(lang, lk)}
    </button>
  {/each}
</nav>

{#if !loaded}
  <div class="skel-list" aria-busy="true" aria-label={t(lang, 'loading')}>
    {#each Array(3) as _}
      <div class="skel skel-card" style="height:110px"></div>
    {/each}
  </div>
{:else if tab === 'overview'}
<!-- cluster / HA status (moved here from the former top-level page) -->
<ClusterCard {lang} />

<!-- AI runtime health (ADR-032) -->
{#if aiStatus?.analyzers?.length}
  <div class="card" style="margin-bottom:14px">
    <div class="row" style="justify-content:space-between">
      <div>
        <strong><Icon name="activity" size={15} /> {t(lang, 'aiHealth')}</strong>
        <p class="hint" style="margin:4px 0 0">{t(lang, 'aiHealthDesc')}</p>
      </div>
      <span class="chip">{t(lang, 'aiBudgetToday')}: {aiStatus.daily_budget > 0 ? `${aiStatus.tier2_used_today ?? 0}/${aiStatus.daily_budget}` : t(lang, 'aiTier2Off')}</span>
    </div>
    <div class="grid2" style="margin-top:12px">
      {#each aiStatus.analyzers as a (a.name)}
        <div class="item-card">
          <div class="head">
            <div class="ico" style="background:color-mix(in srgb, {aiStateClass(a)} 16%, transparent);color:{aiStateClass(a)}"><Icon name="bot" size={18} /></div>
            <div class="ttl">
              <div class="nm mono">{a.name}</div>
              <div class="ty" style="color:{aiStateClass(a)}">● {aiStateLabel(a)} · T{a.tier}</div>
            </div>
          </div>
          <div class="body">
            {#if a.consecutive_errors > 0}
              <span class="chip">{t(lang, 'aiConsecutiveFails')} ×{a.consecutive_errors}{#if a.last_reason} ({a.last_reason}){/if}</span>
            {/if}
            {#if a.breaker_opens > 0}<span class="chip">breaker ×{a.breaker_opens}</span>{/if}
          </div>
          {#if a.last_error}
            <div class="foot"><span class="muted mono" style="font-size:11px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title={a.last_error}>{a.last_error}</span></div>
          {/if}
        </div>
      {/each}
    </div>
  </div>
{/if}
{:else if tab === 'ai'}

<!-- L2 cloud providers -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="cloud" size={15} /> {t(lang, 'aiProviders')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'aiProvidersDesc')}</p>
    </div>
    <button onclick={startProvider}><Icon name="plus" size={14} /> {t(lang, 'newProvider')}</button>
  </div>
  {#if providerCount === 0}
    <p class="muted" style="margin:12px 0 0">{t(lang, 'aiOff')}</p>
  {:else}
    <div class="grid2" style="margin-top:12px">
      {#each ai.providers as p (p.name)}
        <div class="item-card">
          <div class="head">
            <div class="ico"><Icon name="cloud" size={18} /></div>
            <div class="ttl">
              <div class="nm">{p.name}</div>
              <div class="ty">{p.model || '—'}</div>
            </div>
          </div>
          <div class="body">
            <span class="chip mono">{p.base_url}</span>
            {#if p.lang}<span class="chip">{p.lang}</span>{/if}
          </div>
          <div class="foot">
            <span class="muted" style="font-size:11px;display:inline-flex;align-items:center;gap:4px"><Icon name="clock" size={12} /> {p.timeout_seconds || 2}s</span>
            <div class="right">
              <button class="sm" onclick={() => editP(p)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
              <button class="sm danger" onclick={() => (confirmDel = { kind: 'provider', name: p.name })}>{t(lang, 'delete')}</button>
            </div>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<!-- L1 local decision model -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="cpu" size={15} /> {t(lang, 'aiDecision')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'aiDecisionDesc')}</p>
    </div>
    <label class="toggle">
      <input type="checkbox" checked={!!ai.decision.enabled} onchange={(e) => (ai.decision.enabled = e.currentTarget.checked)} />
      <span class="knob"></span>
    </label>
  </div>
  {#if ai.decision.enabled}
    <div style="margin-top:8px; display:flex; gap:8px; align-items:center">
      <input type="checkbox" id="dec-embedded" checked={!!ai.decision.embedded} onchange={(e) => (ai.decision.embedded = e.currentTarget.checked)} />
      <label for="dec-embedded" class="lbl" style="margin:0">{t(lang, 'aiDecisionEmbedded')}</label>
    </div>
    {#if ai.decision.embedded}
      <div class="field-grid" style="margin-top:8px">
        <div>
          <label class="lbl" for="lf12">{t(lang, 'minConfidence')}</label>
          <input id="lf12" type="number" step="0.05" min="0" max="1" bind:value={ai.decision.min_confidence} placeholder="0.7" />
        </div>
      </div>
    {:else}
      <div class="field-grid" style="margin-top:8px">
        <div>
          <label class="lbl" for="lf13">{t(lang, 'baseUrl')}<span class="req">*</span></label>
          <input id="lf13" bind:value={ai.decision.base_url} placeholder="http://192.0.2.10:8000" />
        </div>
        <div>
          <label class="lbl" for="lf14">{t(lang, 'model')}</label>
          <input id="lf14" bind:value={ai.decision.model} placeholder="multilingual" />
        </div>
        <div>
          <label class="lbl" for="lf15">{t(lang, 'minConfidence')}</label>
          <input id="lf15" type="number" step="0.05" min="0" max="1" bind:value={ai.decision.min_confidence} placeholder="0.7" />
        </div>
        <div>
          <label class="lbl" for="lf16">{t(lang, 'timeoutSec')}</label>
          <input id="lf16" type="number" min="0" max="30" bind:value={ai.decision.timeout_seconds} placeholder="2" />
        </div>
      </div>
    {/if}
  {/if}
</div>

<!-- budget & cache -->
<div class="card" style="margin-bottom:14px">
  <strong><Icon name="gauge" size={15} /> {t(lang, 'budgetAndCache')}</strong>
  <div class="field-grid" style="margin-top:8px">
    <div>
      <label class="lbl" for="lf17">{t(lang, 'dailyBudget')}</label>
      <input id="lf17" type="number" min="0" bind:value={ai.daily_budget} />
      <p class="hint">{t(lang, 'dailyBudgetHint')}</p>
    </div>
    <div>
      <label class="lbl" for="lf18">{t(lang, 'cacheTtl')}</label>
      <input id="lf18" type="number" min="0" bind:value={ai.cache_ttl_seconds} />
    </div>
    <div>
      <label class="lbl" for="lf19">{t(lang, 'breakerThreshold')}</label>
      <input id="lf19" type="number" min="-1" max="10" bind:value={ai.breaker_failure_threshold} placeholder="3" />
    </div>
    <div>
      <label class="lbl" for="lf20">{t(lang, 'breakerCooldown')}</label>
      <input id="lf20" type="number" min="0" max="3600" bind:value={ai.breaker_cooldown_seconds} placeholder="60" />
    </div>
  </div>
</div>

<!-- annotate-tier text rewrite (ai-roadmap v0.2.x) — low risk, off by default -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="edit" size={15} /> {t(lang, 'aiRewriteTitle')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'aiRewriteDesc')}</p>
    </div>
    <label class="toggle" title={t(lang, 'aiRewriteTitle')}>
      <input type="checkbox" checked={!!ai.rewrite?.enabled} onchange={(e) => (ai.rewrite = { ...(ai.rewrite ?? {}), enabled: e.currentTarget.checked })} />
      <span class="knob"></span>
    </label>
  </div>
  {#if ai.rewrite?.enabled}
    <div style="margin-top:10px">
      <label class="lbl" for="rw-instr">{t(lang, 'aiRewriteInstructions')}</label>
      <p class="hint" style="margin:2px 0 6px">{t(lang, 'aiRewriteInstructionsHint')}</p>
      <textarea id="rw-instr" rows="3" bind:value={ai.rewrite.instructions} placeholder={t(lang, 'aiRewritePlaceholder')}></textarea>
    </div>
    <!-- per-channel tone overrides (#68): match by channel name or type -->
    <div style="margin-top:12px;padding-top:10px;border-top:1px dashed var(--line)">
      <div class="row" style="justify-content:space-between">
        <strong style="font-size:13px">{t(lang, 'aiRewriteStylesTitle')}</strong>
        <button class="sm" onclick={() => { ai.rewrite.styles = [...(ai.rewrite.styles ?? []), { name: '', type: '', instructions: '' }]; }}>
          <Icon name="plus" size={12} /> {t(lang, 'aiRewriteStyleAdd')}
        </button>
      </div>
      <p class="hint" style="margin:2px 0 6px">{t(lang, 'aiRewriteStylesHint')}</p>
      {#each ai.rewrite.styles ?? [] as st, i}
        <div style="display:grid;grid-template-columns:1fr 1fr 2fr auto;gap:6px;margin:6px 0;align-items:center">
          <input class="mono" style="font-size:12px" bind:value={st.name} placeholder={t(lang, 'aiRewriteStyleName')} aria-label={t(lang, 'aiRewriteStyleName')} />
          <input class="mono" style="font-size:12px" bind:value={st.type} placeholder={t(lang, 'aiRewriteStyleType')} aria-label={t(lang, 'aiRewriteStyleType')} />
          <input bind:value={st.instructions} placeholder={t(lang, 'aiRewriteStyleInstrPh')} aria-label={t(lang, 'aiRewriteStyleInstructions')} />
          <button class="sm danger" onclick={() => { ai.rewrite.styles = ai.rewrite.styles.filter((_, j) => j !== i); }} aria-label={t(lang, 'delete')}>
            <Icon name="trash" size={12} />
          </button>
        </div>
      {/each}
      {#if (ai.rewrite.styles ?? []).length === 0}
        <p class="muted" style="margin:4px 0 0">—</p>
      {/if}
    </div>
  {/if}
</div>

<!-- ADR-036 AI pipeline gates — HIGH RISK, all off by default -->
<div class="card" style="margin-bottom:14px;border-color:var(--bad)">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong style="color:var(--bad)"><Icon name="alert" size={15} /> {t(lang, 'aiGatesTitle')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'aiGatesDesc')}</p>
    </div>
    <label class="toggle" title={t(lang, 'aiGatesEnabled')}>
      <input type="checkbox" checked={!!ai.gates.enabled} onchange={(e) => (ai.gates.enabled = e.currentTarget.checked)} />
      <span class="knob"></span>
    </label>
  </div>
  <div class="ai-gates-risk" role="alert">
    <Icon name="alert" size={13} /> {t(lang, 'aiGatesRisk')}
  </div>
  {#if ai.gates.enabled}
    <div style="margin-top:10px">
      <label class="lbl" for="gate-shadow" style="color:var(--text)">{t(lang, 'aiGatesShadow')}</label>
      <p class="hint" style="margin:2px 0 6px">{t(lang, 'aiGatesShadowDesc')}</p>
      <input id="gate-shadow" type="checkbox" checked={!!ai.gates.shadow} onchange={(e) => (ai.gates.shadow = e.currentTarget.checked)} />
    </div>
    <div style="margin-top:14px;display:flex;flex-direction:column;gap:12px">
      <div class="ai-gate-row">
        <div style="flex:1">
          <strong>{t(lang, 'aiGateSuppress')}</strong>
          <p class="hint" style="margin:2px 0 0;color:var(--bad)">{t(lang, 'aiGateSuppressRisk')}</p>
        </div>
        <label class="toggle"><input type="checkbox" checked={!!ai.gates.suppress} onchange={(e) => (ai.gates.suppress = e.currentTarget.checked)} /><span class="knob"></span></label>
      </div>
      <div class="ai-gate-row">
        <div style="flex:1">
          <strong>{t(lang, 'aiGateAggregate')}</strong>
          <p class="hint" style="margin:2px 0 0;color:var(--bad)">{t(lang, 'aiGateAggregateRisk')}</p>
        </div>
        <label class="toggle"><input type="checkbox" checked={!!ai.gates.aggregate} onchange={(e) => (ai.gates.aggregate = e.currentTarget.checked)} /><span class="knob"></span></label>
      </div>
      <div class="ai-gate-row">
        <div style="flex:1">
          <strong>{t(lang, 'aiGateDispatch')}</strong>
          <p class="hint" style="margin:2px 0 0;color:var(--warn)">{t(lang, 'aiGateDispatchRisk')}</p>
        </div>
        <label class="toggle"><input type="checkbox" checked={!!ai.gates.dispatch} onchange={(e) => (ai.gates.dispatch = e.currentTarget.checked)} /><span class="knob"></span></label>
      </div>
      <div>
        <label class="lbl" for="gate-conf">{t(lang, 'aiGatesMinConf')}</label>
        <input id="gate-conf" type="number" step="0.05" min="0.5" max="1" bind:value={ai.gates.min_confidence} placeholder="0.8" style="max-width:160px" />
      </div>
    </div>
  {/if}
</div>
{:else if tab === 'ingest'}

<!-- observability / otel (ADR-035) -->
{#if otel}
  <div class="card" style="margin-bottom:14px">
    <div class="row" style="justify-content:space-between">
      <div>
        <strong><Icon name="eye" size={15} /> {t(lang, 'observability')}</strong>
        <p class="hint" style="margin:4px 0 0">{t(lang, 'observabilityDesc')}</p>
      </div>
      <div class="row" style="gap:10px;align-items:center">
        <label class="toggle">
          <input type="checkbox" checked={otel.enabled} onchange={(e) => (otel.enabled = e.currentTarget.checked)} />
          <span class="knob"></span>
        </label>
        <button onclick={() => saveSection('otel')}>{t(lang, 'saveSection')}</button>
      </div>
    </div>
    {#if otel.enabled}
      <div class="field-grid" style="margin-top:10px">
        <div>
          <label class="lbl" for="lf21">{t(lang, 'otelEndpoint')}</label>
          <input id="lf21" bind:value={otel.endpoint} placeholder="otel-collector:4317" />
        </div>
        <div>
          <label class="lbl" for="lf22">{t(lang, 'otelProtocol')}</label>
          <select id="lf22" bind:value={otel.protocol}>
            <option value="grpc">grpc</option>
            <option value="http">http</option>
          </select>
        </div>
        <div>
          <label class="lbl" for="lf23">{t(lang, 'sampleRatio')}</label>
          <input id="lf23" type="number" step="0.05" min="0" max="1" bind:value={otel.sample_ratio} />
        </div>
        <div style="display:flex;align-items:end;gap:8px;padding-bottom:6px">
          <input type="checkbox" id="otel-insecure" checked={otel.insecure} onchange={(e) => (otel.insecure = e.currentTarget.checked)} />
          <label for="otel-insecure" class="lbl" style="margin:0">{t(lang, 'otelInsecure')}</label>
        </div>
      </div>
      <label class="lbl" for="lf24">{t(lang, 'otelHeaders')}</label>
      <textarea id="lf24" class="code" rows="2" bind:value={otel._headersText} placeholder="Authorization: Bearer ***"></textarea>
      <p class="hint">{t(lang, 'maskHint')}</p>
    {/if}
  </div>
{/if}

{#snippet urlRow(label, value)}
  <div class="row" style="align-items:center;gap:6px;margin:6px 0 0">
    <span class="chip mono" style="flex:none">{label}</span>
    <code class="mono" style="flex:1;word-break:break-all;font-size:11px">{value}</code>
    <button class="sm" onclick={() => copyText(value)} aria-label="copy" title={t(lang, 'copied')}><Icon name="copy" size={12} /></button>
  </div>
{/snippet}

<!-- ingest tokens (ADR-034): one universal hook URL per token,
     protocol set gated -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="key" size={15} /> {t(lang, 'ingestTokens')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'ingestTokensDesc')}</p>
      <p class="hint" style="margin:2px 0 0;color:var(--warn)"><Icon name="shield" size={12} /> {t(lang, 'tokenSecurityHint')}</p>
    </div>
    <button onclick={openToken}><Icon name="plus" size={14} /> {t(lang, 'newToken')}</button>
  </div>
  {#if tokens.length === 0}
    <p class="muted" style="margin:12px 0 0">—</p>
  {:else}
    <div class="grid2" style="margin-top:12px">
      {#each tokens as tk (tk.id)}
        <div class="item-card">
          <div class="head">
            <div class="ico"><Icon name="key" size={18} /></div>
            <div class="ttl">
              <div class="nm">{tk.name}</div>
              <div class="ty mono">{tk.token}</div>
            </div>
          </div>
          <div class="foot">
            <span class="chip">{tk.default_source || 'custom'}</span>
            {#if hbState(tk)}
              <span class="chip hbc-{hbState(tk)}" title="{t(lang, 'lastBeatAt')}: {tk.heartbeat.last_beat_ms ? new Date(tk.heartbeat.last_beat_ms).toLocaleString() : t(lang, 'hbNever')}">
                <Icon name="activity" size={11} />
                {t(lang, hbState(tk) === 'alerted' ? 'hbAlerted' : hbState(tk) === 'never' ? 'hbNever' : 'hbOk')} · {tk.heartbeat.timeout_s}s
              </span>
            {/if}
            <div class="right">
              <button class="sm" onclick={() => showUrls(tk)}><Icon name="link" size={12} /> {t(lang, 'showUrls')}</button>
              <button class="sm" onclick={() => editTokenRow(tk)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
              <button class="sm danger" onclick={() => delToken(tk.id)}><Icon name="trash" size={12} /> {t(lang, 'delete')}</button>
            </div>
          </div>
          <div style="margin-top:10px;padding-top:10px;border-top:1px dashed var(--line);display:flex;flex-wrap:wrap;gap:4px">
            {#each tokenProtocols(tk) as p (p)}
              <span class="chip mono">{p}</span>
            {/each}
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

{#if revealed}
  {@const r = revealed}
  <div class="card" style="border-color:var(--warn);margin-bottom:14px">
    <strong style="display:inline-flex;align-items:center;gap:6px;color:var(--warn)">
      <Icon name="alert" size={15} /> {t(lang, 'revealTitle')}
    </strong>
    <p class="hint" style="margin:4px 0 0">
      <Icon name="inbox" size={12} /> {t(lang, 'hookUrl')}
      — <span style="word-break:break-all">{t(lang, 'hookUrlHint')}</span>
    </p>
    {@render urlRow(t(lang, 'hookUrl'), hookUrlOf(r.token))}
    {#if r.protocols.includes('webhook')}
      <p class="hint" style="margin:8px 0 0"><Icon name="key" size={12} /> {t(lang, 'internalUrl')} — <span>{t(lang, 'internalUrlHint')}</span></p>
      {@render urlRow(t(lang, 'internalUrl'), internalUrlOf(r.token))}
    {/if}
    {#if r.heartbeat}
      {@render urlRow('heartbeat', heartbeatUrlOf(r.token))}
    {/if}
    {#if r.once}
      <p class="hint" style="margin:8px 0 0;color:var(--warn)"><Icon name="alert" size={12} /> {t(lang, 'tokenOnceHint')}</p>
    {/if}
    {@render urlRow('token', r.token)}
    <div class="row" style="margin-top:10px">
      <button class="sm" onclick={() => (revealed = null)}>{t(lang, 'close')}</button>
    </div>
  </div>
{/if}
{:else if tab === 'system'}
<!-- both cards bind to load()-fetched state; rendering them before load
     settles would throw on the null bind and abort the whole tab block
     (same reason the render/retention cards below are gated) -->
{#if digest}
<!-- daily digest (P0-3): yesterday aggregated straight to channels -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="mail" size={15} /> {t(lang, 'digestTitle')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'digestDesc')}</p>
    </div>
    <div class="row">
      <button onclick={testDigestNow} title={t(lang, 'digestTestHint')}><Icon name="send" size={13} /> {t(lang, 'digestTest')}</button>
      <button onclick={() => saveSection('digest')}>{t(lang, 'saveSection')}</button>
    </div>
  </div>
  <div class="field-grid" style="margin-top:10px">
    <div>
      <label class="lbl" for="lf-dg-on">{t(lang, 'digestEnabled')}</label>
      <label class="toggle" id="lf-dg-on" style="margin-top:6px">
        <input type="checkbox" checked={digest?.enabled} onchange={(e) => (digest.enabled = e.currentTarget.checked)} />
        <span class="knob"></span>
      </label>
    </div>
    <div>
      <label class="lbl" for="lf-dg-hour">{t(lang, 'digestHour')}</label>
      <input id="lf-dg-hour" type="number" min="0" max="23" bind:value={digest.hour} />
    </div>
    <div>
      <label class="lbl" for="lf-dg-min">{t(lang, 'digestMinCount')}</label>
      <input id="lf-dg-min" type="number" min="0" max="1000" bind:value={digest.min_count} />
    </div>
  </div>
  <p class="lbl" id="lbl-dg-ch" style="margin-top:10px">{t(lang, 'digestChannels')}</p>
  <div class="pick" role="group" aria-labelledby="lbl-dg-ch">
    {#each channelsList as ch}
      <label class="pk" class:on={digest.channels.includes(ch)}>
        <input type="checkbox" checked={digest.channels.includes(ch)} onchange={() => toggleDigestChannel(ch)} />
        {ch}
      </label>
    {/each}
  </div>
</div>
{/if}

{#if healthchk}
<!-- channel health probe (P0-2): strictly opt-in — every probe messages
     all enabled channels, so the cadence floor is enforced server-side -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="activity" size={15} /> {t(lang, 'channelCheckTitle')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'channelCheckDesc')}</p>
      <p class="hint" style="margin:2px 0 0;color:var(--warn)"><Icon name="alert" size={12} /> {t(lang, 'channelCheckWarn')}</p>
    </div>
    <button onclick={() => saveSection('healthchk')}>{t(lang, 'saveSection')}</button>
  </div>
  <div class="field-grid" style="margin-top:10px">
    <div>
      <label class="lbl" for="lf-hc-on">{t(lang, 'channelCheckEnabled')}</label>
      <label class="toggle" id="lf-hc-on" style="margin-top:6px">
        <input type="checkbox" checked={healthchk?.enabled} onchange={(e) => (healthchk.enabled = e.currentTarget.checked)} />
        <span class="knob"></span>
      </label>
    </div>
    <div>
      <label class="lbl" for="lf-hc-iv">{t(lang, 'channelCheckInterval')}</label>
      <input id="lf-hc-iv" type="number" min="300" max="604800" bind:value={healthchk.interval_seconds} />
    </div>
    <div>
      <label class="lbl" for="lf-hc-to">{t(lang, 'channelCheckTimeout')}</label>
      <input id="lf-hc-to" type="number" min="1" max="60" bind:value={healthchk.timeout_seconds} />
    </div>
  </div>
</div>
{/if}

<!-- render & retention (ADR-035) -->
{#if render && retention}
  <div class="card" style="margin-bottom:14px">
    <div class="row" style="justify-content:space-between">
      <div>
        <strong><Icon name="database" size={15} /> {t(lang, 'renderRetention')}</strong>
        <p class="hint" style="margin:4px 0 0">{t(lang, 'renderRetentionDesc')}</p>
      </div>
      <button onclick={() => { saveSection('render'); saveSection('retention'); }}>{t(lang, 'saveSection')}</button>
    </div>
    <div class="field-grid" style="margin-top:10px">
      <div>
        <label class="lbl" for="lf25">{t(lang, 'promptLang')}</label>
        <select id="lf25" bind:value={render.default_lang}>
          <option value="zh-CN">zh-CN</option>
          <option value="en-US">en-US</option>
        </select>
      </div>
      <div>
        <label class="lbl" for="lf26">{t(lang, 'timezoneLabel')}</label>
        <input id="lf26" bind:value={render.timezone} placeholder="Asia/Shanghai" />
      </div>
      <div>
        <label class="lbl" for="lf27">{t(lang, 'retentionEvents')}</label>
        <input id="lf27" bind:value={retention.events} placeholder="30d" />
      </div>
      <div>
        <label class="lbl" for="lf28">{t(lang, 'retentionNotifications')}</label>
        <input id="lf28" bind:value={retention.notifications} placeholder="90d" />
      </div>
      <div>
        <label class="lbl" for="lf29">{t(lang, 'retentionDeliveries')}</label>
        <input id="lf29" bind:value={retention.deliveries} placeholder="30d" />
      </div>
      <div>
        <label class="lbl" for="lf30">{t(lang, 'retentionStaleSources')}</label>
        <input id="lf30" bind:value={retention.stale_sources} placeholder="30d" />
      </div>
    </div>
    <p class="hint" style="margin:6px 0 0">{t(lang, 'retentionStaleSourcesHint')}</p>
  </div>
{/if}

<!-- enrich endpoints -->
<div class="card" style="margin-bottom:14px">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="plug" size={15} /> {t(lang, 'enrichServices')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'enrichDesc')}</p>
    </div>
    <div class="row" style="gap:8px">
      <select aria-label={t(lang, 'fromPreset')} onchange={(e) => { if (e.currentTarget.value) { startServicePreset(e.currentTarget.value); e.currentTarget.value = ''; } }} style="max-width:190px">
        <option value="">{t(lang, 'fromPreset')}</option>
        {#each enrichPresets as p (p.id)}
          <option value={p.id}>{t(lang, 'preset_' + p.id)}</option>
        {/each}
      </select>
      <button onclick={startService}><Icon name="plus" size={14} /> {t(lang, 'newService')}</button>
    </div>
  </div>
  {#if (enrich ?? []).length === 0}
    <p class="muted" style="margin:12px 0 0">—</p>
  {:else}
    <div class="grid2" style="margin-top:12px">
      {#each enrich as s (s.name)}
        <div class="item-card">
          <div class="head">
            <div class="ico"><Icon name="plug" size={18} /></div>
            <div class="ttl">
              <div class="nm">{s.name}</div>
              <div class="ty mono">{s.url}</div>
            </div>
          </div>
          <div class="foot">
            <span class="muted" style="font-size:11px;display:inline-flex;align-items:center;gap:4px"><Icon name="clock" size={12} /> {s.timeout_seconds || 10}s{#if s.stage} · {s.stage}{/if}</span>
            <div class="right">
              <button class="sm" onclick={() => editS(s)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
              <button class="sm danger" onclick={() => (confirmDel = { kind: 'service', name: s.name })}>{t(lang, 'delete')}</button>
            </div>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>
{/if}

{#if editPwd}
  <Modal title={t(lang, 'changePassword')} onclose={() => (editPwd = null)} dirty={modalDirty} {lang}>
    <label class="lbl" for="lf30">{t(lang, 'currentPassword')}</label>
    <input id="lf30" type="password" bind:value={editPwd.current} autocomplete="current-password" />
    <label class="lbl" for="lf31">{t(lang, 'newPassword')}</label>
    <input id="lf31" type="password" bind:value={editPwd.next} autocomplete="new-password" />
    {#if editPwd.next && editPwd.next !== editPwd.confirm}<p class="hint" style="color:var(--bad)">{t(lang, 'pwdMismatch')}</p>{/if}
    <label class="lbl" for="lf32">{t(lang, 'confirmNewPassword')}</label>
    <input id="lf32" type="password" bind:value={editPwd.confirm} autocomplete="new-password" />
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" disabled={!editPwd.current || !editPwd.next || editPwd.next !== editPwd.confirm} onclick={submitPassword}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}

{#if editToken}
  <Modal title={t(lang, editToken.id ? 'editTokenTitle' : 'newToken')} onclose={() => (editToken = null)} dirty={modalDirty} {lang}>
    <label class="lbl" for="lf33">{t(lang, 'tokenName')}</label>
    <input id="lf33" bind:value={editToken.name} placeholder="steward / nvr / zabbix…" />
    <label class="lbl" for="lf34">{t(lang, 'defaultSource')}</label>
    <input id="lf34" bind:value={editToken.default_source} placeholder={t(lang, 'tokenSourcePh')} />
    <label class="lbl" style="margin-top:8px">{t(lang, 'protocols')}</label>
    <!-- lit-up tag toggles: protocols that feature-detect without
         collisions all ride the one /hook URL together -->
    <div class="pick" role="group" aria-label={t(lang, 'protocols')}>
      {#each MULTI_PROTOCOLS as p (p)}
        <label class="pk" class:on={editToken.protocols.includes(p)}>
          <input type="checkbox" checked={editToken.protocols.includes(p)} onchange={() => toggleProtocol(p)} />
          {p}
        </label>
      {/each}
    </div>
    <!-- radio pair: wecom/dingtalk minimal text is byte-identical, so the
         two cannot ride the same URL unpinned — one, or neither -->
    <label class="lbl" style="margin-top:8px">{t(lang, 'robotProtocols')}</label>
    <div class="row" role="radiogroup" aria-label={t(lang, 'robotProtocols')} style="gap:14px;margin:4px 0 0">
      {#each ['', ...ROBOT_PROTOCOLS] as p (p)}
        <label class="lbl" style="margin:0;display:inline-flex;align-items:center;gap:6px;cursor:pointer">
          <input type="radio" name="robot-proto" checked={robotPick() === p} onchange={() => setRobotPick(p)} />
          <span class="mono">{p === '' ? t(lang, 'robotNone') : p}</span>
        </label>
      {/each}
    </div>
    <p class="hint">{t(lang, 'protocolsHint')}</p>
    {#if !editToken.id}
      <label class="lbl" for="lf35">{t(lang, 'tokenValue')}</label>
      <input id="lf35" class="mono" bind:value={editToken.token} placeholder="bell-…" autocomplete="off" />
    {/if}
    <label class="lbl" for="lf36">{t(lang, 'tokenHeartbeat')}</label>
    <input id="lf36" type="number" min="0" max="604800" bind:value={editToken.heartbeat_timeout_s} placeholder="0" />
    <p class="hint">{t(lang, 'tokenHeartbeatHint')}</p>
    <label class="lbl" for="lf37">{t(lang, 'botSecret')}</label>
    {#if editToken.id && editToken.has_bot_secret && !editToken.bot_secret}
      <input id="lf37" class="mono" bind:value={editToken.bot_secret} placeholder={t(lang, 'botSecretKeepPh')} autocomplete="off" />
    {:else}
      <input id="lf37" class="mono" bind:value={editToken.bot_secret} placeholder="SEC… / 密钥" autocomplete="off" />
    {/if}
    <p class="hint">{t(lang, 'botSecretHint')}</p>
    {#if editToken.id && editToken.has_bot_secret}
      <label class="toggle" style="margin-top:6px">
        <input type="checkbox" bind:checked={editToken.clear_bot_secret} />
        <span class="knob"></span>
        <span class="hint" style="margin:0 0 0 8px">{t(lang, 'botSecretClear')}</span>
      </label>
    {/if}
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={saveToken}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}

{#if confirmDel}
  <ConfirmDialog
    {lang}
    title={t(lang, confirmDel.kind === 'provider' ? 'deleteProviderTitle' : 'deleteServiceTitle')}
    desc={t(lang, confirmDel.kind === 'provider' ? 'deleteProviderDesc' : 'deleteServiceDesc')}
    onconfirm={doDelete}
    oncancel={() => (confirmDel = null)}
  />
{/if}

{#if editProvider}
  <Modal title={t(lang, 'newProvider')} onclose={() => (editProvider = null)} dirty={modalDirty} {lang}>
    <div class="field-grid">
      <div>
        <label class="lbl" for="lf36">{t(lang, 'providerName')}<span class="req">*</span></label>
        <input id="lf36" bind:value={editProvider.name} placeholder="deepseek" />
      </div>
      <div>
        <label class="lbl" for="lf37">{t(lang, 'model')}</label>
        <input id="lf37" bind:value={editProvider.model} placeholder="deepseek-chat" />
      </div>
    </div>
    <label class="lbl" for="lf38">{t(lang, 'baseUrl')}<span class="req">*</span></label>
    <input id="lf38" bind:value={editProvider.base_url} placeholder="https://api.deepseek.com/v1" />
    <label class="lbl" for="lf39">{t(lang, 'apiKey')}</label>
    <input id="lf39" type="password" bind:value={editProvider.api_key} placeholder="sk-…" autocomplete="off" />
    {#if editProvider.api_key === '***'}<p class="hint">{t(lang, 'maskHint')}</p>{/if}
    <div class="field-grid">
      <div>
        <label class="lbl" for="lf40">{t(lang, 'promptLang')}</label>
        <select id="lf40" bind:value={editProvider.lang}>
          <option value="zh-CN">zh-CN</option>
          <option value="en-US">en-US</option>
        </select>
      </div>
      <div>
        <label class="lbl" for="lf41">{t(lang, 'timeoutSec')}</label>
        <input id="lf41" type="number" min="0" max="30" bind:value={editProvider.timeout_seconds} />
      </div>
    </div>
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={saveProvider}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}

{#if editService}
  <Modal title={t(lang, 'newService')} onclose={() => (editService = null)} dirty={modalDirty} {lang}>
    <div class="field-grid">
      <div>
        <label class="lbl" for="lf42">{t(lang, 'serviceName')}<span class="req">*</span></label>
        <input id="lf42" bind:value={editService.name} placeholder="cmdb-tagger" />
      </div>
      <div>
        <label class="lbl" for="lf43">{t(lang, 'stage')}</label>
        <select id="lf43" bind:value={editService.stage}>
          <option value="">pre_dispatch</option>
          <option value="pre_route">pre_route</option>
          <option value="post_route">post_route</option>
        </select>
      </div>
    </div>
    <label class="lbl" for="lf44">{t(lang, 'serviceUrl')}<span class="req">*</span></label>
    <input id="lf44" bind:value={editService.url} placeholder="http://steward:8080/api/enrich" />
    <label class="lbl" for="lf45">{t(lang, 'headers')}</label>
    <textarea id="lf45" class="code" rows="3" bind:value={editService.headersText} placeholder="Authorization: Bearer xxx"></textarea>
    <p class="hint">{t(lang, 'headersHint')}</p>
    <label class="lbl" for="lf46">{t(lang, 'timeoutSec')}</label>
    <input id="lf46" type="number" min="0" max="30" bind:value={editService.timeout_seconds} />
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={saveService}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}
