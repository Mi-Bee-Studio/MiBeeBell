<script>
  // Per-person subscriptions (P2 subscription layer): who receives which
  // notifications, where and when. Rules stay the broadcast face; every
  // subscription narrows the stream to one person's slice, delivered to
  // their own address on an existing channel, with quiet hours.
  import { api, sevLabel } from '../lib/api.js';
  import { t, tf } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { matchHints, selectorSentence } from '../lib/matchGuide.js';
  import { sortedStringify } from '../lib/editSnap.js';
  import { visibleTags, matchFromEditor, exprErrorView, exprBlocksSave, isExprError } from '../lib/ruleExpr.js';
  import {
    blankSubscription, draftFrom, recipientFieldsFor, bodyFrom, validateSubscriptionDraft,
    destinationLabel, windowLabel,
  } from '../lib/subscriptionForm.js';
  import Modal from '../components/Modal.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';

  let { lang = 'zh-CN', onnav } = $props();
  let hints = $state({ sources: [], types: [], tags: [] });

  let subs = $state([]);
  let channels = $state([]);      // [{Name, Type, Enabled}]
  let recipientKeys = $state({}); // channel type → per-person fields (server truth)
  let stats = $state({});         // subscription id → 24h counters
  let loaded = $state(false);
  let editing = $state(null);     // editor draft
  let editSnap = '';
  let saving = $state(false);
  let testing = $state(0);        // subscription id being tested
  let confirmDel = $state(null);
  let exprOpen = $state(false);

  // selector-only hit preview (same dry run as the silence form)
  let hits = $state(null);
  let exprErr = $state(null);
  let hitSeq = 0;
  let hitTimer;

  const SEVS = ['', 'info', 'warning', 'error', 'critical'];

  async function load() {
    try {
      const [s, c, ev, tk] = await Promise.all([
        api.listSubscriptions(), api.listChannels(),
        api.events('?limit=200').catch(() => ({})),
        api.listIngestTokens().catch(() => ({})),
      ]);
      subs = s.subscriptions ?? [];
      recipientKeys = s.recipient_keys ?? {};
      stats = s.stats ?? {};
      channels = (c.channels ?? []).map((x) => ({ Name: x.Name, Type: x.Type, Enabled: x.Enabled, Mode: x.Mode || 'broadcast' }));
      hints = matchHints({ events: ev.events ?? [], tokens: tk.tokens ?? [], rules: [] });
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { loaded = true; }
  }

  function typeOf(name) { return channels.find((c) => c.Name === name)?.Type ?? ''; }
  function channelExists(name) { return channels.some((c) => c.Name === name); }

  let fields = $derived(editing ? recipientFieldsFor(typeOf(editing.Channel), recipientKeys) : []);
  let chMode = $derived(editing ? (channels.find((c) => c.Name === editing.Channel)?.Mode ?? 'broadcast') : 'broadcast');
  let exprBlocked = $derived(editing && exprBlocksSave(exprErr, editing.Match?.expr));

  function pickHint(kind, val) {
    if (!editing) return;
    if (kind === 'source') editing.Match.source = val;
    else if (kind === 'type') editing.Match.type = val;
    else if (kind === 'tag') {
      const cur = editing.TagsText.split(',').map((x) => x.trim()).filter(Boolean);
      const key = val.split('=')[0];
      editing.TagsText = [...cur.filter((x) => x.split('=')[0] !== key), val].join(', ');
    }
  }
  let currentSelector = $derived(editing ? selectorSentence(editing.Match, editing.TagsText, lang) : '');

  function open(draft) {
    hits = null;
    exprErr = null;
    exprOpen = !!draft.Match.expr;
    editing = draft;
    editSnap = sortedStringify(editing);
  }
  function startNew() {
    const d = blankSubscription();
    if (channels.length === 1) d.Channel = channels[0].Name;
    open(d);
  }
  function edit(s) { open(draftFrom(s)); }
  function isDirty() { return editing ? sortedStringify(editing) !== editSnap : false; }

  $effect(() => {
    if (!editing) return;
    const match = matchFromEditor({ ...editing.Match, tagsText: editing.TagsText });
    clearTimeout(hitTimer);
    if (!match.source && !match.type && !Object.keys(match.tags).length && !match.expr.trim()) {
      hits = null;
      exprErr = null;
      return;
    }
    hitTimer = setTimeout(async () => {
      const seq = ++hitSeq;
      try {
        const res = await api.previewRule({ match });
        if (seq !== hitSeq) return;
        hits = { scanned: res.scanned ?? 0, matched: res.matched ?? 0 };
        exprErr = null;
      } catch (e) {
        if (seq !== hitSeq) return;
        hits = null;
        exprErr = isExprError(e) ? exprErrorView(e.body, match.expr) : null;
      }
    }, 450);
    return () => clearTimeout(hitTimer);
  });

  async function save() {
    const errs = validateSubscriptionDraft(editing);
    if (errs.length) { toast.bad(t(lang, `subErr${errs[0][0].toUpperCase()}${errs[0].slice(1)}`)); return; }
    saving = true;
    const body = bodyFrom(editing, typeOf(editing.Channel), recipientKeys);
    try {
      if (editing.ID) await api.updateSubscription(editing.ID, body);
      else await api.createSubscription(body);
      editing = null;
      toast.ok(t(lang, 'subSaved'));
      await load();
    } catch (e) {
      if (isExprError(e)) {
        exprErr = exprErrorView(e.body, body.Match.expr);
        exprOpen = true;
        toast.bad(t(lang, 'exprErrGeneric'));
      } else toast.bad(e.friendly || e.message);
    } finally { saving = false; }
  }

  async function toggleEnabled(s) {
    const draft = draftFrom(s);
    draft.Enabled = !s.Enabled;
    try {
      await api.updateSubscription(s.ID, bodyFrom(draft, typeOf(s.Channel), recipientKeys));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  async function sendTest(s) {
    testing = s.ID;
    try {
      await api.testSubscription(s.ID);
      toast.ok(tf(lang, 'subTestSent', { name: s.Name }));
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { testing = 0; }
  }

  async function doDelete() {
    try {
      await api.deleteSubscription(confirmDel);
      confirmDel = null;
      toast.ok(t(lang, 'deleted'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  function selectorLabel(s) {
    const m = s.Match ?? {};
    const parts = [];
    if (m.source) parts.push(m.source);
    if (m.type) parts.push(m.type);
    for (const [k, v] of Object.entries(visibleTags(m.tags))) parts.push(`${k}=${v}`);
    if (m.severity_gte) parts.push(`≥${m.severity_gte}`);
    if (parts.length) return parts.join(' · ');
    return m.expr ? '' : '*';
  }

  function statLine(s) {
    const st = stats[s.ID] ?? stats[String(s.ID)];
    if (!st) return '';
    return tf(lang, 'subStats24h', { d: st.Delivered ?? 0, h: st.Held ?? 0, x: st.Dropped ?? 0, f: st.Failed ?? 0 });
  }

  load();
</script>

<div class="page-head">
  <div>
    <h1><Icon name="users" size={19} /> {t(lang, 'navSubscriptions')}</h1>
    <div class="sub">{subs.length} {t(lang, 'subCountUnit')}</div>
  </div>
  <button class="primary" onclick={startNew}><Icon name="plus" size={14} /> {t(lang, 'newSubscription')}</button>
</div>

<p class="hint intro">{t(lang, 'subIntro')}</p>

{#if !loaded}
  <div class="grid2" aria-busy="true" aria-label={t(lang, 'loading')}>
    {#each Array(2) as _}
      <div class="skel skel-card" style="height:120px"></div>
    {/each}
  </div>
{:else if subs.length === 0}
  <EmptyState art="route" title={t(lang, 'emptySubTitle')} desc={t(lang, 'emptySubDesc')}>
    {#snippet action()}
      <button class="primary" onclick={startNew}>{t(lang, 'newSubscription')}</button>
    {/snippet}
  </EmptyState>
{:else}
  <div class="grid2">
    {#each subs as s (s.ID)}
      <div class="item-card" class:off={!s.Enabled}>
        <div class="head">
          <div class="ico"><Icon name="users" size={18} /></div>
          <div class="ttl">
            <div class="nm">{s.Name}</div>
            <div class="ty">{selectorLabel(s)}</div>
            {#if s.Match?.expr}<div class="ty mono expr-line" title={s.Match.expr}>ƒ {s.Match.expr}</div>{/if}
          </div>
          <label class="toggle" title={t(lang, s.Enabled ? 'enabled' : 'disabled')}>
            <input type="checkbox" checked={s.Enabled} onchange={() => toggleEnabled(s)} />
            <span class="knob"></span>
          </label>
        </div>
        <div class="body">
          <span class="chip accent" title={destinationLabel(s)}>→ {destinationLabel(s)}</span>
          {#if !channelExists(s.Channel)}
            <span class="chip warn-chip"><Icon name="alert" size={11} /> {t(lang, 'subChannelMissing')}</span>
          {/if}
          {#if s.QuietHours}
            <span class="chip"><Icon name="moon" size={11} /> {windowLabel(s.QuietHours)}</span>
            {#if s.CriticalBypass}<span class="chip">{t(lang, 'subCritChip')}</span>{/if}
          {/if}
          {#if s.NotifyResolved}<span class="chip"><Icon name="check" size={11} /> {t(lang, 'subResolvedChip')}</span>{/if}
        </div>
        <div class="foot">
          {#if statLine(s)}
            <span class="stat" title={statLine(s)}>{statLine(s)}</span>
          {:else}
            <span class="muted" style="font-size:11px">ID {s.ID}</span>
          {/if}
          <div class="right">
            <button class="sm" onclick={() => sendTest(s)} disabled={testing === s.ID}><Icon name="send" size={12} /> {t(lang, 'test')}</button>
            <button class="sm" onclick={() => edit(s)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
            <button class="sm danger" onclick={() => (confirmDel = s.ID)}><Icon name="trash" size={12} /> {t(lang, 'delete')}</button>
          </div>
        </div>
      </div>
    {/each}
  </div>
{/if}

{#if confirmDel}
  <ConfirmDialog {lang} title={t(lang, 'subDeleteTitle')} desc={t(lang, 'subDeleteDesc')}
    onconfirm={doDelete} oncancel={() => (confirmDel = null)} />
{/if}

{#if editing}
  <Modal title={editing.ID ? `#${editing.ID} · ${editing.Name}` : t(lang, 'newSubscription')}
    onclose={() => (editing = null)} dirty={isDirty} {lang}>
    <label class="lbl" for="sf-name">{t(lang, 'subName')}<span class="req">*</span></label>
    <input id="sf-name" bind:value={editing.Name} placeholder={t(lang, 'subNamePh')} />

    <p class="sec">{t(lang, 'subWhat')}</p>
    <div class="field-grid">
      <div>
        <label class="lbl" for="sf-src">{t(lang, 'matchSource')}</label>
        <input id="sf-src" bind:value={editing.Match.source} aria-describedby="sf-src-hint"
          placeholder={hints.sources[0] ? `${hints.sources[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
        <p class="hint" id="sf-src-hint">{t(lang, 'matchSourceHint')}</p>
        {#if hints.sources.length}<div class="suggest-row">
          {#each hints.sources.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('source', val)}>{val}</button>{/each}
        </div>{/if}
      </div>
      <div>
        <label class="lbl" for="sf-type">{t(lang, 'matchType')}</label>
        <input id="sf-type" bind:value={editing.Match.type} aria-describedby="sf-type-hint"
          placeholder={hints.types[0] ? `${hints.types[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
        <p class="hint" id="sf-type-hint">{t(lang, 'matchTypeHint')}</p>
        {#if hints.types.length}<div class="suggest-row">
          {#each hints.types.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('type', val)}>{val}</button>{/each}
        </div>{/if}
      </div>
    </div>
    <div class="field-grid">
      <div>
        <label class="lbl" for="sf-sev">{t(lang, 'matchSeverity')}</label>
        <select id="sf-sev" bind:value={editing.Match.severity_gte}>
          {#each SEVS as sv}
            <option value={sv}>{sv ? sevLabel(lang, sv) : `— (${t(lang, 'all')})`}</option>
          {/each}
        </select>
      </div>
      <div>
        <label class="lbl" for="sf-tags">{t(lang, 'matchTags')}</label>
        <input id="sf-tags" bind:value={editing.TagsText} aria-describedby="sf-tags-hint"
          placeholder={hints.tags[0] ? hints.tags.slice(0, 2).join(', ') : 'k=v, k2=v2'} />
        <p class="hint" id="sf-tags-hint">{t(lang, 'matchTagsGuide')}</p>
        {#if hints.tags.length}<div class="suggest-row">
          {#each hints.tags.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('tag', val)}>{val}</button>{/each}
        </div>{/if}
      </div>
    </div>
    <details class="expr-box" bind:open={exprOpen}>
      <summary>{t(lang, 'matchExpr')}</summary>
      <textarea rows="2" class="code" spellcheck="false" bind:value={editing.Match.expr}
        aria-label={t(lang, 'matchExpr')} aria-invalid={exprErr ? 'true' : undefined}
        aria-describedby="sf-expr-hint" placeholder={hints.exprExamples[0] || ''}></textarea>
      <p class="hint" id="sf-expr-hint">{t(lang, 'matchExprGuide')}</p>
      {#if exprErr}
        <div class="expr-err" role="alert">
          <Icon name="alert" size={12} />
          {tf(lang, exprErr.key, { detail: exprErr.detail })} · {tf(lang, 'exprErrAt', { col: exprErr.col })}
          <code class="caret">{exprErr.before}<mark>▸</mark>{exprErr.after}</code>
        </div>
      {/if}
      <div class="ex-row">
        <span class="hint">{t(lang, 'matchExprExamples')}</span>
        {#each hints.exprExamples as ex}
          <button type="button" class="chip clickable mono" onclick={() => (editing.Match.expr = ex)}>{ex}</button>
        {/each}
      </div>
    </details>
    <p class="hint">{t(lang, 'subSelectorHint')} {tf(lang, 'previewCurrent', { expr: currentSelector })}</p>
    {#if hits}
      <p class="hint hits" aria-live="polite"><Icon name="eye" size={12} /> {tf(lang, 'previewSub', { n: hits.scanned, m: hits.matched })}</p>
    {/if}

    <p class="sec">{t(lang, 'subWhere')}</p>
    <label class="lbl" for="sf-ch">{t(lang, 'navChannels')}<span class="req">*</span></label>
    {#if channels.length === 0}
      <p class="hint">{t(lang, 'channelMissingGuide')}</p>
      <button type="button" onclick={() => onnav?.('/channels')}>{t(lang, 'goCreateChannel')}</button>
    {/if}
    <select id="sf-ch" bind:value={editing.Channel}>
      <option value="">{t(lang, 'subChannelPick')}</option>
      {#each channels as c (c.Name)}
        <option value={c.Name}>{c.Name} · {c.Type}{c.Mode === 'template' ? ` · ${t(lang, 'channelModeTemplate')}` : ''}{c.Enabled ? '' : ` (${t(lang, 'disabled')})`}</option>
      {/each}
    </select>
    {#if editing.Channel}
      {#if fields.length}
        <p class="hint">{t(lang, chMode === 'template' ? 'subChannelTemplateHint' : 'subChannelHint')}</p>
        {#each fields as f (f.key)}
          <label class="lbl" for={`sf-ov-${f.key}`}>{lang === 'en-US' ? f.label.en : f.label.zh}{#if chMode === 'template'}<span class="req">*</span>{/if}</label>
          <input id={`sf-ov-${f.key}`} type={f.secret ? 'password' : 'text'} autocomplete="off"
            bind:value={editing.Overrides[f.key]} placeholder={f.placeholder} />
          {#if f.masked && editing.Overrides[f.key] === '***'}<p class="hint">{t(lang, 'subMaskedKeep')}</p>{/if}
        {/each}
      {:else}
        <p class="hint">{t(lang, 'subNoRecipient')}</p>
      {/if}
    {/if}

    <p class="sec">{t(lang, 'subWhen')}</p>
    <div class="row opt">
      <label class="toggle"><input type="checkbox" bind:checked={editing.QuietOn} /><span class="knob"></span></label>
      <span>{t(lang, 'subQuietOn')}</span>
    </div>
    {#if editing.QuietOn}
      <label class="lbl" for="sf-quiet">{t(lang, 'subQuietHours')}</label>
      <input id="sf-quiet" class="mono" bind:value={editing.QuietHours} placeholder="23:00-07:00" />
      <p class="hint">{t(lang, 'subQuietHint')}</p>
      <div class="row opt">
        <label class="toggle"><input type="checkbox" bind:checked={editing.CriticalBypass} /><span class="knob"></span></label>
        <span>{t(lang, 'subCriticalBypass')}</span>
      </div>
      <div class="row opt">
        <label class="toggle"><input type="checkbox" bind:checked={editing.QuietDigest} /><span class="knob"></span></label>
        <span>{t(lang, 'subQuietDigest')}</span>
      </div>
    {/if}
    <div class="row opt" style="margin-top:12px">
      <label class="toggle"><input type="checkbox" bind:checked={editing.NotifyResolved} /><span class="knob"></span></label>
      <span>{t(lang, 'subNotifyResolved')}</span>
    </div>
    <p class="hint">{t(lang, 'subResolvedHint')}</p>
    <div class="row opt">
      <label class="toggle"><input type="checkbox" bind:checked={editing.Enabled} /><span class="knob"></span></label>
      <span>{t(lang, editing.Enabled ? 'enabled' : 'disabled')}</span>
    </div>

    {#snippet footer(close)}
      <button onclick={close}>{t(lang, 'cancel')}</button>
      <button class="primary" onclick={save} disabled={saving || exprBlocked}
        title={exprBlocked ? t(lang, 'exprFixToSave') : undefined}>{saving ? t(lang, 'loading') : t(lang, 'save')}</button>
    {/snippet}
  </Modal>
{/if}

<style>
  .intro { margin: -4px 0 14px; max-width: 760px; }
  .sec { margin: 16px 0 2px; font-size: var(--fs-sm); font-weight: 600; color: var(--text-2); border-top: 1px solid var(--border); padding-top: 10px; }
  .opt { gap: 8px; margin-top: 8px; font-size: var(--fs-sm); }
  .hits { display: flex; align-items: center; gap: 5px; color: var(--text-2); }
  .expr-line { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; color: var(--ai); }
  .expr-box { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 8px 10px; background: var(--bg); }
  .expr-box summary { cursor: pointer; font-size: var(--fs-sm); color: var(--text-2); font-weight: 600; }
  .expr-box[open] summary { margin-bottom: 8px; }
  .expr-err { margin-top: 6px; padding: 6px 8px; border-radius: var(--radius-sm); background: var(--bad-soft); color: var(--bad); font-size: var(--fs-sm); display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
  .caret { font-family: var(--mono); color: var(--text); background: var(--bg-raised); padding: 1px 6px; border-radius: var(--radius-sm); white-space: pre; }
  .caret mark { background: none; color: var(--bad); font-weight: 700; }
  .ex-row { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; margin-top: 6px; }
  .ex-row .chip { font-family: var(--mono); background: var(--bg-raised); }
  .chip.warn-chip { color: var(--warn); background: var(--warn-soft); border-color: transparent; }
  .stat { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--muted); font-size: 11px; }
</style>
