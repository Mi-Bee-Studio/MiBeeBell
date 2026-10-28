import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  // Relative asset URLs: the embedded UI is served both at the root
  // (direct :9080 access) and behind the fnOS gateway at /app/mibee-bell/
  // (iframe embed). Absolute /assets/... would resolve to the NAS root in
  // the gateway case and 404 (the white-screen bug).
  base: './',
  build: { outDir: 'dist', emptyOutDir: true },
  test: { environment: 'node' },
});
