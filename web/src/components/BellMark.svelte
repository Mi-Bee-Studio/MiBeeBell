<script>
  // Brand bell mark — flat orange bell, cyan clapper. Inline SVG so it
  // renders identically in the SPA header and the login screen. Flat
  // fills (no gradient) to sit next to the monoline icon set.
  let { size = 22 } = $props();
</script>

<svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
  <path
    fill="#f97316"
    d="M12 22a2.5 2.5 0 0 0 2.45-2h-4.9A2.5 2.5 0 0 0 12 22zm7-6v-5a7 7 0 0 0-5.5-6.83V3a1.5 1.5 0 0 0-3 0v1.17A7 7 0 0 0 5 11v5l-2 2v1h18v-1l-2-2z"
  />
  <circle cx="12" cy="2.6" r="1.7" fill="#00c8e0" />
</svg>
