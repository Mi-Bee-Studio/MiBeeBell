import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  // Relative asset URLs: the embedded UI is served both at the root
  // (direct :9080 access) and behind the fnOS gateway at /app/mibee-bell/
  // (iframe embed). Absolute /assets/... would resolve to the NAS root in
  // the gateway case and 404 (the white-screen bug).
  base: './',
  // three.js lives in its own lazy chunk (FlowGraph3D, loaded only when
  // the user switches the flow panel to 3D); it is ~500 kB minified by
  // design, so lift the advisory threshold instead of splitting further.
  build: { outDir: 'dist', emptyOutDir: true, chunkSizeWarningLimit: 600 },
  test: { environment: 'node' },
});
