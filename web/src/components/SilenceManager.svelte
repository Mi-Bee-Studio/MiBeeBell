<script>
  // Maintenance-window manager (silence v2): list every silence (active /
  // scheduled / expired) and create scoped ones — the backend has accepted
  // match selectors + absolute/daily windows since v0.1, this modal is the
  // management surface the quick-silence chips were missing.
  import { t, tf } from '../lib/i18n.js';
  import { relTime, absTime, parseTs } from '../lib/time.js';
  import { toast } from '../lib/toast.js';
  import { api } from '../lib/api.js';
  import { validateSilenceForm } from '../lib/silenceForm.js';
  import { matchHints } from '../lib/matchGuide.js';
  import { matchFromEditor, visibleTags, exprErrorView, exprBlocksSave, isExprError } from '../lib/ruleExpr.js';
  import Modal from './Modal.svelte';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', silences = [], onclose, onchanged } = $props();

  // create form (absolute window by default; daily window alternative)
  const now = Date.now();
  Promise.all([
    api.events('?limit=200').catch(() => ({})),
    api.listIngestTokens().catch(() => ({})),
  ]).then(([ev, tk]) => {
    hints = matchHints({ events: ev.events ?? [], tokens: tk.tokens ?? [] });
  });
  function pickHint(kind, val) {
    if (kind === 'source') form.source = val;
    else if (kind === 'type') form.type = val;
    else if (kind === 'tag') {
      const cur = form.tagsText.split(',').map((x) => x.trim()).filter(Boolean);
      const key = val.split('=')[0];
      form.tagsText = [...cur.filter((x) => x.split('=')[0] !== key), val].join(', ');
    } else if (kind === 'expr') form.expr = val;
  }
  let form = $state({
    source: '', type: '', tagsText: '', expr: '',
    mode: 'abs',
    starts: now, ends: now + 3600_000,
    cron: '23:00-06:00',
    comment: '',
    federate: false,
  });
  let hints = $state({ sources: [], types: [], tags: [], exprExamples: [] });
  let saving = $state(false);
  let removing = $state(0); // silence id being deleted

  // federation M1: the cross-site toggle only makes sense when this station
  // aggregates others (federation.sites configured) — probe once.
  let isAggregator = $state(false);
  api.federationSites().then((r) => { isAggregator = (r.sites ?? []).length > 0; }).catch(() => {});

  // live "how much would this silence" count: selector-only dry run (no
  // priority) of POST /rules/preview, debounced; inline expression errors
  let hits = $state(null);
  let exprErr = $state(null);
  let hitSeq = 0;
  let hitTimer;

  function selectorOf(f) {
    const m = matchFromEditor({ source: f.source, type: f.type, tagsText: f.tagsText, expr: f.expr });
    delete m.severity_gte;
    return m;
  }

  $effect(() => {
    const match = selectorOf(form);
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

  // Go time.Time serializes as RFC3339, so bounds must be parsed before
  // comparing with Date.now() — comparing strings directly yielded NaN and
  // made every expired window look active (#120).
  function fmt(ms) { return absTime(parseTs(ms)); }

  function stateOf(s) {
    if (s.CronExpr ?? s.cron_expr) return 'daily';
    const startMs = parseTs(s.StartsAt ?? s.starts_at);
    const endMs = parseTs(s.EndsAt ?? s.ends_at);
    const nowMs = Date.now();
    if (endMs && nowMs >= endMs) return 'expired';
    if (startMs && nowMs < startMs) return 'scheduled';
    return 'active';
  }

  function matchLabel(s) {
    const m = s.Match ?? s.match ?? {};
    const parts = [];
    if (m.source) parts.push(m.source);
    if (m.type) parts.push(m.type);
    for (const [k, v] of Object.entries(visibleTags(m.tags))) parts.push(`${k}=${v}`);
    if (m.expr) parts.push(`ƒ ${m.expr}`);
    return parts.length ? parts.join(' · ') : t(lang, 'silenceMatchAll');
  }

  async function create() {
    if (saving) return;
    const errs = validateSilenceForm(form);
    if (errs.length) { toast.bad(t(lang, `silenceErr${errs[0][0].toUpperCase()}${errs[0].slice(1)}`)); return; }
    saving = true;
    try {
      const body = {
        match: selectorOf(form),
        comment: form.comment.trim() || (form.mode === 'daily' ? `daily ${form.cron}` : 'maintenance window'),
      };
      if (form.mode === 'daily') body.cron = form.cron.trim();
      else { body.starts_at = Number(form.starts); body.ends_at = Number(form.ends); }
      if (form.federate && isAggregator) body.federate = true;
      await api.createSilence(body);
      toast.ok(t(lang, 'saved'));
      const nowMs = Date.now();
      form = { ...form, comment: '', starts: nowMs, ends: nowMs + 3600_000 };
      onchanged?.();
    } catch (e) {
      if (isExprError(e)) exprErr = exprErrorView(e.body, form.expr);
      toast.bad(isExprError(e) ? t(lang, 'exprErrGeneric') : e.message);
    }
    finally { saving = false; }
  }

  async function remove(id) {
    removing = id;
    try {
      await api.deleteSilence(id);
      toast.ok(t(lang, 'silenceLifted'));
      onchanged?.();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { removing = 0; }
  }

  function toLocalInput(ms) {
    const d = new Date(Number(ms) - new Date().getTimezoneOffset() * 60000);
    return d.toISOString().slice(0, 16);
  }
  function fromLocalInput(v) {
    return v ? new Date(v).getTime() : 0;
  }
</script>

<Modal title={t(lang, 'silenceManagerTitle')} onclose={onclose} {lang}>
  <!-- create form -->
  <p class="lbl" style="margin-top:2px">{t(lang, 'silenceNewTitle')}</p>
  <div class="field-grid">
    <div>
      <label class="lbl" for="sm-src">{t(lang, 'matchSource')}</label>
      <input id="sm-src" bind:value={form.source} aria-describedby="sm-src-hint"
        placeholder={hints.sources[0] ? `${hints.sources[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
      <p class="hint" id="sm-src-hint">{t(lang, 'matchSourceHint')}</p>
      {#if hints.sources.length}<div class="suggest-row">
        {#each hints.sources.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('source', val)}>{val}</button>{/each}
      </div>{/if}
    </div>
    <div>
      <label class="lbl" for="sm-type">{t(lang, 'matchType')}</label>
      <input id="sm-type" bind:value={form.type} aria-describedby="sm-type-hint"
        placeholder={hints.types[0] ? `${hints.types[0]} · ${t(lang, 'anyPlaceholder')}` : t(lang, 'anyPlaceholder')} />
      <p class="hint" id="sm-type-hint">{t(lang, 'matchTypeHint')}</p>
      {#if hints.types.length}<div class="suggest-row">
        {#each hints.types.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('type', val)}>{val}</button>{/each}
      </div>{/if}
    </div>
  </div>
  <label class="lbl" for="sm-tags">{t(lang, 'silenceTags')}</label>
  <input id="sm-tags" bind:value={form.tagsText} aria-describedby="sm-tags-hint"
    placeholder={hints.tags[0] ? hints.tags.slice(0, 2).join(', ') : 'k=v, k2=v2'} />
  <p class="hint" id="sm-tags-hint">{t(lang, 'matchTagsGuide')}</p>
  {#if hints.tags.length}<div class="suggest-row">
    {#each hints.tags.slice(0, 6) as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('tag', val)}>{val}</button>{/each}
  </div>{/if}
  <label class="lbl" for="sm-expr">{t(lang, 'matchExpr')}</label>
  <input id="sm-expr" class="mono" bind:value={form.expr} spellcheck="false"
    aria-describedby="sm-expr-hint" aria-invalid={exprErr ? 'true' : undefined}
    placeholder={hints.exprExamples[0] || ''} />
  <p class="hint" id="sm-expr-hint">{t(lang, 'matchExprGuide')}</p>
  {#if hints.exprExamples.length}<div class="suggest-row">
    {#each hints.exprExamples as val (val)}<button type="button" class="chip pick-val mono" onclick={() => pickHint('expr', val)}>{val}</button>{/each}
  </div>{/if}
  {#if exprErr}
    <p class="hint sm-err" role="alert">
      {tf(lang, exprErr.key, { detail: exprErr.detail })} · {tf(lang, 'exprErrAt', { col: exprErr.col })}
    </p>
  {/if}
  <p class="hint">{t(lang, 'silenceSelectorHint')}</p>
  {#if hits}
    <p class="hint sm-hits" aria-live="polite">
      <Icon name="eye" size={12} /> {tf(lang, 'previewSilence', { n: hits.scanned, m: hits.matched })}
    </p>
  {/if}

  <div class="row" style="gap:6px;margin:10px 0 0">
    <div class="seg">
      <button class:on={form.mode === 'abs'} onclick={() => (form.mode = 'abs')}>{t(lang, 'silenceModeAbs')}</button>
      <button class:on={form.mode === 'daily'} onclick={() => (form.mode = 'daily')}>{t(lang, 'silenceModeDaily')}</button>
    </div>
  </div>

  {#if form.mode === 'abs'}
    <div class="field-grid" style="margin-top:8px">
      <div>
        <label class="lbl" for="sm-starts">{t(lang, 'silenceStarts')}</label>
        <input id="sm-starts" type="datetime-local" value={toLocalInput(form.starts)}
          onchange={(e) => (form.starts = fromLocalInput(e.currentTarget.value))} />
      </div>
      <div>
        <label class="lbl" for="sm-ends">{t(lang, 'silenceEnds')}</label>
        <input id="sm-ends" type="datetime-local" value={toLocalInput(form.ends)}
          onchange={(e) => (form.ends = fromLocalInput(e.currentTarget.value))} />
      </div>
    </div>
  {:else}
    <label class="lbl" for="sm-cron" style="margin-top:8px">{t(lang, 'silenceCron')}</label>
    <input id="sm-cron" class="mono" bind:value={form.cron} placeholder="23:00-06:00" />
    <p class="hint">{t(lang, 'silenceCronHint')}</p>
  {/if}

  <label class="lbl" for="sm-comment">{t(lang, 'silenceComment')}</label>
  <input id="sm-comment" bind:value={form.comment} placeholder={t(lang, 'silenceCommentPh')} />

  {#if isAggregator}
    <label class="toggle fed-toggle" title={t(lang, 'silenceFederateHint')}>
      <input type="checkbox" bind:checked={form.federate} />
      <span class="knob"></span>
    </label>
    <span class="fed-lbl" onclick={() => (form.federate = !form.federate)} role="button" tabindex="0"
      onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), (form.federate = !form.federate))}>
      <Icon name="cluster" size={12} /> {t(lang, 'silenceFederate')}
    </span>
  {/if}

  <div class="row" style="margin-top:10px">
    <button class="primary" onclick={create} disabled={saving || exprBlocksSave(exprErr, form.expr)}
      title={exprBlocksSave(exprErr, form.expr) ? t(lang, 'exprFixToSave') : undefined}>
      {saving ? t(lang, 'loading') : t(lang, 'silenceCreate')}
    </button>
  </div>

  <!-- existing silences -->
  <p class="lbl" style="margin-top:16px">{t(lang, 'silenceExisting')} ({silences.length})</p>
  {#if silences.length === 0}
    <p class="muted" style="font-size:12.5px">—</p>
  {:else}
    <div class="sil-list">
      {#each silences as s (s.ID ?? s.id)}
        {@const st = stateOf(s)}
        <div class="sil-row">
          <span class="chip sil-{st}">
            {t(lang, `silenceState${st[0].toUpperCase()}${st.slice(1)}`)}
          </span>
          {#if s.Federated ?? s.federated}
            <span class="chip sil-fed" title={t(lang, 'silenceFederateHint')}><Icon name="cluster" size={11} /> {t(lang, 'silenceFedMark')}</span>
          {:else if String(s.CreatedBy ?? s.created_by ?? '').startsWith('federation/')}
            <span class="chip sil-fed" title={(s.CreatedBy ?? s.created_by)}><Icon name="antenna" size={11} /> {(s.CreatedBy ?? s.created_by).replace('federation/', '')}</span>
          {/if}
          <div class="sil-main">
            <div class="mono" style="font-size:12px">{matchLabel(s)}</div>
            <div class="muted" style="font-size:11.5px">
              {#if st === 'daily'}
                {s.CronExpr ?? s.cron_expr} · {t(lang, 'silenceEveryDay')}
              {:else}
                {fmt(s.StartsAt ?? s.starts_at)} → {fmt(s.EndsAt ?? s.ends_at)}
              {/if}
              {#if (s.Comment ?? s.comment)} · {s.Comment ?? s.comment}{/if}
            </div>
          </div>
          <button class="sm danger" onclick={() => remove(s.ID ?? s.id)} disabled={removing === (s.ID ?? s.id)}>
            <Icon name="trash" size={12} /> {t(lang, 'delete')}
          </button>
        </div>
      {/each}
    </div>
  {/if}

  {#snippet footer(close)}
    <button onclick={close}>{t(lang, 'close')}</button>
  {/snippet}
</Modal>

<style>
  .sil-list { display: flex; flex-direction: column; gap: 6px; margin-top: 8px; max-height: 260px; overflow-y: auto; }
  .sil-row { display: flex; align-items: center; gap: 10px; padding: 8px 10px; background: var(--bg-raised); border: 1px solid var(--border); border-radius: var(--radius-sm); }
  .sil-main { flex: 1; min-width: 0; }
  .chip.sil-active { background: var(--bad-soft); color: var(--bad); }
  .chip.sil-scheduled { background: var(--info-soft); color: var(--info); }
  .chip.sil-expired { background: var(--bg); color: var(--muted); }
  .chip.sil-daily { background: var(--warn-soft); color: var(--warn); }
  .chip.sil-fed { background: var(--info-soft); color: var(--info); display: inline-flex; align-items: center; gap: 3px; }
  .sm-err { color: var(--bad); }
  .sm-hits { display: flex; align-items: center; gap: 5px; color: var(--text-2); }
  .fed-toggle { margin: 10px 8px 0 0; }
  .fed-lbl { display: inline-flex; align-items: center; gap: 4px; margin-top: 10px; font-size: 12.5px; color: var(--text-2); cursor: pointer; user-select: none; }
</style>
