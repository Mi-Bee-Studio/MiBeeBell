<script>
  // Setup progress card (History page): the four onboarding milestones
  // with jump-to-page actions. Stays visible until every item is done or
  // the user dismisses it — the wizard is the guided path, this card is
  // the persistent "what's left" reminder after skipping steps.
  import { t } from '../lib/i18n.js';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', items = [], onopenwizard, onnav, ondismiss } = $props();

  const ICONS = { channel: 'antenna', rule: 'route', token: 'key', alert: 'bell' };
  const LABELS = { channel: 'setupItemChannel', rule: 'setupItemRule', token: 'setupItemToken', alert: 'setupItemAlert' };

  function go(item) {
    if (item.done) return;
    // The alert item lives on this page already — its pending action is the
    // wizard's self-test step, not a no-op route to /history (#108).
    if (item.key === 'alert') { onopenwizard?.(); return; }
    onnav?.(item.route);
  }
</script>

<div class="checklist item-card" role="region" aria-label={t(lang, 'setupChecklistTitle')}>
  <div class="head">
    <div class="ico"><Icon name="flag" size={18} /></div>
    <div class="ttl">
      <div class="nm">{t(lang, 'setupChecklistTitle')}</div>
      <div class="ty">{t(lang, 'setupChecklistDesc')}</div>
    </div>
    <div class="right">
      <button class="sm" onclick={onopenwizard}><Icon name="plus" size={12} /> {t(lang, 'setupOpenWizard')}</button>
      <button class="ghost icon x" onclick={ondismiss} aria-label={t(lang, 'setupDismiss')}><Icon name="x" size={14} /></button>
    </div>
  </div>
  <div class="body cl-items">
    {#each items as it (it.key)}
      <div class="cl-item" class:done={it.done}>
        {#if it.done}
          <span class="st ok"><Icon name="check" size={14} /></span>
        {:else}
          <span class="st"><Icon name={ICONS[it.key]} size={14} /></span>
        {/if}
        <span class="lb">{t(lang, LABELS[it.key])}</span>
        {#if it.done}
          <span class="chip okc"><Icon name="check" size={11} /> OK</span>
        {:else}
          <button class="sm" onclick={() => go(it)}>{t(lang, 'setupGo')} →</button>
        {/if}
      </div>
    {/each}
  </div>
</div>
