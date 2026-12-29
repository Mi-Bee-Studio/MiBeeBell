<script>
  import { onDestroy } from 'svelte';
  import { api, sevColor, sevLabel } from '../lib/api.js';
  import { live } from '../lib/live.js';
  import { hitFromSSE } from '../lib/rulesHit.js';
  import { t, tf } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { ruleSnapshot } from '../lib/editSnap.js';
  import { matchHints, selectorSentence } from '../lib/matchGuide.js';
  import {
    formatTags, visibleTags, matchFromEditor, exprErrorView, exprBlocksSave, isExprError, previewView,
  } from '../lib/ruleExpr.js';
  import Modal from '../components/Modal.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';
  import FlowGraph from '../components/FlowGraph.svelte';

  let { lang = 'zh-CN', prefill = null, onprefillconsumed, onnav } = $props();
  let hints = $state({ sources: [], types: [], tags: [] });

  let rules = $state([]);
  let channels = $state([]);   // available channel names for the picker
  let loaded = $state(false);  // first-load gate → skeleton, no empty flash
  let editing = $state(null);  // rule object under edit (+ editor-only TagsText)
  let editSnap = '';           // snapshot at open → Modal discard guard
  let confirmDel = $state(null);
  let saving = $state(false);
  let exprOpen = $state(false); // advanced expression section expanded
  let perRule = $state({});       // rule ID → dry-run preview (why it hits)
  let explain = $state(null);     // rule whose hit explanation is open
  let hitFlash = $state(null);    // latest live SSE hit for the flash animation
  let hitTimer;

  // hit preview: debounced dry-run of the current selector against recent
  // events; previewErr holds an inline expression error (with caret).
  let preview = $state(null);
  let previewErr = $state(null);
  let previewBusy = $state(false);
  let previewSeq = 0;
  let previewTimer;
  // the save button gives way while the bad expression is unchanged (an
  // edit releases it immediately; the server re-validates on save anyway)
  let exprBlocked = $derived(editing && exprBlocksSave(previewErr, editing.Match?.expr));

  const SEVS = ['', 'info', 'warning', 'error', 'critical'];

  async function load() {
    try {
      const [r, c, ev, tk] = await Promise.all([
        api.listRules(), api.listChannels(),
        api.events('?limit=200').catch(() => ({})),
        api.listIngestTokens().catch(() => ({})),
      ]);
      rules = r.rules ?? [];
      channels = (c.channels ?? []).filter((x) => (x.Mode ?? 'broadcast') !== 'template').map((x) => x.Name);
      hints = matchHints({ events: ev.events ?? [], tokens: tk.tokens ?? [], rules: rules });
      // Per-rule authoritative dry run so each card can show real hit counts
      // and the user can see why a catch-all like feishu-all wins traffic.
      const pairs = await Promise.all(rules.map(async (r) => {
        try {
          const res = await api.previewRule({ match: r.Match, rule_id: r.ID, priority: Number(r.Priority ?? 100) });
          return [r.ID, previewView(res)];
        } catch { return [r.ID, null]; }
      }));
      perRule = Object.fromEntries(pairs);
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { loaded = true; }
  }

  function blank() {
    return {
      Name: '', Match: { source: '', type: '', severity_gte: '', expr: '' }, TagsText: '',
      Channels: [], CooldownSeconds: 300, DedupSeconds: 60,
      EscalateAfterSeconds: 0, EscalateTo: [], EscalationChannels: [],
      PersistFilter: 1, NotifyResolved: true, Enabled: true, Priority: 100,
    };
  }

  function open(draft) {
    preview = null;
    previewErr = null;
    exprOpen = !!draft.Match.expr;
    editing = draft;
    editSnap = ruleSnapshot(editing);
  }

  function startNew() { open(blank()); }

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

  function edit(r) {
    const draft = JSON.parse(JSON.stringify(r));
    draft.Match = { source: '', type: '', severity_gte: '', expr: '', ...(draft.Match ?? {}) };
    draft.TagsText = formatTags(draft.Match.tags);
    draft.Channels = draft.Channels ?? [];
    draft.EscalateTo = draft.EscalateTo ?? [];
    open(draft);
  }

  // notification card → "create rule from this": prefill source + the
  // event's real type. Notifications carry neither type nor tags, so the
  // event is fetched by id; a pruned event leaves a source-only draft. (The
  // old prefill derived the type from source_ref — a device id — which
  // produced a rule that could never match.) Runs once at init; the parent
  // clears `prefill` via the callback.
  async function applyPrefill() {
    if (!prefill) return;
    const p = JSON.parse(JSON.stringify(prefill));
    onprefillconsumed?.();
    const draft = blank();
    draft.Match.source = p.Source ?? '';
    if (p.EventID) {
      try {
        const ev = await api.getEvent(p.EventID);
        draft.Match.source = ev.Source || draft.Match.source;
        draft.Match.type = ev.Type ?? '';
      } catch (e) {
        if (e.status === 404) toast.info(t(lang, 'rulePrefillNoEvent'));
        else toast.bad(e.friendly || e.message);
      }
    }
    open(draft);
  }
  applyPrefill();

  // discard guard for Esc / overlay / X: anything but the open-time snapshot
  function isDirty() { return editing ? ruleSnapshot(editing) !== editSnap : false; }

  function toggleChannel(list, name) {
    const i = list.indexOf(name);
    if (i >= 0) list.splice(i, 1); else list.push(name);
    editing = editing; // trigger reactivity for array mutation
  }

  function currentMatch() {
    return matchFromEditor({ ...editing.Match, tagsText: editing.TagsText });
  }

  // re-run the preview whenever the selector or priority changes
  $effect(() => {
    if (!editing) return;
    const body = {
      match: currentMatch(),
      rule_id: editing.ID ?? 0,
      priority: Number(editing.Priority ?? 100) || 0,
    };
    clearTimeout(previewTimer);
    previewTimer = setTimeout(() => runPreview(body), 450);
    return () => clearTimeout(previewTimer);
  });

  async function runPreview(body) {
    const seq = ++previewSeq;
    previewBusy = true;
    try {
      const res = await api.previewRule(body);
      if (seq !== previewSeq) return;
      preview = previewView(res);
      previewErr = null;
    } catch (e) {
      if (seq !== previewSeq) return;
      preview = null;
      previewErr = isExprError(e) ? exprErrorView(e.body, body.match.expr) : null;
    } finally {
      if (seq === previewSeq) previewBusy = false;
    }
  }

  async function save() {
    if (!editing.Name.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    saving = true;
    const body = {
      ...editing,
      Match: currentMatch(),
      Channels: editing.Channels ?? [],
      EscalateTo: (editing.EscalateTo ?? []).filter(Boolean),
    };
    delete body.EscalationChannels;
    delete body.TagsText;
    try {
      if (editing.ID) await api.updateRule(editing.ID, body);
      else await api.createRule(body);
      editing = null;
      toast.ok(t(lang, 'ruleSaved'));
      await load();
    } catch (e) {
      if (isExprError(e)) {
        previewErr = exprErrorView(e.body, body.Match.expr);
        exprOpen = exprOpen || !!body.Match.expr;
        toast.bad(t(lang, 'exprErrGeneric'));
      } else toast.bad(e.friendly || e.message);
    }
    finally { saving = false; }
  }

  async function toggleEnabled(r) {
    const next = !r.Enabled;
    try {
      await api.updateRule(r.ID, { ...r, Enabled: next });
      r.Enabled = next;
      rules = rules;
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  async function doDelete() {
    try {
      await api.deleteRule(confirmDel);
      confirmDel = null;
      toast.ok(t(lang, 'deleted'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  // card label: source · type · visible tags; "*" only when the rule truly
  // matches everything (an expression-only rule shows its expression line).
  function matchLabel(r) {
    const parts = [];
    if (r.Match?.source) parts.push(`${r.Match.source}`);
    if (r.Match?.type) parts.push(`${r.Match.type}`);
    for (const [k, v] of Object.entries(visibleTags(r.Match?.tags))) parts.push(`${k}=${v}`);
    if (parts.length) return parts.join(' · ');
    return r.Match?.expr ? '' : '*';
  }

  function countList(list) {
    return list.map((x) => `${x.rule} ×${x.count}`).join(lang === 'en-US' ? ', ' : '、');
  }

  const priorityOrder = $derived([...rules].sort((a, b) =>
    Number(a.Priority ?? 100) - Number(b.Priority ?? 100) || Number(a.ID) - Number(b.ID)));
  function orderOf(r) { return priorityOrder.findIndex((x) => x.ID === r.ID) + 1; }
  function isCatchAll(r) {
    const m = r.Match ?? {};
    return !m.source && !m.type && !m.severity_gte && !m.expr && !Object.keys(m.tags ?? {}).length;
  }
  function conditionOf(r) {
    return isCatchAll(r) ? t(lang, 'ruleCatchAll') : selectorSentence(r.Match, formatTags(r.Match?.tags), lang);
  }
  function sampleSources(p) {
    return [...new Set((p?.samples ?? []).map((s) => s.source).filter(Boolean))].slice(0, 6).join(', ');
  }

  // Live hit animation: the moment an SSE notification is attributed to a
  // rule, flash its card and show a transient "Hit +1 · source" badge.
  const offLive = live.subscribe((ev) => {
    const hit = hitFromSSE(ev);
    if (!hit) return;
    hitFlash = { ...hit, at: Date.now() };
    clearTimeout(hitTimer);
    hitTimer = setTimeout(() => (hitFlash = null), 1400);
  });
  onDestroy(() => { offLive(); clearTimeout(hitTimer); });

  load();
</script>

<div class="page-head">
  <div>
    <h1><Icon name="route" size={19} /> {t(lang, 'navRules')}</h1>
    <div class="sub">{rules.length} {t(lang, 'ruleCountUnit')}</div>
  </div>
  <button class="primary" onclick={startNew}><Icon name="plus" size={14} /> {t(lang, 'newRule')}</button>
</div>

<p class="hint intro">{t(lang, 'rulesIntro')} · {t(lang, 'ruleLiveHint')}</p>

<FlowGraph {lang} scope="rules" />

{#if !loaded}
  <div class="grid2" aria-busy="true" aria-label={t(lang, 'loading')}>
    {#each Array(4) as _}
      <div class="skel skel-card" style="height:120px"></div>
    {/each}
  </div>
{:else if rules.length === 0}
  <EmptyState art="route" title={t(lang, 'emptyRuleTitle')} desc={t(lang, 'emptyRuleDesc')}>
    {#snippet action()}
      <button class="primary" onclick={startNew}>{t(lang, 'newRule')}</button>
    {/snippet}
  </EmptyState>
{:else}
  <div class="grid2">
    {#each rules as r (r.ID)}
      <div class="item-card" class:off={!r.Enabled} class:just-hit={hitFlash?.ruleID === r.ID}>
        <div class="head">
          <div class="ico"><Icon name="route" size={18} /></div>
          <div class="ttl">
            <div class="nm">
              {r.Name}
              {#if hitFlash?.ruleID === r.ID}
                <span class="hit-badge" role="status">{t(lang, 'ruleHitNow')}{hitFlash.source ? ` · ${hitFlash.source}` : ''}</span>
              {/if}
            </div>
            <div class="ty" class:catch-all={isCatchAll(r)}>{conditionOf(r)}</div>
            <div class="ty muted">{tf(lang, 'rulePriorityOrder', { i: orderOf(r), n: rules.length, p: r.Priority ?? 100 })}</div>
            {#if r.Match?.expr}<div class="ty mono expr-line" title={r.Match.expr}>ƒ {r.Match.expr}</div>{/if}
          </div>
          <label class="toggle" title={t(lang, r.Enabled ? 'enabled' : 'disabled')}>
            <input type="checkbox" checked={r.Enabled} onchange={() => toggleEnabled(r)} />
            <span class="knob"></span>
          </label>
        </div>
        <div class="body">
          {#each (r.Channels ?? []) as ch}
            <span class="chip accent">→ {ch}</span>
          {:else}
            <span class="chip"><Icon name="minus" size={11} /> {t(lang, 'targetChannels')}</span>
          {/each}
          <span class="chip" title={t(lang, 'cooldown')}><Icon name="clock" size={11} /> {r.CooldownSeconds ?? 0}s</span>
          {#if r.EscalateAfterSeconds}<span class="chip" title={t(lang, 'escalateAfter')}><Icon name="chevronsUp" size={11} /> {r.EscalateAfterSeconds}s → {(r.EscalateTo ?? []).join(', ') || '?'}</span>{/if}
          <span class="chip" title={t(lang, 'priority')}>#{r.Priority ?? 100}</span>
          {#if perRule[r.ID]}
            <span class="chip" title={tf(lang, 'ruleHitSummary', {
              scanned: perRule[r.ID].scanned, matched: perRule[r.ID].matched,
              wins: perRule[r.ID].wins, shadowed: perRule[r.ID].shadowed,
            })}><Icon name="eye" size={11} /> {perRule[r.ID].matched} / {perRule[r.ID].wins}</span>
          {/if}
        </div>
        <div class="foot">
          <span class="muted" style="font-size:11px">ID {r.ID}</span>
          <button class="sm ghost" onclick={() => (explain = r)}><Icon name="eye" size={12} /> {t(lang, 'ruleWhyHit')}</button>
          <div class="right">
            <button class="sm" onclick={() => edit(r)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
            <button class="sm danger" onclick={() => (confirmDel = r.ID)}><Icon name="trash" size={12} /> {t(lang, 'delete')}</button>
          </div>
        </div>
      </div>
    {/each}
  </div>
{/if}

{#if explain}
  {@const p = perRule[explain.ID]}
  <Modal title={`${explain.Name} · ${t(lang, 'ruleWhyHit')}`} onclose={() => (explain = null)} {lang}>
    <p class="hint">{isCatchAll(explain) ? t(lang, 'ruleWhyHitCatchAll') : t(lang, 'ruleWhyHitSelector')}</p>
    <p class="hint"><strong>{tf(lang, 'previewCurrent', { expr: conditionOf(explain) })}</strong></p>
    <p class="hint">{tf(lang, 'rulePriorityOrder', { i: orderOf(explain), n: rules.length, p: explain.Priority ?? 100 })}</p>
    {#if p}
      <p class="hint"><Icon name="eye" size={12} /> {tf(lang, 'ruleHitSummary', {
        scanned: p.scanned, matched: p.matched, wins: p.wins, shadowed: p.shadowed,
      })}</p>
      {#if sampleSources(p)}<p class="hint">{tf(lang, 'ruleHitSources', { list: sampleSources(p) })}</p>{/if}
      {#if p.takenFrom?.length}<p class="hint">{t(lang, 'previewTakenFrom')} {countList(p.takenFrom)}</p>{/if}
      {#if p.shadowedBy?.length}<p class="hint">↳ {countList(p.shadowedBy)}</p>{/if}
      {#if p.samples?.length}
        <ul class="pv-samples">
          {#each p.samples.slice(0, 5) as smp (smp.id)}
            <li>
              <span class="pv-dot" style="background:{sevColor(smp.severity)}"></span>
              <span class="mono">{smp.source}</span>
              <span class="muted">· {smp.type} ·</span>
              <span class="pv-title">{smp.title}</span>
              {#if p.ranked}<span class="pv-to" class:pv-ok-text={smp.wins}>→ {smp.wins ? t(lang, 'previewSampleWins') : tf(lang, 'previewSampleKept', { rule: smp.current || '—' })}</span>{/if}
            </li>
          {/each}
        </ul>
      {:else}
        <p class="hint">{t(lang, 'ruleNoHits')}</p>
      {/if}
    {/if}
    <div class="row" style="margin-top:12px">
      <button class="sm" onclick={() => { const r = explain; explain = null; edit(r); }}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
      <button class="sm ghost" onclick={() => (explain = null)}>{t(lang, 'close')}</button>
    </div>
  </Modal>
{/if}

{#if confirmDel}
  <ConfirmDialog
    {lang}
    title={t(lang, 'deleteRuleTitle')}
    desc={t(lang, 'deleteRuleDesc')}
    onconfirm={doDelete}
    oncancel={() => (confirmDel = null)}
  />
{/if}

{#if editing}
  <Modal title={editing.ID ? `#${editing.ID} · ${editing.Name}` : t(lang, 'newRule')} onclose={() => (editing = null)} dirty={isDirty} {lang}>
    <label class="lbl" for="lf4">{t(lang, 'ruleName')}<span class="req">*</span></label>
    <input id="lf4" bind:value={editing.Name} placeholder="night-duty" />

    <label class="lbl" for="lf5">{t(lang, 'matchSource')}</label>
    <input id="lf5" bind:value={editing.Match.source} aria-describedby="lf5-hint"
      placeholder={hints.sources[0] ? `${hints.sources[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
    <p class="hint" id="lf5-hint">{t(lang, 'matchSourceHint')}</p>
    {#if hints.sources.length}<div class="suggest-row"><span class="suggest-lbl">{t(lang, 'hintsFromInstance')}</span>
      {#each hints.sources as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('source', val)}>{val}</button>{/each}
    </div>{/if}

    <label class="lbl" for="lf6">{t(lang, 'matchType')}</label>
    <input id="lf6" bind:value={editing.Match.type} aria-describedby="lf6-hint"
      placeholder={hints.types[0] ? `${hints.types[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
    <p class="hint" id="lf6-hint">{t(lang, 'matchTypeHint')}</p>
    {#if hints.types.length}<div class="suggest-row"><span class="suggest-lbl">{t(lang, 'hintsFromInstance')}</span>
      {#each hints.types as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('type', val)}>{val}</button>{/each}
    </div>{/if}

    <div class="field-grid">
      <div>
        <label class="lbl" for="lf7">{t(lang, 'matchSeverity')}</label>
        <select id="lf7" bind:value={editing.Match.severity_gte}>
          {#each SEVS as sv}
            <option value={sv}>{sv ? sevLabel(lang, sv) : `— (${t(lang, 'all')})`}</option>
          {/each}
        </select>
      </div>
      <div>
        <label class="lbl" for="lf8">{t(lang, 'priority')}</label>
        <input id="lf8" type="number" bind:value={editing.Priority} aria-describedby="lf8-hint" />
        <p class="hint" id="lf8-hint">{t(lang, 'rulePriorityHint')}</p>
      </div>
    </div>

    <label class="lbl" for="lf8t">{t(lang, 'matchTags')}</label>
    <input id="lf8t" bind:value={editing.TagsText}
      placeholder={hints.tags[0] ? hints.tags.slice(0, 2).join(', ') : 'k=v, k2=v2'} aria-describedby="lf8t-hint" />
    <p class="hint" id="lf8t-hint">{t(lang, 'matchTagsGuide')}</p>
    {#if hints.tags.length}<div class="suggest-row"><span class="suggest-lbl">{t(lang, 'hintsFromInstance')}</span>
      {#each hints.tags as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('tag', val)}>{val}</button>{/each}
    </div>{/if}

    <details class="expr-box" bind:open={exprOpen}>
      <summary>{t(lang, 'matchExpr')}</summary>
      <textarea id="lf8x" rows="2" class="code" spellcheck="false" bind:value={editing.Match.expr}
        aria-label={t(lang, 'matchExpr')} aria-invalid={previewErr ? 'true' : undefined}
        aria-describedby="lf8x-hint" placeholder={hints.exprExamples[0] || ''}></textarea>
      {#if previewErr}
        <div class="expr-err" role="alert">
          <Icon name="alert" size={12} />
          {tf(lang, previewErr.key, { detail: previewErr.detail })} · {tf(lang, 'exprErrAt', { col: previewErr.col })}
          <code class="caret">{previewErr.before}<mark>▸</mark>{previewErr.after}</code>
        </div>
      {/if}
      <p class="hint" id="lf8x-hint">{t(lang, 'matchExprGuide')} {t(lang, 'matchExprHint')}</p>
      <div class="ex-row">
        <span class="hint">{t(lang, 'matchExprExamples')}</span>
        {#each hints.exprExamples as ex}
          <button type="button" class="chip clickable mono" onclick={() => (editing.Match.expr = ex)}>{ex}</button>
        {/each}
      </div>
    </details>

    <div class="pv" aria-live="polite">
      <div class="pv-logic">
        <div class="pv-logic-t">{t(lang, 'previewLogicTitle')}</div>
        <p class="hint">{t(lang, 'previewLogicDesc')}</p>
        <p class="hint">{tf(lang, 'previewCurrent', { expr: currentSelector })}</p>
      </div>
      <div class="pv-head">
        <Icon name="eye" size={13} /> {t(lang, 'previewTitle')}
        {#if preview && preview.scanned}<span class="hint">· {tf(lang, 'previewScope', { n: preview.scanned })}</span>{/if}
        {#if previewBusy}<span class="hint">· {t(lang, 'previewChecking')}</span>{/if}
      </div>
      {#if preview}
        {#if preview.scanned === 0}
          <p class="hint">{t(lang, 'previewEmpty')}</p>
        {:else}
          <div class="pv-stats">
            <span class="chip">{tf(lang, 'previewMatched', { n: preview.matched })}</span>
            {#if preview.ranked && preview.matched > 0}
              <span class="chip pv-ok">{tf(lang, 'previewWins', { n: preview.wins })}</span>
              {#if preview.unrouted}<span class="chip">{tf(lang, 'previewUnrouted', { n: preview.unrouted })}</span>{/if}
              {#if preview.shadowed}<span class="chip pv-warn">{tf(lang, 'previewShadowed', { n: preview.shadowed })}</span>{/if}
            {/if}
          </div>
          {#if preview.takenFrom.length}
            <p class="hint">{t(lang, 'previewTakenFrom')} {countList(preview.takenFrom)}</p>
          {/if}
          {#if preview.shadowedBy.length}
            <p class="hint">↳ {countList(preview.shadowedBy)}</p>
          {/if}
          {#if preview.dead}<p class="hint pv-warn-text">{t(lang, 'previewDead')}</p>{/if}
          {#if preview.allShadowed}<p class="hint pv-warn-text">{t(lang, 'previewAllShadowed')}</p>{/if}
          {#if preview.samples.length}
            <ul class="pv-samples">
              {#each preview.samples.slice(0, 5) as s (s.id)}
                <li>
                  <span class="pv-dot" style="background:{sevColor(s.severity)}"></span>
                  <span class="mono">{s.source}</span>
                  <span class="muted">· {s.type} ·</span>
                  <span class="pv-title">{s.title}</span>
                  {#if preview.ranked}
                    <span class="pv-to" class:pv-ok-text={s.wins}>→ {s.wins ? t(lang, 'previewSampleWins') : tf(lang, 'previewSampleKept', { rule: s.current || '—' })}</span>
                  {/if}
                </li>
              {/each}
            </ul>
          {/if}
        {/if}
      {:else if !previewBusy && !previewErr}
        <p class="hint">{t(lang, 'previewChecking')}</p>
      {/if}
    </div>

    <!-- group heading, not a control label — the checkboxes below are
         individually labelled by their channel name -->
    <p class="lbl" id="lbl-target-ch">{t(lang, 'targetChannels')}</p>
    {#if channels.length === 0}
      <p class="hint">{t(lang, 'channelMissingGuide')}</p>
      <button type="button" onclick={() => onnav?.('/channels')}>{t(lang, 'goCreateChannel')}</button>
    {:else}
      <p class="hint">{t(lang, 'pickChannelHint')}</p>
      <div class="pick" role="group" aria-labelledby="lbl-target-ch">
        {#each channels as ch}
          <label class="pk" class:on={editing.Channels.includes(ch)}>
            <input type="checkbox" checked={editing.Channels.includes(ch)} onchange={() => toggleChannel(editing.Channels, ch)} />
            {ch}
          </label>
        {/each}
      </div>
    {/if}

    <div class="field-grid" style="margin-top:12px">
      <div>
        <label class="lbl" for="lf9">{t(lang, 'cooldown')}</label>
        <input id="lf9" type="number" bind:value={editing.CooldownSeconds} min="0" aria-describedby="lf9-hint" />
        <p class="hint" id="lf9-hint">{t(lang, 'ruleCooldownHint')}</p>
      </div>
      <div>
        <label class="lbl" for="lf10">{t(lang, 'dedupWindow')}</label>
        <input id="lf10" type="number" bind:value={editing.DedupSeconds} min="0" aria-describedby="lf10-hint" />
        <p class="hint" id="lf10-hint">{t(lang, 'ruleDedupHint')}</p>
      </div>
      <div>
        <label class="lbl" for="lf11">{t(lang, 'escalateAfter')}</label>
        <input id="lf11" type="number" bind:value={editing.EscalateAfterSeconds} min="0" aria-describedby="lf11-hint" />
        <p class="hint" id="lf11-hint">{t(lang, 'ruleEscalateHint')}</p>
      </div>
      <div>
        <label class="lbl" for="lf12">{t(lang, 'persistFilter')}</label>
        <input id="lf12" type="number" bind:value={editing.PersistFilter} min="1" />
      </div>
    </div>
    <p class="hint">{t(lang, 'persistFilterHint')}</p>

    <div class="row opt" style="margin-top:10px;gap:8px">
      <label class="toggle">
        <input type="checkbox" checked={!!editing.NotifyResolved} onchange={(e) => (editing.NotifyResolved = e.currentTarget.checked)} />
        <span class="knob"></span>
      </label>
      <span>{t(lang, 'notifyResolvedLabel')}</span>
    </div>
    <p class="hint">{t(lang, 'notifyResolvedHint')}</p>

    {#if editing.EscalateAfterSeconds > 0}
      <p class="lbl" id="lbl-esc-ch">{t(lang, 'escalateAfter')} → ?</p>
      <div class="pick" role="group" aria-labelledby="lbl-esc-ch">
        {#each channels as ch}
          <label class="pk" class:on={(editing.EscalateTo ?? []).includes(ch)}>
            <input type="checkbox" checked={(editing.EscalateTo ?? []).includes(ch)} onchange={() => toggleChannel(editing.EscalateTo, ch)} />
            {ch}
          </label>
        {/each}
      </div>
    {/if}

    <div class="row" style="margin-top:14px">
      <label class="toggle">
        <input type="checkbox" checked={editing.Enabled} onchange={(e) => (editing.Enabled = e.currentTarget.checked)} />
        <span class="knob"></span>
      </label>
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
  .expr-line { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 100%; color: var(--ai); }
  .expr-box { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 8px 10px; background: var(--bg); }
  .expr-box summary { cursor: pointer; font-size: var(--fs-sm); color: var(--text-2); font-weight: 600; }
  .expr-box[open] summary { margin-bottom: 8px; }
  .expr-err { margin-top: 6px; padding: 6px 8px; border-radius: var(--radius-sm); background: var(--bad-soft); color: var(--bad); font-size: var(--fs-sm); display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
  .caret { font-family: var(--mono); color: var(--text); background: var(--bg-raised); padding: 1px 6px; border-radius: var(--radius-sm); white-space: pre; }
  .caret mark { background: none; color: var(--bad); font-weight: 700; }
  .ex-row { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; margin-top: 6px; }
  .ex-row .chip { font-family: var(--mono); background: var(--bg-raised); }
  .pv { margin-top: 12px; padding: 8px 10px; border: 1px dashed var(--border-strong); border-radius: var(--radius-sm); }
  .pv-head { display: flex; align-items: center; gap: 6px; font-size: var(--fs-sm); font-weight: 600; color: var(--text-2); }
  .pv-head .hint { margin: 0; font-weight: 400; }
  .pv-stats { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 6px; }
  .chip.pv-ok { color: var(--ok); background: var(--ok-soft); border-color: transparent; }
  .chip.pv-warn { color: var(--warn); background: var(--warn-soft); border-color: transparent; }
  .pv-warn-text { color: var(--warn); }
  .pv-samples { list-style: none; margin: 6px 0 0; padding: 0; display: grid; gap: 3px; font-size: var(--fs-sm); }
  .pv-samples li { display: flex; align-items: center; gap: 5px; min-width: 0; }
  .pv-dot { width: 7px; height: 7px; border-radius: 50%; flex: none; }
  .pv-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; flex: 1; }
  .pv-to { color: var(--muted); white-space: nowrap; }
  .pv-ok-text { color: var(--ok); }
</style>
