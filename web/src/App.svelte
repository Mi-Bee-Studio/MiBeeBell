<script>
  import { onMount } from 'svelte';
  import { api, getToken, clearToken, probeSession } from './lib/api.js';
  import { normalizeLang, t } from './lib/i18n.js';
  import { toast } from './lib/toast.js';
  import { live, startLive, stopLive } from './lib/live.js';
  import BellMark from './components/BellMark.svelte';
  import ToastHost from './components/ToastHost.svelte';
  import Login from './pages/Login.svelte';
  import History from './pages/History.svelte';
  import Rules from './pages/Rules.svelte';
  import Channels from './pages/Channels.svelte';
  import Mesh from './pages/Mesh.svelte';
  import Settings from './pages/Settings.svelte';

  let lang = $state(normalizeLang(globalThis.localStorage?.getItem('mibeebell_lang') ?? 'zh-CN'));
  let route = $state(location.hash.replace('#', '') || '/history');
  let authed = $state(!!getToken());
  let unread = $state(0);
  let rulePrefill = $state(null);

  function setLang(l) {
    lang = l;
    globalThis.localStorage?.setItem('mibeebell_lang', l);
  }
  function nav(r) { route = r; location.hash = r; }
  function hashChange() { route = location.hash.replace('#', '') || '/history'; }

  async function refreshUnread() {
    try {
      const r = await api.notifications('?limit=200');
      unread = (r.notifications ?? []).filter((n) => !(n.ReadAt ?? n.read_at)).length;
    } catch { /* keep last value */ }
  }

  function onLogged() {
    authed = true;
    nav('/history');
  }
  function logout() {
    clearToken();
    stopLive();
    authed = false;
  }

  // fnOS gateway embed: no stored token, but the request may arrive via
  // the NAS desktop session (trusted X-Trim-* identity) — probe once and
  // skip the login screen. Direct access without a token gets Login.
  if (!authed) {
    probeSession()
      .then((s) => { if (s?.via === 'gateway') authed = true; })
      .catch(() => {});
  }

  onMount(() => {
    globalThis.addEventListener?.('hashchange', hashChange);
    const offLive = live.subscribe((ev) => {
      if (ev.kind === 'notification' && !ev.data?.ReadAt) unread += 1;
      if (ev.kind === 'local-read') unread = Math.max(0, unread - ev.count);
    });
    return () => {
      globalThis.removeEventListener?.('hashchange', hashChange);
      offLive();
    };
  });

  // SSE lifecycle follows auth: connect once a session exists, stop on
  // logout. $derived-style effect via $effect.
  $effect(() => {
    if (authed) {
      startLive();
      refreshUnread();
    }
  });

  const NAV = [
    ["/history", "navHistory", "🔔"],
    ["/rules", "navRules", "🔀"],
    ["/channels", "navChannels", "📡"],
    ["/mesh", "navMesh", "🕸"],
    ["/settings", "navSettings", "⚙️"],
  ];
</script>

{#if !authed}
  <Login {lang} onlogged={onLogged} />
{:else}
  <div class="app">
    <header class="topbar">
      <span class="brand"><BellMark size={22} /><span class="t">{t(lang, 'appTitle')}</span></span>
      <nav class="topnav">
        {#each NAV as [r, key, ico]}
          <a
            href={`#${r}`}
            class:active={route === r}
            onclick={() => nav(r)}
          >
            {t(lang, key)}
            {#if r === '/history' && unread > 0}<span class="navdot" title="{unread}"></span>{/if}
          </a>
        {/each}
      </nav>
      <span class="spacer"></span>
      <select
        style="width:auto"
        value={lang}
        onchange={(e) => setLang(e.currentTarget.value)}
        aria-label="language"
      >
        <option value="zh-CN">中文</option>
        <option value="en-US">EN</option>
      </select>
      <button class="ghost" onclick={logout}>{t(lang, 'logout')}</button>
    </header>
    <main class="shell">
      {#if route === '/rules'}
        <Rules {lang} prefill={rulePrefill} onprefillconsumed={() => (rulePrefill = null)} />
      {:else if route === '/channels'}
        <Channels {lang} />
      {:else if route === '/mesh'}
        <Mesh {lang} />
      {:else if route === '/settings'}
        <Settings {lang} />
      {:else}
        <History
          {lang}
          oncreateRule={(n) => { rulePrefill = { Source: n.Source ?? n.source, Type: (n.SourceRef ?? n.source_ref ?? '').split('.').slice(0, 2).join('.') }; nav('/rules'); }}
        />
      {/if}
    </main>
    <nav class="bottomnav" aria-label="main">
      {#each NAV as [r, key, ico]}
        <a href={`#${r}`} class:active={route === r} onclick={() => nav(r)}>
          <span class="ico">{ico}</span>
          <span>{t(lang, key)}</span>
          {#if r === "/history" && unread > 0}<span class="navdot" title="{unread}"></span>{/if}
        </a>
      {/each}
    </nav>
    <ToastHost />
  </div>
{/if}
