<script>
  import { api, friendlyMessage } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { channelSchemas, schemaFor, fieldLabel } from '../lib/channelSchema.js';
  import { groupChannels } from '../lib/channelCatalog.js';
  import { channelSnapshot } from '../lib/editSnap.js';
  import { onDestroy } from 'svelte';
  import Modal from '../components/Modal.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';
  import FlowGraph from '../components/FlowGraph.svelte';

  let { lang = 'zh-CN' } = $props();

  let channels = $state([]);
  let loaded = $state(false);  // first-load gate → skeleton, no empty flash
  let picking = $state(false);   // type-picker modal for "new"
  let editing = $state(null);    // {ID?, Name, Type, Enabled, fields, jsonMode, configText}
  let editSnap = '';             // snapshot at open → Modal discard guard
  let confirmDel = $state(null);
  let saving = $state(false);
  let testing = $state('');      // channel name being tested
  let testResult = $state({});   // name -> 'ok' | 'fail:msg'
  let pickQuery = $state('');    // type-picker search box
  let expandedCats = $state({}); // picker category id -> true when expanded (collapsed by default)
  let pickGroups = $derived(groupChannels(channelSchemas, pickQuery));
  let searching = $derived(pickQuery.trim() !== '');
  let allCatsExpanded = $derived(pickGroups.length > 0 && pickGroups.every((cat) => !!expandedCats[cat.id]));
  let qr = $state(null);         // active QR connect session (clawbot / qqbot)
  let qrStarting = $state(false);
  let qrTimer = null;
  // Universal URL import/export (#129): Apprise/Shoutrrr/bell:// → channels.
  let importOpen = $state(false);
  let importText = $state('');
  let importBusy = $state(false);
  let importReport = $state(null);
  async function previewImport() {
    const urls = importText.split('\n').map((s) => s.trim()).filter(Boolean);
    if (!urls.length) { toast.bad(t(lang, 'channelImportNothing')); return; }
    importBusy = true;
    try { importReport = await api.importChannelURLs({ urls, dry_run: true }); }
    catch (e) { toast.bad(e.friendly || e.message); }
    finally { importBusy = false; }
  }
  async function applyImport() {
    const urls = importText.split('\n').map((s) => s.trim()).filter(Boolean);
    if (!urls.length) return;
    importBusy = true;
    try {
      const r = await api.importChannelURLs({ urls, dry_run: false });
      importReport = r;
      toast.ok(t(lang, 'channelSaved'));
      await load();
      if ((r.created ?? []).length) { importOpen = false; importReport = null; importText = ''; }
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { importBusy = false; }
  }
  async function exportUrls() {
    try {
      const r = await api.exportChannelURLs(true);
      const text = (r.urls ?? []).join('\n');
      if (navigator.clipboard && globalThis.isSecureContext) await navigator.clipboard.writeText(text);
      else {
        const ta = document.createElement('textarea');
        ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
        document.body.appendChild(ta); ta.select();
        try { document.execCommand('copy'); } catch { /* insecure fallback */ }
        ta.remove();
      }
      toast.ok(t(lang, 'channelExportDone'));
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  const QR_POLL_MS = 1500;
  const QR_ACTIVE = new Set(['wait', 'scaned', 'need_verifycode']);
  const QR_STATUS_KEYS = {
    wait: 'qrStatusWait',
    scaned: 'qrStatusScaned',
    need_verifycode: 'qrStatusNeedCode',
    confirmed: 'qrStatusConfirmed',
    expired: 'qrStatusExpired',
    blocked: 'qrStatusBlocked',
    error: 'qrStatusError',
    cancelled: 'qrStatusCancelled',
  };

  function qrStatusKey(status) { return QR_STATUS_KEYS[status] || 'qrStatusWait'; }
  function qrSupportsType(type) { return type === 'clawbot' || type === 'qqbot'; }
  function qrTitleKey(type) { return type === 'clawbot' ? 'qrTitleWechat' : 'qrTitleQQ'; }
  function qrHintKey(type) { return type === 'clawbot' ? 'qrHintWechat' : 'qrHintQQ'; }
  function qrConnectKey(type) { return type === 'clawbot' ? 'qrConnectWechat' : 'qrConnectQQ'; }

  function stopQrPoll() {
    if (qrTimer !== null) {
      clearTimeout(qrTimer);
      qrTimer = null;
    }
  }

  function toggleCat(id) {
    expandedCats = { ...expandedCats, [id]: !expandedCats[id] };
  }

  function toggleAllCats() {
    if (allCatsExpanded) {
      expandedCats = {};
      return;
    }
    const next = {};
    for (const cat of pickGroups) next[cat.id] = true;
    expandedCats = next;
  }

  function openPicker() {
    pickQuery = '';
    expandedCats = {};
    picking = true;
  }

  async function startQr() {
    if (!editing || !qrSupportsType(editing.Type)) return;
    if (!editing.ID && !editing.Name.trim()) {
      toast.bad(t(lang, 'qrNeedName'));
      return;
    }
    const type = editing.Type;
    const prevSid = qr?.sessionId;
    stopQrPoll();
    if (prevSid && qr?.status !== 'confirmed') api.cancelChannelQR(prevSid).catch(() => {});
    qrStarting = true;
    try {
      const res = await api.startChannelQR({
        type,
        channel_id: editing.ID || undefined,
        name: editing.Name.trim() || undefined,
      });
      qr = {
        sessionId: res.session_id,
        type: res.type || type,
        status: res.status || 'wait',
        qr_image: res.qr_image || '',
        qr_text: res.qr_text || '',
        message: res.message || '',
        code: '',
        busy: false,
        error: '',
      };
      startQrPoll(qr.sessionId);
    } catch (e) {
      toast.bad(`${t(lang, 'qrStartFailed')}: ${e.friendly || e.message}`);
    } finally {
      qrStarting = false;
    }
  }

  function startQrPoll(sessionId) {
    stopQrPoll();
    const tick = async () => {
      qrTimer = null;
      if (!qr || qr.sessionId !== sessionId) return;
      try {
        const res = await api.getChannelQR(sessionId);
        if (!qr || qr.sessionId !== sessionId) return;
        qr.status = res.status || qr.status;
        if (res.qr_image !== undefined) qr.qr_image = res.qr_image || '';
        if (res.qr_text !== undefined) qr.qr_text = res.qr_text || '';
        qr.message = res.message || '';
        qr.error = '';
        if (qr.status === 'confirmed') {
          await handleQrConfirmed(sessionId);
          return;
        }
        if (!QR_ACTIVE.has(qr.status)) return;
      } catch (e) {
        if (!qr || qr.sessionId !== sessionId) return;
        stopQrPoll();
        qr.status = 'error';
        qr.error = e.friendly || e.message || String(e);
        qr.message = qr.error;
        return;
      }
      if (qr && qr.sessionId === sessionId) qrTimer = setTimeout(tick, QR_POLL_MS);
    };
    qrTimer = setTimeout(tick, QR_POLL_MS);
  }

  async function handleQrConfirmed(sessionId) {
    const confirmedType = qr?.type;
    stopQrPoll();
    if (qr && qr.sessionId === sessionId) qr = null;
    editing = null;
    toast.ok(t(lang, confirmedType === 'clawbot' ? 'qrConfirmedClawHint' : 'qrConfirmed'));
    await load();
  }

  function closeQr() {
    stopQrPoll();
    const sid = qr?.sessionId;
    const status = qr?.status;
    qr = null;
    if (sid && status !== 'confirmed') api.cancelChannelQR(sid).catch(() => {});
  }

  function closeEdit() {
    if (qr) closeQr();
    editing = null;
  }

  async function submitQrCode() {
    if (!qr || qr.busy) return;
    const code = String(qr.code || '').trim();
    if (!code) return;
    const sessionId = qr.sessionId;
    qr.busy = true;
    qr.error = '';
    try {
      await api.verifyChannelQR(sessionId, code);
      if (!qr || qr.sessionId !== sessionId) return;
      qr.code = '';
      qr.busy = false;
    } catch (e) {
      if (!qr || qr.sessionId !== sessionId) return;
      qr.busy = false;
      qr.error = e.friendly || e.message || String(e);
      toast.bad(qr.error);
    }
  }

  onDestroy(() => {
    stopQrPoll();
    const sid = qr?.sessionId;
    if (sid && qr?.status !== 'confirmed') api.cancelChannelQR(sid).catch(() => {});
  });

  async function load() {
    try {
      const c = await api.listChannels();
      channels = c.channels ?? [];
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { loaded = true; }
  }

  function healthOf(c) {
    return c.HealthStatus === 'ok' ? 'ok' : c.HealthStatus ? 'bad' : 'unknown';
  }

  function startNew(type) {
    picking = false;
    editing = {
      Name: '', Type: type, Mode: 'broadcast', Enabled: true,
      fields: Object.fromEntries((schemaFor(type)?.fields ?? []).map((f) => [f.key, ''])),
      jsonMode: false, configText: '{}',
    };
    editSnap = channelSnapshot(editing);
  }

  function edit(c) {
    let cfg = {};
    try { cfg = JSON.parse(c.ConfigJSON || '{}'); } catch { cfg = {}; }
    const fields = {};
    for (const f of schemaFor(c.Type)?.fields ?? []) {
      fields[f.key] = cfg[f.key] ?? '';
    }
    editing = {
      ...JSON.parse(JSON.stringify(c)),
      Mode: c.Mode || 'broadcast',
      fields, jsonMode: false,
      configText: c.ConfigJSON || '{}',
      extraKeys: Object.keys(cfg).filter((k) => !fields.hasOwnProperty(k)),
    };
    editSnap = channelSnapshot(editing);
  }

  // discard guard for Esc / overlay / X — mode-independent content compare
  function isDirty() { return editing ? channelSnapshot(editing) !== editSnap : false; }

  function syncJsonFromFields() {
    const cfg = { ...editing.fields };
    for (const [k, v] of Object.entries(cfg)) {
      if (v === '') delete cfg[k];
    }
    // keep unrecognized keys from the original config (round-trip safe)
    for (const k of editing.extraKeys ?? []) {
      try { const orig = JSON.parse(editing.configText); if (k in orig) cfg[k] = orig[k]; } catch { /* fresh */ }
    }
    editing.configText = JSON.stringify(cfg, null, 2);
  }

  // Single source of truth when switching form ↔ JSON (#120): entering
  // JSON always serializes the form (so form edits are never lost); leaving
  // JSON always parses the JSON back into every schema field (so JSON edits
  // are never silently overwritten by stale non-empty form fields). Invalid
  // JSON refuses the switch and keeps JSON mode with an explicit error.
  function syncFieldsFromJson() {
    const cfg = JSON.parse(editing.configText);
    if (!cfg || typeof cfg !== 'object' || Array.isArray(cfg)) throw new Error('not an object');
    for (const f of schemaFor(editing.Type)?.fields ?? []) {
      const v = cfg[f.key];
      editing.fields[f.key] = v === undefined || v === null ? '' : String(v);
    }
    const known = new Set((schemaFor(editing.Type)?.fields ?? []).map((f) => f.key));
    editing.extraKeys = Object.keys(cfg).filter((k) => !known.has(k));
  }

  function toggleJsonMode() {
    if (editing.jsonMode) {
      try {
        syncFieldsFromJson();
      } catch {
        toast.bad(t(lang, 'jsonParseErr'));
        return;
      }
      editing.jsonMode = false;
    } else {
      syncJsonFromFields();
      editing.jsonMode = true;
    }
  }

  function missingRequired() {
    const sch = schemaFor(editing.Type);
    if (!sch) return [];
    // Invalid JSON has no parsed config; save() reports jsonParseErr rather
    // than throwing a TypeError here.
    const json = editing.jsonMode ? safeJson() : null;
    if (editing.jsonMode && !json) return [];
    const mode = editing.Mode || 'broadcast';
    return sch.fields
      .filter((f) => (f.required || (mode !== 'template' && !!f.subLabel)) && !(editing.jsonMode ? json[f.key] : editing.fields[f.key]))
      .map((f) => fieldLabel(f, lang, mode));
  }

  function safeJson() {
    try { return JSON.parse(editing.configText); } catch { return null; }
  }

  async function save() {
    if (!editing.Name.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    const miss = missingRequired();
    if (miss.length) { toast.bad(`${t(lang, 'requiredMissing')}: ${miss.join(', ')}`); return; }
    if (editing.jsonMode && !safeJson()) { toast.bad(t(lang, 'jsonParseErr')); return; }
    saving = true;
    try {
      const cfg = editing.jsonMode ? safeJson() : (() => {
        syncJsonFromFields();
        return JSON.parse(editing.configText);
      })();
      const body = {
        Name: editing.Name, Type: editing.Type, Mode: editing.Mode || 'broadcast', Enabled: editing.Enabled,
        ConfigJSON: JSON.stringify(cfg),
      };
      if (editing.ID) await api.updateChannel(editing.ID, { ...editing, ...body });
      else await api.createChannel(body);
      editing = null;
      toast.ok(t(lang, 'channelSaved'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { saving = false; }
  }

  async function toggleEnabled(c) {
    try {
      await api.updateChannel(c.ID, { ...c, Enabled: !c.Enabled });
      c.Enabled = !c.Enabled;
      channels = channels;
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  async function test(c) {
    testing = c.Name;
    try {
      await api.testChannel(c.Name);
      testResult = { ...testResult, [c.Name]: 'ok' };
      toast.ok(`${c.Name}: ${t(lang, 'testOk')}`);
    } catch (e) {
      const msg = e.friendly || friendlyMessage(e, lang);
      testResult = { ...testResult, [c.Name]: `fail:${msg}` };
      toast.bad(`${c.Name}: ${msg}`);
    } finally { testing = ''; }
  }

  async function doDelete() {
    try {
      await api.deleteChannel(confirmDel);
      confirmDel = null;
      toast.ok(t(lang, 'deleted'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  function typeMeta(ty) {
    return channelSchemas[ty] || { icon: 'link', label: { zh: ty, en: ty }, desc: { zh: '', en: '' } };
  }

  load();
</script>

<div class="page-head">
  <div>
    <h1><Icon name="antenna" size={19} /> {t(lang, 'navChannels')}</h1>
    <div class="sub">{channels.length} {t(lang, 'channelCountUnit')}</div>
  </div>
  <div class="row" style="gap:8px">
    <button onclick={exportUrls} title={t(lang, 'channelExportTitle')}><Icon name="link" size={14} /> {t(lang, 'channelExport')}</button>
    <button onclick={() => (importOpen = true)}><Icon name="inbox" size={14} /> {t(lang, 'channelImport')}</button>
    <button class="primary" onclick={openPicker}><Icon name="plus" size={14} /> {t(lang, 'newChannel')}</button>
  </div>
</div>

<FlowGraph {lang} scope="channels" />

{#if !loaded}
  <div class="grid2" aria-busy="true" aria-label={t(lang, 'loading')}>
    {#each Array(4) as _}
      <div class="skel skel-card" style="height:120px"></div>
    {/each}
  </div>
{:else if channels.length === 0}
  <EmptyState art="antenna" title={t(lang, 'emptyChannelTitle')} desc={t(lang, 'emptyChannelDesc')}>
    {#snippet action()}
      <button class="primary" onclick={openPicker}>{t(lang, 'newChannel')}</button>
    {/snippet}
  </EmptyState>
{:else}
  <div class="grid2">
    {#each channels as c (c.ID)}
      {@const meta = typeMeta(c.Type)}
      <div class="item-card" class:off={!c.Enabled}>
        <div class="head">
          <div class="ico"><Icon name={meta.icon} size={18} /></div>
          <div class="ttl">
            <div class="nm">{c.Name}</div>
            <div class="ty">{lang === 'en-US' ? meta.label.en : meta.label.zh}</div>
          </div>
          <span class="health {healthOf(c)}">
            <span class="dot"></span>
            {t(lang, healthOf(c) === 'ok' ? 'healthOk' : healthOf(c) === 'bad' ? 'healthBad' : 'healthUnknown')}
          </span>
        </div>
        <div class="body">
          <span class="chip">{c.Type}</span>
          {#if (c.Mode || 'broadcast') === 'template'}
            <span class="chip" title={t(lang, 'channelModeTemplateHint')}>{t(lang, 'channelModeTemplateBadge')}</span>
          {/if}
          {#if testResult[c.Name]}
            <span class="chip {testResult[c.Name] === 'ok' ? 'accent' : ''}">
              <Icon name={testResult[c.Name] === 'ok' ? 'check' : 'x'} size={11} /> {testResult[c.Name] === 'ok' ? t(lang, 'testOk') : testResult[c.Name].slice(5)}
            </span>
          {/if}
        </div>
        <div class="foot">
          <label class="toggle" title={t(lang, c.Enabled ? 'enabled' : 'disabled')}>
            <input type="checkbox" checked={c.Enabled} onchange={() => toggleEnabled(c)} />
            <span class="knob"></span>
          </label>
          <span class="muted" style="font-size:11px">ID {c.ID}</span>
          <div class="right">
            <button class="sm" onclick={() => test(c)} disabled={testing === c.Name || (c.Mode || 'broadcast') === 'template'} title={(c.Mode || 'broadcast') === 'template' ? t(lang, 'channelTestTemplateHint') : undefined}>
              {#if testing === c.Name}<span class="spin"></span>{:else}<Icon name="send" size={12} />{/if}
              {t(lang, 'test')}
            </button>
            <button class="sm" onclick={() => edit(c)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
            <button class="sm danger" onclick={() => (confirmDel = c.ID)}><Icon name="trash" size={12} /> {t(lang, 'delete')}</button>
          </div>
        </div>
      </div>
    {/each}
  </div>
{/if}

{#if importOpen}
  <Modal title={t(lang, 'channelImportTitle')} onclose={() => { importOpen = false; importReport = null; }} {lang}>
    <p class="hint">{t(lang, 'channelImportHint')}</p>
    <textarea class="code" rows="6" bind:value={importText} placeholder="discord://webhook_id/webhook_token&#10;ntfy://ntfy.example.com/ops&#10;smtp://user:pass@mail.example.com:587?from=a@b&to=c@d"></textarea>
    <div class="row" style="margin-top:10px">
      <button onclick={previewImport} disabled={importBusy}>{importBusy ? t(lang, 'loading') : t(lang, 'channelImportPreview')}</button>
      {#if importReport?.channels?.length}
        <button class="primary" onclick={applyImport} disabled={importBusy}>{t(lang, 'channelImportApply')}</button>
      {/if}
    </div>
    {#if importReport}
      <div style="margin-top:12px">
        <div class="lbl">{t(lang, 'channelImportPreviewTitle')}</div>
        {#if (importReport.channels ?? []).length}
          {#each importReport.channels as d (d.name)}
            <div class="row" style="gap:6px;margin:4px 0;font-size:12px">
              <span class="chip accent">{d.name}</span><span class="chip mono">{d.type}</span>
            </div>
          {/each}
        {:else}<p class="muted" style="font-size:12px">{t(lang, 'channelImportNothing')}</p>{/if}
        {#if (importReport.warnings ?? []).length}
          <div class="lbl" style="margin-top:8px">{t(lang, 'channelImportWarnings')}</div>
          {#each importReport.warnings as w}<p class="hint" style="margin:2px 0">{w}</p>{/each}
        {/if}
        {#if (importReport.unsupported ?? []).length}
          <div class="lbl" style="margin-top:8px;color:var(--warn)">{t(lang, 'channelImportUnsupported')}</div>
          {#each importReport.unsupported as u}<p class="hint" style="margin:2px 0;color:var(--warn)">{u}</p>{/each}
        {/if}
      </div>
    {/if}
  </Modal>
{/if}

{#if picking}
  <Modal title={t(lang, 'pickType')} onclose={() => { picking = false; pickQuery = ''; expandedCats = {}; }} wide>
    <input type="search" bind:value={pickQuery} placeholder={t(lang, 'pickTypeSearch')} aria-label={t(lang, 'pickTypeSearch')} style="margin-top:4px" />
    {#if pickGroups.length === 0}
      <p class="hint" style="margin-top:14px">{t(lang, 'pickTypeNoMatch')}</p>
    {:else}
      {#if !searching}
        <div class="row" style="justify-content:flex-end;margin-top:10px">
          <button type="button" class="sm ghost" onclick={toggleAllCats}>
            <Icon name={allCatsExpanded ? 'chevronsUp' : 'chevronDown'} size={13} />
            {t(lang, allCatsExpanded ? 'pickTypeCollapseAll' : 'pickTypeExpandAll')}
          </button>
        </div>
      {/if}
      {#each pickGroups as cat (cat.id)}
        {@const open = searching || !!expandedCats[cat.id]}
        <div style="margin-top:14px">
          {#if searching}
            <div class="cat-toggle cat-static">
              <span style="font-weight:700;font-size:13px">{cat.label[lang === 'en-US' ? 'en' : 'zh']}</span>
              <span class="muted" style="font-size:12px">{cat.items.length}</span>
            </div>
          {:else}
            <button type="button" class="cat-toggle" aria-expanded={open} onclick={() => toggleCat(cat.id)}>
              <span style="display:inline-flex;align-items:center;gap:8px">
                <Icon name={open ? 'chevronDown' : 'chevronRight'} size={14} />
                <span style="font-weight:700;font-size:13px">{cat.label[lang === 'en-US' ? 'en' : 'zh']}</span>
              </span>
              <span class="muted" style="font-size:12px">{cat.items.length}</span>
            </button>
          {/if}
          {#if open}
            <div class="grid2" style="margin-top:8px">
              {#each cat.items as item (item.type)}
                {@const meta = item.schema}
                <button class="item-card" style="text-align:left;cursor:pointer" onclick={() => startNew(item.type)}>
                  <div class="head">
                    <div class="ico"><Icon name={meta.icon} size={18} /></div>
                    <div class="ttl">
                      <div class="nm">{lang === 'en-US' ? meta.label.en : meta.label.zh}</div>
                      <div class="ty mono">{item.type}</div>
                    </div>
                  </div>
                  <div class="muted" style="font-size:12px">{lang === 'en-US' ? meta.desc.en : meta.desc.zh}</div>
                </button>
              {/each}
            </div>
          {/if}
        </div>
      {/each}
    {/if}
  </Modal>
{/if}

{#if confirmDel}
  <ConfirmDialog
    {lang}
    title={t(lang, 'deleteChannelTitle')}
    desc={t(lang, 'deleteChannelDesc')}
    onconfirm={doDelete}
    oncancel={() => (confirmDel = null)}
  />
{/if}

{#if editing}
  <Modal title={editing.ID ? `#${editing.ID} · ${editing.Name}` : `${t(lang, 'newChannel')} · ${typeMeta(editing.Type).label[lang === 'en-US' ? 'en' : 'zh']}`} onclose={closeEdit} dirty={isDirty} {lang}>
    <label class="lbl" for="lf1">{t(lang, 'channelName')}<span class="req">*</span></label>
    <input id="lf1" bind:value={editing.Name} placeholder="wecom-ops" />
    {#if (schemaFor(editing.Type)?.fields ?? []).some((f) => f.subLabel)}
      <label class="lbl" for="ch-mode">{t(lang, 'channelMode')}</label>
      <select id="ch-mode" bind:value={editing.Mode}>
        <option value="broadcast">{t(lang, 'channelModeBroadcast')}</option>
        <option value="template">{t(lang, 'channelModeTemplate')}</option>
      </select>
      <p class="hint">{t(lang, editing.Mode === 'template' ? 'channelModeTemplateHint' : 'channelModeBroadcastHint')}</p>
    {/if}

    {#if !editing.jsonMode && qrSupportsType(editing.Type)}
      <div style="margin-top:12px;padding:10px 12px;border:1px solid var(--border);border-radius:8px;background:var(--bg-raised);display:flex;align-items:center;gap:10px;flex-wrap:wrap">
        <button type="button" class="sm" onclick={startQr} disabled={qrStarting}>
          <Icon name="bot" size={13} /> {qrStarting ? t(lang, 'qrLoading') : t(lang, qrConnectKey(editing.Type))}
        </button>
        <span class="hint" style="margin:0">{t(lang, 'qrFlowHint')}</span>
      </div>
    {/if}

    {#if !editing.jsonMode}
      {#each schemaFor(editing.Type)?.fields ?? [] as f}
        <label class="lbl" for="fld-{f.key}">{fieldLabel(f, lang, editing.Mode || 'broadcast')}{#if f.required || ((editing.Mode || 'broadcast') !== 'template' && f.subLabel)}<span class="req">*</span>{/if}</label>
        {#if f.type === 'textarea'}
          <textarea id="fld-{f.key}" class="code" rows="6"
            bind:value={editing.fields[f.key]}
            placeholder={f.placeholder ?? ''}
          ></textarea>
        {:else}
          <input id="fld-{f.key}"
            type={f.type === 'secret' ? 'password' : 'text'}
            bind:value={editing.fields[f.key]}
            placeholder={f.placeholder ?? ''}
            autocomplete="off"
          />
        {/if}
        {#if f.type === 'secret' && editing.fields[f.key] === '***'}
          <p class="hint">{t(lang, 'maskHint')}</p>
        {/if}
      {/each}
      {#if (editing.extraKeys ?? []).length}
        <p class="hint mono">+{editing.extraKeys.join(', ')}</p>
      {/if}
    {:else}
      <label class="lbl" for="lf3">{t(lang, 'configJson')}</label>
      <textarea id="lf3" class="code" rows="8" bind:value={editing.configText}></textarea>
    {/if}

    <div class="row" style="margin-top:14px">
      <label class="toggle">
        <input type="checkbox" checked={editing.Enabled} onchange={(e) => (editing.Enabled = e.currentTarget.checked)} />
        <span class="knob"></span>
      </label>
      <span>{t(lang, editing.Enabled ? 'enabled' : 'disabled')}</span>
      <button class="sm ghost" style="margin-left:auto" onclick={toggleJsonMode}>
        {editing.jsonMode ? `← ${t(lang, 'formMode')}` : `${t(lang, 'jsonMode')} →`}
      </button>
    </div>

    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={save} disabled={saving}>{saving ? t(lang, 'loading') : t(lang, 'save')}</button>
    {/snippet}
  </Modal>
{/if}

{#if qr}
  <Modal title={t(lang, qrTitleKey(qr.type))} onclose={closeQr} {lang}>
    <p class="hint">{t(lang, qrHintKey(qr.type))}</p>
    {#if qr.qr_image}
      <div style="display:flex;justify-content:center;margin:12px 0">
        <img src={qr.qr_image} alt="QR" width="220" height="220" style="width:220px;height:220px;object-fit:contain;border-radius:8px;background:#fff;padding:6px" />
      </div>
    {:else if QR_ACTIVE.has(qr.status)}
      <div class="row" style="justify-content:center;margin:16px 0">
        <span class="spin"></span><span class="muted">{t(lang, 'qrLoading')}</span>
      </div>
    {/if}
    {#if qr.qr_text}
      <p class="hint mono" style="word-break:break-all">{qr.qr_text}</p>
    {/if}
    <p style="margin:10px 0 0;font-weight:600">{t(lang, qrStatusKey(qr.status))}</p>
    {#if qr.message && (qr.status === 'error' || qr.status === 'blocked')}
      <p class="hint" style="color:var(--bad);word-break:break-word">{qr.message}</p>
    {/if}
    {#if qr.status === 'need_verifycode'}
      <div class="row" style="margin-top:10px;align-items:stretch">
        <input style="flex:1;min-width:140px" bind:value={qr.code} placeholder={t(lang, 'qrCodePlaceholder')} aria-label={t(lang, 'qrCodePlaceholder')} inputmode="numeric" autocomplete="one-time-code" />
        <button class="primary" onclick={submitQrCode} disabled={qr.busy}>{qr.busy ? t(lang, 'loading') : t(lang, 'qrSubmitCode')}</button>
      </div>
      {#if qr.error}<p class="hint" style="color:var(--bad)">{qr.error}</p>{/if}
    {/if}
    {#if qr.status === 'expired' || qr.status === 'blocked' || qr.status === 'error'}
      <div class="row" style="margin-top:12px">
        <button onclick={startQr} disabled={qrStarting}>
          <Icon name="refresh" size={12} /> {qrStarting ? t(lang, 'qrLoading') : t(lang, 'qrRefresh')}
        </button>
      </div>
    {/if}
  </Modal>
{/if}
