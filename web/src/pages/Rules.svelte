<script>
  import { api } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { ruleSnapshot } from '../lib/editSnap.js';
  import Modal from '../components/Modal.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';
  import FlowGraph from '../components/FlowGraph.svelte';

  let { lang = 'zh-CN', prefill = null, onprefillconsumed } = $props();

  let rules = $state([]);
  let channels = $state([]);   // available channel names for the picker
  let loaded = $state(false);  // first-load gate → skeleton, no empty flash
  let editing = $state(null);  // rule object under edit
  let editSnap = '';           // snapshot at open → Modal discard guard
  let confirmDel = $state(null);
  let saving = $state(false);

  const SEVS = ['', 'info', 'warning', 'error', 'critical'];

  async function load() {
    try {
      const [r, c] = await Promise.all([api.listRules(), api.listChannels()]);
      rules = r.rules ?? [];
      channels = (c.channels ?? []).map((x) => x.Name);
    } catch (e) { toast.bad(e.message); }
    finally { loaded = true; }
  }

  function blank() {
    return {
      Name: '', Match: { source: '', type: '', severity_gte: '' },
      Channels: [], CooldownSeconds: 300, DedupSeconds: 60,
      EscalateAfterSeconds: 0, EscalateTo: [], EscalationChannels: [],
      PersistFilter: 0, NotifyResolved: false, Enabled: true, Priority: 100,
    };
  }

  function startNew() { editing = blank(); editSnap = ruleSnapshot(editing); }

  function edit(r) {
    editing = JSON.parse(JSON.stringify(r));
    if (!editing.Match) editing.Match = { source: '', type: '', severity_gte: '' };
    editing.Channels = editing.Channels ?? [];
    editing.EscalateTo = editing.EscalateTo ?? [];
    editSnap = ruleSnapshot(editing);
  }

  // notification card → "create rule from this": prefill source/type.
  // Runs once at init (the parent clears `prefill` via the callback);
  // wrapped in a closure so the init-scope read of props/state is an
  // explicit "initial value" — silences state_referenced_locally.
  function applyPrefill() {
    if (!prefill) return;
    const p = JSON.parse(JSON.stringify(prefill));
    editing = blank();
    editing.Match.source = p.Source ?? '';
    editing.Match.type = p.Type ?? p.SourceRef?.split('.').slice(0, 2).join('.') ?? '';
    editSnap = ruleSnapshot(editing);
    onprefillconsumed?.();
  }
  applyPrefill();

  // discard guard for Esc / overlay / X: anything but the open-time snapshot
  function isDirty() { return editing ? ruleSnapshot(editing) !== editSnap : false; }

  function toggleChannel(list, name) {
    const i = list.indexOf(name);
    if (i >= 0) list.splice(i, 1); else list.push(name);
    editing = editing; // trigger reactivity for array mutation
  }

  async function save() {
    if (!editing.Name.trim()) { toast.bad(t(lang, 'requiredMissing')); return; }
    saving = true;
    try {
      const body = {
        ...editing,
        Channels: editing.Channels ?? [],
        EscalateTo: (editing.EscalateTo ?? []).filter(Boolean),
      };
      delete body.EscalationChannels;
      if (editing.ID) await api.updateRule(editing.ID, body);
      else await api.createRule(body);
      editing = null;
      toast.ok(t(lang, 'ruleSaved'));
      await load();
    } catch (e) { toast.bad(e.message); }
    finally { saving = false; }
  }

  async function toggleEnabled(r) {
    const next = !r.Enabled;
    try {
      await api.updateRule(r.ID, { ...r, Enabled: next });
      r.Enabled = next;
      rules = rules;
    } catch (e) { toast.bad(e.message); }
  }

  async function doDelete() {
    try {
      await api.deleteRule(confirmDel);
      confirmDel = null;
      toast.ok(t(lang, 'deleted'));
      await load();
    } catch (e) { toast.bad(e.message); }
  }

  function matchLabel(r) {
    const parts = [];
    if (r.Match?.source) parts.push(`${r.Match.source}`);
    if (r.Match?.type) parts.push(`${r.Match.type}`);
    return parts.length ? parts.join(' · ') : '*';
  }

  load();
</script>

<div class="page-head">
  <div>
    <h1><Icon name="route" size={19} /> {t(lang, 'navRules')}</h1>
    <div class="sub">{rules.length} {t(lang, 'ruleCountUnit')}</div>
  </div>
  <button class="primary" onclick={startNew}><Icon name="plus" size={14} /> {t(lang, 'newRule')}</button>
</div>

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
      <div class="item-card" class:off={!r.Enabled}>
        <div class="head">
          <div class="ico"><Icon name="route" size={18} /></div>
          <div class="ttl">
            <div class="nm">{r.Name}</div>
            <div class="ty">{matchLabel(r)}{r.Match?.severity_gte ? ` · ≥${r.Match.severity_gte}` : ''}</div>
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
        </div>
        <div class="foot">
          <span class="muted" style="font-size:11px">ID {r.ID}</span>
          <div class="right">
            <button class="sm" onclick={() => edit(r)}><Icon name="edit" size={12} /> {t(lang, 'edit')}</button>
            <button class="sm danger" onclick={() => (confirmDel = r.ID)}><Icon name="trash" size={12} /> {t(lang, 'delete')}</button>
          </div>
        </div>
      </div>
    {/each}
  </div>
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
    <input id="lf5" bind:value={editing.Match.source} placeholder="mibee-nvr / * (all)" />

    <label class="lbl" for="lf6">{t(lang, 'matchType')}</label>
    <input id="lf6" bind:value={editing.Match.type} placeholder="health.lost / * (all)" />

    <div class="field-grid">
      <div>
        <label class="lbl" for="lf7">{t(lang, 'matchSeverity')}</label>
        <select id="lf7" bind:value={editing.Match.severity_gte}>
          {#each SEVS as sv}
            <option value={sv}>{sv || `— (${t(lang, 'all')})`}</option>
          {/each}
        </select>
      </div>
      <div>
        <label class="lbl" for="lf8">{t(lang, 'priority')}</label>
        <input id="lf8" type="number" bind:value={editing.Priority} />
      </div>
    </div>

    <!-- group heading, not a control label — the checkboxes below are
         individually labelled by their channel name -->
    <p class="lbl" id="lbl-target-ch">{t(lang, 'targetChannels')}</p>
    {#if channels.length === 0}
      <p class="hint">{t(lang, 'noChannelsYet')}</p>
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
        <input id="lf9" type="number" bind:value={editing.CooldownSeconds} min="0" />
      </div>
      <div>
        <label class="lbl" for="lf10">{t(lang, 'dedupWindow')}</label>
        <input id="lf10" type="number" bind:value={editing.DedupSeconds} min="0" />
      </div>
      <div>
        <label class="lbl" for="lf11">{t(lang, 'escalateAfter')}</label>
        <input id="lf11" type="number" bind:value={editing.EscalateAfterSeconds} min="0" />
      </div>
    </div>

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
      <button class="primary" onclick={save} disabled={saving}>{saving ? t(lang, 'loading') : t(lang, 'save')}</button>
    {/snippet}
  </Modal>
{/if}
