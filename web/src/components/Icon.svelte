<script>
  // Inline SVG glyph from lib/icons.js. Inherits color from the parent
  // (currentColor) and sits on the text baseline via flex/inline-flex
  // in the surrounding element, so it drops in wherever an emoji was.
  import { iconPaths } from '../lib/icons.js';
  let { name, size = 16, stroke = 1.9, class: cls = '' } = $props();
</script>

<svg
  class="icon {cls}"
  width={size}
  height={size}
  viewBox="0 0 24 24"
  fill="none"
  stroke="currentColor"
  stroke-width={stroke}
  stroke-linecap="round"
  stroke-linejoin="round"
  aria-hidden="true"
  data-icon={name}
>
  {#each iconPaths(name) as d}<path {d} />{/each}
</svg>
