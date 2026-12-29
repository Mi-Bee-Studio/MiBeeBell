<script>
  import { toasts } from '../lib/toast.js';
  import { t } from '../lib/i18n.js';
  import Icon from './Icon.svelte';
  let { lang = 'zh-CN' } = $props();
  let list = $state([]);
  toasts.subscribe((l) => (list = l));
  const ico = { ok: 'check', bad: 'x', info: 'info' };
</script>

<div class="toast-host" role="status" aria-live="polite">
  {#each list as item (item.id)}
    <div class="toast {item.kind}" class:out={item.out}>
      <span class="tico"><Icon name={ico[item.kind] ?? 'info'} size={15} /></span>
      <span class="tx">{item.text}</span>
      <button class="ghost icon sm" onclick={() => toasts.dismiss(item.id)} aria-label={t(lang, 'close')}><Icon name="x" size={13} /></button>
    </div>
  {/each}
</div>
