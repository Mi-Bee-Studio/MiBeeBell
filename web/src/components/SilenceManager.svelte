<script>
  // Maintenance-window manager (silence v2): list every silence (active /
  // scheduled / expired) and create scoped ones — the backend has accepted
  // match selectors + absolute/daily windows since v0.1, this modal is the
  // management surface the quick-silence chips were missing.
  import { t } from '../lib/i18n.js';
  import { relTime, absTime } from '../lib/time.js';
  import { toast } from '../lib/toast.js';
  import { api } from '../lib/api.js';
  import { parseTags, validateSilenceForm } from '../lib/silenceForm.js';
  import Modal from './Modal.svelte';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', silences = [], onclose, onchanged } = $props();

  // create form (absolute window by default; daily window alternative)
  const now = Date.now();
  let form = $state({
    source: '', type: '', tagsText: '',
    mode: 'abs',
    starts: now, ends: now + 3600_000,
    cron: '23:00-06:00',
    comment: '',
  });
  let saving = $state(false);
  let removing = $state(0); // silence id being deleted

  function fmt(ms) { return absTime(new Date(ms)); }

  function stateOf(s) {
    const startMs = s.StartsAt ?? s.starts_at;
    const endMs = s.EndsAt ?? s.ends_at;
    if (s.CronExpr ?? s.cron_expr) return 'daily';
    if (Date.now() < startMs) return 'scheduled';
    if (Date.now() >= endMs) return 'expired';
    return 'active';
  }

  function matchLabel(s) {
    const m = s.Match ?? s.match ?? {};
    const parts = [];
    if (m.source) parts.push(m.source);
    if (m.type) parts.push(m.type);
    for (const [k, v] of Object.entries(m.tags ?? {})) parts.push(`${k}=${v}`);
    return parts.length ? parts.join(' · ') : t(lang, 'silenceMatchAll');
  }

  async function create() {
    if (saving) return;
    const errs = validateSilenceForm(form);
    if (errs.length) { toast.bad(t(lang, `silenceErr${errs[0][0].toUpperCase()}${errs[0].slice(1)}`)); return; }
    saving = true;
    try {
      const body = {
        match: {
          source: form.source.trim(),
          type: form.type.trim(),
          tags: parseTags(form.tagsText),
        },
        comment: form.comment.trim() || (form.mode === 'daily' ? `daily ${form.cron}` : 'maintenance window'),
      };
      if (form.mode === 'daily') body.cron = form.cron.trim();
      else { body.starts_at = Number(form.starts); body.ends_at = Number(form.ends); }
      await api.createSilence(body);
      toast.ok(t(lang, 'saved'));
      form = { ...form, comment: '' };
      onchanged?.();
    } catch (e) { toast.bad(e.message); }
    finally { saving = false; }
  }

  async function remove(id) {
    removing = id;
    try {
      await api.deleteSilence(id);
      toast.ok(t(lang, 'silenceLifted'));
      onchanged?.();
    } catch (e) { toast.bad(e.message); }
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
      <input id="sm-src" bind:value={form.source} placeholder="mibee-nvr / * " />
    </div>
    <div>
      <label class="lbl" for="sm-type">{t(lang, 'matchType')}</label>
      <input id="sm-type" bind:value={form.type} placeholder="health.lost / *" />
    </div>
  </div>
  <label class="lbl" for="sm-tags">{t(lang, 'silenceTags')}</label>
  <input id="sm-tags" bind:value={form.tagsText} placeholder="zone=lab, rack=3" />
  <p class="hint">{t(lang, 'silenceSelectorHint')}</p>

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

  <div class="row" style="margin-top:10px">
    <button class="primary" onclick={create} disabled={saving}>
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
</style>
