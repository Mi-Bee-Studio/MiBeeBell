<script>
  let { art = '🔔', title = '', desc = '', action } = $props();
</script>

<div class="empty">
  <div class="art">{art}</div>
  <div class="t">{title}</div>
  {#if desc}<div class="d">{desc}</div>{/if}
  {#if action}{@render action()}{/if}
</div>
