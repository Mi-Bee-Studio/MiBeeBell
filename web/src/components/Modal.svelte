<script>
  // Centered modal with overlay-click / Esc close. Content is slotted.
  import Icon from './Icon.svelte';
  let { title = '', onclose, children, footer } = $props();
  function onKey(e) {
    if (e.key === 'Escape') onclose?.();
  }
  $effect(() => {
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  });
</script>

<div class="overlay" role="presentation" onclick={(e) => e.target === e.currentTarget && onclose?.()}>
  <div class="modal" role="dialog" aria-modal="true" aria-label={title}>
    <div class="m-head">
      {title}
      <button class="ghost icon x" onclick={onclose} aria-label="close"><Icon name="x" size={15} /></button>
    </div>
    <div class="m-body">
      {@render children?.()}
    </div>
    {#if footer}
      <div class="m-foot">{@render footer()}</div>
    {/if}
  </div>
</div>
