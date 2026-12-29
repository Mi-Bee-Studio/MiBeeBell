<script>
  import { api, friendlyMessage } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { channelSchemas, schemaFor, fieldLabel } from '../lib/channelSchema.js';
  import { channelSnapshot } from '../lib/editSnap.js';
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

  const TYPES = Object.keys(channelSchemas);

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
    <button class="primary" onclick={() => (picking = true)}><Icon name="plus" size={14} /> {t(lang, 'newChannel')}</button>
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
      <button class="primary" onclick={() => (picking = true)}>{t(lang, 'newChannel')}</button>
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
  <Modal title={t(lang, 'pickType')} onclose={() => (picking = false)}>
    <div class="grid2" style="margin-top:8px">
      {#each TYPES as ty}
        {@const meta = channelSchemas[ty]}
        <button class="item-card" style="text-align:left;cursor:pointer" onclick={() => startNew(ty)}>
          <div class="head">
            <div class="ico"><Icon name={meta.icon} size={18} /></div>
            <div class="ttl">
              <div class="nm">{lang === 'en-US' ? meta.label.en : meta.label.zh}</div>
              <div class="ty mono">{ty}</div>
            </div>
          </div>
          <div class="muted" style="font-size:12px">{lang === 'en-US' ? meta.desc.en : meta.desc.zh}</div>
        </button>
      {/each}
    </div>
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
  <Modal title={editing.ID ? `#${editing.ID} · ${editing.Name}` : `${t(lang, 'newChannel')} · ${typeMeta(editing.Type).label[lang === 'en-US' ? 'en' : 'zh']}`} onclose={() => (editing = null)} dirty={isDirty} {lang}>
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
