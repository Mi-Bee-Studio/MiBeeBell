<script>
  // Brand bell mark (orange bell, cyan clapper) — inline SVG so it
  // renders identically in the SPA and the login screen.
  let { size = 22 } = $props();
</script>

<svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
  <defs>
    <linearGradient id="bellgrad" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0" stop-color="#ffd9a8" />
      <stop offset="0.55" stop-color="#f97316" />
      <stop offset="1" stop-color="#e05e00" />
    </linearGradient>
  </defs>
  <path
    fill="url(#bellgrad)"
    d="M12 22a2.5 2.5 0 0 0 2.45-2h-4.9A2.5 2.5 0 0 0 12 22zm7-6v-5a7 7 0 0 0-5.5-6.83V3a1.5 1.5 0 0 0-3 0v1.17A7 7 0 0 0 5 11v5l-2 2v1h18v-1l-2-2z"
  />
  <circle cx="12" cy="2.6" r="1.7" fill="#00c8e0" />
</svg>
