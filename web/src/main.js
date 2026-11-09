import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';

export default mount(App, { target: document.getElementById('app') });

// PWA M0: register the pass-through service worker so the app is
// installable; offline push (Web Push/VAPID) arrives with M1. Registration
// failures are cosmetic (in-app browsers may forbid SWs) — never block.
if (globalThis.location && 'serviceWorker' in globalThis.navigator) {
  // relative to the document: works at the root and behind the fnOS
  // gateway prefix alike
  const swUrl = new URL('sw.js', globalThis.location).href;
  globalThis.addEventListener('load', () => {
    globalThis.navigator.serviceWorker.register(swUrl).catch(() => {});
  });
}
