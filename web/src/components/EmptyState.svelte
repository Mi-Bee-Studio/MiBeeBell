<script>
  // `art` is a glyph name from lib/icons.js.
  import Icon from './Icon.svelte';
  let { art = 'bell', title = '', desc = '', action } = $props();
</script>

<div class="empty">
  <div class="art"><Icon name={art} size={38} stroke={1.5} /></div>
  <div class="t">{title}</div>
  {#if desc}<div class="d">{desc}</div>{/if}
  {#if action}{@render action()}{/if}
</div>
