<script>
  import { toasts } from '../lib/toast.js';
  let list = [];
  toasts.subscribe((l) => (list = l));
  const ico = { ok: '✓', bad: '✕', info: 'ℹ' };
</script>

<div class="toast-host" role="status" aria-live="polite">
  {#each list as t (t.id)}
    <div class="toast {t.kind}" class:out={t.out}>
      <span>{ico[t.kind] ?? 'ℹ'}</span>
      <span class="tx">{t.text}</span>
      <button class="ghost icon sm" onclick={() => toasts.dismiss(t.id)} aria-label="close">✕</button>
    </div>
  {/each}
</div>
