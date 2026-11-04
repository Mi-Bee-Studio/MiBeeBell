<script>
  import { toasts } from '../lib/toast.js';
  import Icon from './Icon.svelte';
  let list = $state([]);
  toasts.subscribe((l) => (list = l));
  const ico = { ok: 'check', bad: 'x', info: 'info' };
</script>

<div class="toast-host" role="status" aria-live="polite">
  {#each list as t (t.id)}
    <div class="toast {t.kind}" class:out={t.out}>
      <span class="tico"><Icon name={ico[t.kind] ?? 'info'} size={15} /></span>
      <span class="tx">{t.text}</span>
      <button class="ghost icon sm" onclick={() => toasts.dismiss(t.id)} aria-label="close"><Icon name="x" size={13} /></button>
    </div>
  {/each}
</div>
