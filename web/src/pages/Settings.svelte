<script>
  import { onDestroy } from 'svelte';
  import { api, endSession, appBase } from '../lib/api.js';
  import { setLeaveGuard } from '../lib/unsaved.js';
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
  let showKey = $state(false);     // reveal API key in provider form
  let showPwd = $state(false);     // reveal admin-password fields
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
  let savingKind = $state('');   // per-section busy lock
  let pwdBusy = $state(false);   // password modal busy lock (#119)
  let tokenBusy = $state(false); // token modal busy lock
  // per-section saved baselines: the top-level dirty indicator and the
  // leave guard compare live state against these (#119).
  let base = $state({ ai: '', otel: '', render: '', retention: '', healthchk: '', digest: '' });
  const snaps = {
    ai: () => sortedStringify({ ai, enrich }),
    otel: () => JSON.stringify(otel),
    render: () => JSON.stringify(render),
    retention: () => JSON.stringify(retention),
    healthchk: () => JSON.stringify(healthchk),
    digest: () => JSON.stringify(digest),
  };
  function markBase(...keys) {
    const next = { ...base };
    for (const k of keys) next[k] = snaps[k]();
    base = next;
  }
  function markAllBase() { markBase('ai', 'otel', 'render', 'retention', 'healthchk', 'digest'); }
  let dirty = $derived({
    ai: loaded && base.ai !== '' && snaps.ai() !== base.ai,
    otel: loaded && !!otel && base.otel !== snaps.otel(),
    render: loaded && !!render && base.render !== snaps.render(),
    retention: loaded && !!retention && base.retention !== snaps.retention(),
    healthchk: loaded && !!healthchk && base.healthchk !== snaps.healthchk(),
    digest: loaded && !!digest && base.digest !== snaps.digest(),
  });
  let anyDirty = $derived(Object.values(dirty).some(Boolean));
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
      channelsList = (chs?.channels ?? []).filter((c) => (c.Mode ?? 'broadcast') !== 'template').map((c) => c.Name);
      applyAI(s);
      loaded = true;
      markAllBase();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { loaded = true; } // even on error: stop the skeleton (toast explains)
  }
  function applyAI(s) {
    ai = { daily_budget: 100, cache_ttl_seconds: 600, breaker_failure_threshold: 3, breaker_cooldown_seconds: 60, decision: {}, ...s.ai };
    if (!ai.decision) ai.decision = {};
    if (!ai.providers) ai.providers = [];
    if (!ai.rewrite) ai.rewrite = { enabled: false, instructions: '' };
    enrich = s.enrich ?? [];
  }
  // Section-scoped refreshes: saving one section must never re-fetch and
  // clobber unsaved edits sitting in another section (#119).
  async function reloadAI() {
    const s = await api.getAISettings();
    applyAI(s);
    markBase('ai');
    api.getAIStatus().then((st) => { aiStatus = st; }).catch(() => {});
  }
  async function reloadTokens() {
    const r = await api.listIngestTokens();
    tokens = r?.tokens ?? [];
  }
  async function reloadSection(kind) {
    if (kind === 'ai') return reloadAI();
    if (kind === 'otel') {
      const v = await api.getTelemetrySettings();
      otel = { ...v, _headersText: formatHeaders(v.headers ?? {}) };
    } else if (kind === 'render') render = await api.getRenderSettings();
    else if (kind === 'retention') retention = await api.getRetentionSettings();
    else if (kind === 'healthchk') healthchk = await api.getHealthCheckSettings();
    else if (kind === 'digest') digest = await api.getDigestSettings();
    markBase(kind);
  }

  // Modal openers all capture an open-time snapshot so Modal's dirty
  // guard can intercept Esc / overlay / X instead of losing input.
  function startProvider() {
    editProvider = { id: '', name: '', base_url: '', api_key: '', model: '', timeout_seconds: 2, lang: 'zh-CN' };
    modalSnap = sortedStringify(editProvider);
  }
  function editP(p) { editProvider = { ...p }; modalSnap = sortedStringify(editProvider); }

  function startService() {
    editService = { id: '', name: '', url: '', headersText: '', timeout_seconds: 10, stage: '', disabled: false };
    modalSnap = sortedStringify(editService);
  }
  // Prefill from a known-bridge preset (ai-roadmap vision-bridge): the
  // operator fills the instance URL/credentials — presets carry no hosts.
  function startServicePreset(presetId) {
    const p = enrichPresets.find((x) => x.id === presetId);
    if (!p) return;
    editService = {
      id: '', name: p.name, url: p.urlHint, headersText: p.headersHint ?? '',
      timeout_seconds: p.timeoutSeconds, stage: p.stage, disabled: false,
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
    if (r?.restart_required) markRestart('ai');
    return r;
  }

  async function putSection(kind) {
    if (kind === 'otel') {
      const headers = parseHeaders(otel._headersText);
      return api.putTelemetrySettings({ ...otel, headers });
    }
    if (kind === 'healthchk') return api.putHealthCheckSettings(healthchk);
    if (kind === 'digest') return api.putDigestSettings(digest);
    if (kind === 'render') return api.putRenderSettings(render);
    if (kind === 'retention') return api.putRetentionSettings(retention);
    return {};
  }

  // Global Save persists every dirty section in turn, reports partial
  // failures as an aggregate, and refreshes only the sections it saved.
  async function save() {
    if (saving) return;
    saving = true;
    const failed = [];
    let saved = 0;
    try {
      if (dirty.ai) {
        try { await persistAI(); await reloadAI(); saved++; } catch (e) { failed.push(`AI: ${e.message}`); }
      }
      for (const k of ['otel', 'render', 'retention', 'healthchk', 'digest']) {
        if (!dirty[k]) continue;
        try {
          const r = await putSection(k);
          await reloadSection(k);
          saved++;
        } catch (e) { failed.push(`${t(lang, k === 'otel' ? 'observability' : k === 'render' || k === 'retention' ? 'renderRetention' : k === 'healthchk' ? 'channelCheckTitle' : 'digestTitle')}: ${e.message}`); }
      }
      if (failed.length) toast.bad(tf(lang, 'savePartial', { failed: failed.join('; ') }));
      else if (saved) toast.ok(t(lang, 'settingsSaved'));
    } finally { saving = false; }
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
      await reloadAI();
      toast.info(t(lang, 'deleted'));
    } catch (e) {
      // rollback to the pre-delete state so the list never lies
      ai = JSON.parse(snap.ai);
      enrich = JSON.parse(snap.enrich);
      toast.bad(e.friendly || e.message);
    }
  }

  // Provider / service create-edit persists immediately too — the old
  // modal only mutated memory, so "confirm" silently needed a second
  // trip through the global Save (and was lost on reload if skipped).
  async function saveProvider() {
    if (!editProvider.name.trim() || !editProvider.base_url.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    const snap = JSON.stringify(ai);
    const id = editProvider.id;
    const idx = ai.providers.findIndex((p) => (id && p.id ? p.id === id : p.name === editProvider.name));
    ai.providers = idx >= 0
      ? ai.providers.map((p, i) => (i === idx ? { ...editProvider } : p))
      : [...ai.providers, { ...editProvider }];
    try {
      await persistAI();
      editProvider = null;
      await reloadAI();
      toast.ok(t(lang, 'settingsSaved'));
    } catch (e) {
      ai = JSON.parse(snap);
      toast.bad(e.friendly || e.message);
    }
  }

  async function saveService() {
    if (editService.name.trim() === '' || editService.url.trim() === '') { toast.bad(t(lang, 'requiredMissing')); return; }
    const snap = JSON.stringify(enrich);
    const item = {
      id: editService.id || undefined,
      name: editService.name, url: editService.url,
      headers: parseHeaders(editService.headersText),
      timeout_seconds: editService.timeout_seconds, stage: editService.stage,
      disabled: !!editService.disabled,
    };
    const id = editService.id;
    const idx = enrich.findIndex((s) => (id && s.id ? s.id === id : s.name === item.name));
    enrich = idx >= 0 ? enrich.map((s, i) => (i === idx ? item : s)) : [...enrich, item];
    try {
      await persistAI();
      editService = null;
      await reloadAI();
      toast.ok(t(lang, 'settingsSaved'));
    } catch (e) {
      enrich = JSON.parse(snap);
      toast.bad(e.friendly || e.message);
    }
  }

  // Quick enable/disable toggle for an external enricher (#116): persisted
  // immediately so a later AI save cannot silently drop the flag.
  async function toggleEnrich(s, enabled) {
    const snap = JSON.stringify(enrich);
    enrich = enrich.map((x) => (x === s ? { ...x, disabled: !enabled } : x));
    try {
      await persistAI();
      await reloadAI();
    } catch (e) {
      enrich = JSON.parse(snap);
      toast.bad(e.friendly || e.message);
    }
  }

  async function saveSection(kind) {
    if (savingKind) return;
    savingKind = kind;
    try {
      const r = await putSection(kind);
      await reloadSection(kind);
      toast.ok(t(lang, 'settingsSaved'));
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { savingKind = ''; }
  }

  // System card saves render + retention sequentially and aggregates any
  // partial failure instead of firing two uncoordinated PUTs (#119).
  async function saveRenderRetention() {
    if (savingKind) return;
    savingKind = 'render-retention';
    const failed = [];
    for (const kind of ['render', 'retention']) {
      if (!dirty[kind]) continue;
      try {
        const r = await putSection(kind);
        await reloadSection(kind);
      } catch (e) {
        failed.push(`${t(lang, kind === 'render' ? 'promptLang' : 'retentionEvents')}: ${e.message}`);
      }
    }
    if (failed.length) toast.bad(tf(lang, 'savePartial', { failed: failed.join('; ') }));
    else toast.ok(t(lang, 'settingsSaved'));
    savingKind = '';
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
    editToken = { name: '', default_source: '', token: '', protocols: ['webhook'], heartbeat_timeout_s: 0, heartbeat_schedule: '', heartbeat_timezone: '', heartbeat_grace_s: 0, heartbeat_missed_n: 1, heartbeat_source_ref: '', bot_secret: '', has_bot_secret: false, clear_bot_secret: false };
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
      heartbeat_schedule: tk.heartbeat?.schedule ?? '',
      heartbeat_timezone: tk.heartbeat?.timezone ?? '',
      heartbeat_grace_s: tk.heartbeat?.grace_period_s ?? 0,
      heartbeat_missed_n: tk.heartbeat?.missed_n ?? 1,
      heartbeat_source_ref: tk.heartbeat?.expected_source_ref ?? '',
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
    } catch (e) { toast.bad(e.friendly || e.message); }
  }
  function toggleDigestChannel(name) {
    digest.channels = digest.channels.includes(name)
      ? digest.channels.filter((n) => n !== name)
      : [...digest.channels, name];
  }
  async function testDigestNow() {
    try {
      const saved = await api.putDigestSettings(digest); // save first so the runner sees current targets
      if (saved?.restart_required) markRestart('digest');
      markBase('digest');
      const res = await api.testDigest();
      if (res?.status === 'sent') toast.ok(t(lang, 'digestTestSent'));
      else toast.info(tf(lang, `digestTestSkipped_${res?.reason || 'error'}`, { n: res?.notifications ?? 0 }));
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  // heartbeat chip state for a token row ("" = not monitored)
  function hbState(tk) {
    const hb = tk.heartbeat;
    if (!hb || (!hb.timeout_s && !hb.schedule)) return '';
    if (hb.state === 'alerted') return 'alerted';
    if (hb.state === 'late') return 'late';
    if (!hb.last_beat_ms) return 'never';
    return 'ok';
  }

  async function submitPassword() {
    if (pwdBusy) return;
    if (!editPwd || editPwd.next.length < 8 || editPwd.next !== editPwd.confirm) { toast.bad(t(lang, editPwd?.next?.length < 8 ? 'pwdTooShort' : 'pwdMismatch')); return; }
    pwdBusy = true;
    try {
      await api.changePassword(editPwd.current, editPwd.next);
      editPwd = null;
      toast.ok(t(lang, 'passwordChanged'));
      // Server invalidates every session on a password change: end ours
      // in-app (token cleared + shell drops to Login). Never
      // location.assign('/') — under the fnOS gateway prefix that
      // escapes the app path and lands on a white screen.
      endSession('password');
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { pwdBusy = false; }
  }

  async function saveToken() {
    if (tokenBusy) return;
    tokenBusy = true;
    try {
      const body = {
        name: editToken.name, default_source: editToken.default_source,
        protocols: editToken.protocols,
        heartbeat_timeout_s: Number(editToken.heartbeat_timeout_s) || 0,
        heartbeat_schedule: editToken.heartbeat_schedule || '',
        heartbeat_timezone: editToken.heartbeat_timezone || '',
        heartbeat_grace_s: Number(editToken.heartbeat_grace_s) || 0,
        heartbeat_missed_n: Number(editToken.heartbeat_missed_n) || 1,
        heartbeat_source_ref: editToken.heartbeat_source_ref || '',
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
      await reloadTokens();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { tokenBusy = false; }
  }
  function delToken(id) {
    const tk = tokens.find((x) => x.id === id);
    confirmDel = { kind: 'token', id, name: tk?.name ?? '#' + id };
  }
  async function confirmDelToken() {
    const id = confirmDel?.id;
    confirmDel = null;
    if (!id || tokenBusy) return;
    tokenBusy = true;
    try {
      await api.deleteIngestToken(id);
      toast.info(t(lang, 'deleted'));
      await reloadTokens();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { tokenBusy = false; }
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
  function aiReasonLabel(r) {
    if (r === 'timeout') return t(lang, 'aiReasonTimeout');
    if (r === 'error') return t(lang, 'aiReasonError');
    return r || '';
  }
  function stageLabel(st) {
    if (st === 'pre_route') return t(lang, 'stagePreRoute');
    if (st === 'post_route') return t(lang, 'stagePostRoute');
    return t(lang, 'stagePreDispatch');
  }
  load();

  // Leave guard (#119): in-app route switches ask via App's nav guard and a
  // browser unload/refresh prompts while any section has unsaved edits.
  const unsetGuard = setLeaveGuard(() => !anyDirty || globalThis.confirm?.(t(lang, 'unsavedConfirm')) === true);
  $effect(() => {
    if (!anyDirty) return;
    const onBeforeUnload = (e) => { e.preventDefault(); e.returnValue = ''; };
    globalThis.addEventListener?.('beforeunload', onBeforeUnload);
    return () => globalThis.removeEventListener?.('beforeunload', onBeforeUnload);
  });
  onDestroy(unsetGuard);
</script>

<div class="page-head">
  <div>
    <h1><Icon name="sliders" size={19} /> {t(lang, 'settings')}</h1>
    <div class="sub">{t(lang, 'clusterSection')} · {t(lang, 'aiProviders')} · {t(lang, 'enrichServices')}</div>
  </div>
  <div class="row" style="gap:8px">
    <button onclick={openPwd}><Icon name="key" size={14} /> {t(lang, 'changePassword')}</button>
    <button class="primary" onclick={save} disabled={saving || !loaded || !anyDirty}>
      {saving ? t(lang, 'loading') : t(lang, 'save')}{#if anyDirty}<span aria-hidden="true"> •</span>{/if}
    </button>
  </div>
</div>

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
              <div class="ty" style="color:{aiStateClass(a)}">● {aiStateLabel(a)} · {a.tier === 1 ? t(lang, 'aiTierLocal') : t(lang, 'aiTierCloud')}</div>
            </div>
          </div>
          <div class="body">
            {#if a.consecutive_errors > 0}
              <span class="chip">{t(lang, 'aiConsecutiveFails')} ×{a.consecutive_errors}{#if a.last_reason}（{aiReasonLabel(a.last_reason)}）{/if}</span>
            {/if}
            {#if a.breaker_opens > 0}<span class="chip">{tf(lang, 'aiBreakerLabel', { n: a.breaker_opens })}</span>{/if}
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
      <input type="checkbox" checked={!!ai.decision.enabled} onchange={(e) => {
        const on = e.currentTarget.checked;
        ai.decision.enabled = on;
        // Enabling without picking a form would silently do nothing: default
        // to the embedded model when no remote base_url is configured.
        if (on && !ai.decision.embedded && !ai.decision.base_url) ai.decision.embedded = true;
      }} />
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
          <input id="lf12" type="number" step="0.05" min="0" max="1" bind:value={ai.decision.min_confidence} placeholder="0.7" aria-describedby="lf12-guide" />
          <p class="hint" id="lf12-guide">{t(lang, 'minConfidenceGuide')}</p>
          <div class="suggest-row">
            {#each [['0.6', '0.6'], ['0.7', '0.7'], ['0.85', '0.85']] as [val, label] (val)}
              <button type="button" class="chip pick-val mono" onclick={() => (ai.decision.min_confidence = Number(val))}>{label}</button>
            {/each}
          </div>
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
          <input id="lf15" type="number" step="0.05" min="0" max="1" bind:value={ai.decision.min_confidence} placeholder="0.7" aria-describedby="lf15-guide" />
          <p class="hint" id="lf15-guide">{t(lang, 'minConfidenceGuide')}</p>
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
      <p class="hint">{t(lang, 'budgetPlainHint')}</p>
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

{:else if tab === 'ingest'}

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
                {t(lang, hbState(tk) === 'alerted' ? 'hbAlerted' : hbState(tk) === 'late' ? 'hbLate' : hbState(tk) === 'never' ? 'hbNever' : 'hbOk')} · {tk.heartbeat.schedule || (tk.heartbeat.timeout_s + 's')}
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
        <button onclick={() => saveSection('otel')} disabled={savingKind !== '' || !dirty.otel}>{t(lang, 'saveSection')}{#if dirty.otel}<span aria-hidden="true"> •</span>{/if}</button>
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
      <button onclick={() => saveSection('digest')} disabled={savingKind !== '' || !dirty.digest}>{t(lang, 'saveSection')}{#if dirty.digest}<span aria-hidden="true"> •</span>{/if}</button>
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
    <button onclick={() => saveSection('healthchk')} disabled={savingKind !== '' || !dirty.healthchk}>{t(lang, 'saveSection')}{#if dirty.healthchk}<span aria-hidden="true"> •</span>{/if}</button>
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
      <button onclick={saveRenderRetention} disabled={savingKind !== '' || !(dirty.render || dirty.retention)}>{t(lang, 'saveSection')}{#if dirty.render || dirty.retention}<span aria-hidden="true"> •</span>{/if}</button>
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
        <div class="item-card" class:off={s.disabled}>
          <div class="head">
            <div class="ico"><Icon name="plug" size={18} /></div>
            <div class="ttl">
              <div class="nm">{s.name}</div>
              <div class="ty mono">{s.url}</div>
            </div>
            {#if s.disabled}<span class="chip" title={t(lang, 'enrichDisabledHint')}>{t(lang, 'disabled')}</span>{/if}
          </div>
          <div class="foot">
            <label class="toggle" title={t(lang, s.disabled ? 'enrichDisabledHint' : 'enabled')}>
              <input type="checkbox" checked={!s.disabled} onchange={(e) => toggleEnrich(s, e.currentTarget.checked)} />
              <span class="knob"></span>
            </label>
            <span class="muted" style="font-size:11px;display:inline-flex;align-items:center;gap:4px"><Icon name="clock" size={12} /> {s.timeout_seconds || 10}s{#if s.stage} · {stageLabel(s.stage)}{/if}</span>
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
    <label class="lbl" for="pwd-current">{t(lang, 'currentPassword')}</label>
    <div class="row" style="gap:6px">
      <input id="pwd-current" type={showPwd ? 'text' : 'password'} bind:value={editPwd.current} autocomplete="current-password" />
      <button type="button" class="ghost sm" onclick={() => (showPwd = !showPwd)} aria-label={t(lang, showPwd ? 'hidePassword' : 'showPassword')}>{t(lang, showPwd ? 'hidePassword' : 'showPassword')}</button>
    </div>
    <label class="lbl" for="pwd-next">{t(lang, 'newPassword')}</label>
    <div class="row" style="gap:6px">
      <input id="pwd-next" type={showPwd ? 'text' : 'password'} bind:value={editPwd.next} autocomplete="new-password" aria-describedby="pwd-next-hint" />
      <button type="button" class="ghost sm" onclick={() => (showPwd = !showPwd)} aria-label={t(lang, showPwd ? 'hidePassword' : 'showPassword')}>{t(lang, showPwd ? 'hidePassword' : 'showPassword')}</button>
    </div>
    {#if editPwd.next && editPwd.next.length < 8}<p class="hint" id="pwd-next-hint" style="color:var(--bad)">{t(lang, 'pwdTooShort')}</p>{/if}
    {#if editPwd.next && editPwd.next !== editPwd.confirm}<p class="hint" style="color:var(--bad)">{t(lang, 'pwdMismatch')}</p>{/if}
    <label class="lbl" for="pwd-confirm">{t(lang, 'confirmNewPassword')}</label>
    <div class="row" style="gap:6px">
      <input id="pwd-confirm" type={showPwd ? 'text' : 'password'} bind:value={editPwd.confirm} autocomplete="new-password" />
      <button type="button" class="ghost sm" onclick={() => (showPwd = !showPwd)} aria-label={t(lang, showPwd ? 'hidePassword' : 'showPassword')}>{t(lang, showPwd ? 'hidePassword' : 'showPassword')}</button>
    </div>
    {#snippet footer(close)}
      <button onclick={close} disabled={pwdBusy}>{t(lang, 'cancel')}</button>
      <button class="primary" disabled={pwdBusy || !editPwd.current || editPwd.next.length < 8 || editPwd.next !== editPwd.confirm} onclick={submitPassword}>
        {pwdBusy ? t(lang, 'loading') : t(lang, 'confirm')}
      </button>
    {/snippet}
  </Modal>
{/if}

{#if editToken}
  <Modal title={t(lang, editToken.id ? 'editTokenTitle' : 'newToken')} onclose={() => (editToken = null)} dirty={modalDirty} {lang}>
    <label class="lbl" for="tok-name">{t(lang, 'tokenName')}</label>
    <input id="tok-name" bind:value={editToken.name} placeholder="steward / nvr / zabbix…" />
    <label class="lbl" for="tok-source">{t(lang, 'defaultSource')}</label>
    <input id="tok-source" bind:value={editToken.default_source} placeholder={t(lang, 'tokenSourcePh')} />
    <span class="lbl" style="display:block;margin-top:8px">{t(lang, 'protocols')}</span>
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
    <span class="lbl" style="display:block;margin-top:8px">{t(lang, 'robotProtocols')}</span>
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
      <label class="lbl" for="tok-value">{t(lang, 'tokenValue')}</label>
      <input id="tok-value" class="mono" bind:value={editToken.token} placeholder="bell-…" autocomplete="off" />
    {/if}
    <label class="lbl" for="tok-hb">{t(lang, 'tokenHeartbeat')}</label>
    <input id="tok-hb" type="number" min="0" max="604800" bind:value={editToken.heartbeat_timeout_s} placeholder="0" />
    <p class="hint">{t(lang, 'tokenHeartbeatHint')}</p>
    <div class="field-grid">
      <div>
        <label class="lbl" for="hb-schedule">{t(lang, 'heartbeatSchedule')}</label>
        <input id="hb-schedule" class="mono" bind:value={editToken.heartbeat_schedule} placeholder="cron:0 9 * * * / oncalendar:*-*-* 09:00:00" />
      </div>
      <div>
        <label class="lbl" for="hb-tz">{t(lang, 'heartbeatTimezone')}</label>
        <input id="hb-tz" class="mono" bind:value={editToken.heartbeat_timezone} placeholder="Asia/Shanghai" />
      </div>
      <div>
        <label class="lbl" for="hb-grace">{t(lang, 'heartbeatGrace')}</label>
        <input id="hb-grace" type="number" min="0" max="86400" bind:value={editToken.heartbeat_grace_s} />
      </div>
      <div>
        <label class="lbl" for="hb-missed">{t(lang, 'heartbeatMissed')}</label>
        <input id="hb-missed" type="number" min="1" max="100" bind:value={editToken.heartbeat_missed_n} />
      </div>
    </div>
    <label class="lbl" for="hb-src">{t(lang, 'heartbeatSourceRef')}</label>
    <input id="hb-src" class="mono" bind:value={editToken.heartbeat_source_ref} placeholder={t(lang, 'heartbeatSourceRefPh')} />
    <p class="hint">{t(lang, 'heartbeatScheduleHint')}</p>
    <label class="lbl" for="tok-secret">{t(lang, 'botSecret')}</label>
    {#if editToken.id && editToken.has_bot_secret && !editToken.bot_secret}
      <input id="tok-secret" class="mono" bind:value={editToken.bot_secret} placeholder={t(lang, 'botSecretKeepPh')} autocomplete="off" />
    {:else}
      <input id="tok-secret" class="mono" bind:value={editToken.bot_secret} placeholder="SEC… / 密钥" autocomplete="off" />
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
      <button class="primary" disabled={tokenBusy} onclick={saveToken}>{tokenBusy ? t(lang, 'loading') : t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}

{#if confirmDel}
  <ConfirmDialog
    {lang}
    title={t(lang, confirmDel.kind === 'token' ? 'delTokenTitle' : confirmDel.kind === 'provider' ? 'deleteProviderTitle' : 'deleteServiceTitle')}
    desc={t(lang, confirmDel.kind === 'token' ? 'delTokenDesc' : confirmDel.kind === 'provider' ? 'deleteProviderDesc' : 'deleteServiceDesc')}
    onconfirm={confirmDel.kind === 'token' ? confirmDelToken : doDelete}
    oncancel={() => (confirmDel = null)}
  />
{/if}

{#if editProvider}
  <Modal title={t(lang, editProvider.id ? 'editProvider' : 'newProvider')} onclose={() => (editProvider = null)} dirty={modalDirty} {lang}>
    <div class="field-grid">
      <div>
        <label class="lbl" for="prov-name">{t(lang, 'providerName')}<span class="req">*</span></label>
        <input id="prov-name" bind:value={editProvider.name} placeholder="deepseek" />
      </div>
      <div>
        <label class="lbl" for="prov-model">{t(lang, 'model')}</label>
        <input id="prov-model" bind:value={editProvider.model} placeholder="deepseek-chat" />
      </div>
    </div>
    <label class="lbl" for="prov-url">{t(lang, 'baseUrl')}<span class="req">*</span></label>
    <input id="prov-url" bind:value={editProvider.base_url} placeholder="https://api.deepseek.com/v1" />
    <label class="lbl" for="prov-key">{t(lang, 'apiKey')}</label>
    <div class="row" style="gap:6px">
      <input id="prov-key" type={showKey ? 'text' : 'password'} bind:value={editProvider.api_key} placeholder="sk-…" autocomplete="off" />
      <button type="button" class="ghost sm" onclick={() => (showKey = !showKey)} aria-label={t(lang, showKey ? 'hidePassword' : 'showPassword')}>{t(lang, showKey ? 'hidePassword' : 'showPassword')}</button>
    </div>
    {#if editProvider.api_key === '***'}<p class="hint">{t(lang, 'maskHint')}</p>{/if}
    <div class="field-grid">
      <div>
        <label class="lbl" for="prov-lang">{t(lang, 'promptLang')}</label>
        <select id="prov-lang" bind:value={editProvider.lang}>
          <option value="zh-CN">zh-CN</option>
          <option value="en-US">en-US</option>
        </select>
      </div>
      <div>
        <label class="lbl" for="prov-timeout">{t(lang, 'timeoutSec')}</label>
        <input id="prov-timeout" type="number" min="0" max="30" bind:value={editProvider.timeout_seconds} />
      </div>
    </div>
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={saveProvider}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}

{#if editService}
  <Modal title={t(lang, editService.id ? 'editService' : 'newService')} onclose={() => (editService = null)} dirty={modalDirty} {lang}>
    <div class="field-grid">
      <div>
        <label class="lbl" for="svc-name">{t(lang, 'serviceName')}<span class="req">*</span></label>
        <input id="svc-name" bind:value={editService.name} placeholder="cmdb-tagger" />
      </div>
      <div>
        <label class="lbl" for="svc-stage">{t(lang, 'stage')}</label>
        <select id="svc-stage" bind:value={editService.stage}>
          <option value="">{t(lang, 'stagePreDispatch')}</option>
          <option value="pre_route">{t(lang, 'stagePreRoute')}</option>
          <option value="post_route">{t(lang, 'stagePostRoute')}</option>
        </select>
      </div>
    </div>
    <label class="lbl" for="svc-url">{t(lang, 'serviceUrl')}<span class="req">*</span></label>
    <input id="svc-url" bind:value={editService.url} placeholder="http://steward:8080/api/enrich" />
    <label class="lbl" for="svc-headers">{t(lang, 'headers')}</label>
    <textarea id="svc-headers" class="code" rows="3" bind:value={editService.headersText} placeholder="Authorization: Bearer xxx"></textarea>
    <p class="hint">{t(lang, 'headersHint')}</p>
    <label class="lbl" for="svc-timeout">{t(lang, 'timeoutSec')}</label>
    <input id="svc-timeout" type="number" min="0" max="30" bind:value={editService.timeout_seconds} />
    <label class="toggle" style="margin-top:8px" title={t(lang, 'enrichDisabledHint')}>
      <input type="checkbox" checked={!editService.disabled} onchange={(e) => (editService.disabled = !e.currentTarget.checked)} />
      <span class="knob"></span>
      <span class="hint" style="margin:0 0 0 8px">{t(lang, editService.disabled ? 'disabled' : 'enabled')}</span>
    </label>
    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={saveService}>{t(lang, 'confirm')}</button>
    {/snippet}
  </Modal>
{/if}
