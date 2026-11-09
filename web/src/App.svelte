<script>
  import { onMount } from 'svelte';
  import { api, getToken, clearToken, probeSession, onAuthLost } from './lib/api.js';
  import { normalizeLang, t } from './lib/i18n.js';
  import { toast } from './lib/toast.js';
  import { live, startLive, stopLive } from './lib/live.js';
  import BellMark from './components/BellMark.svelte';
  import Icon from './components/Icon.svelte';
  import ToastHost from './components/ToastHost.svelte';
  import SetupWizard from './components/SetupWizard.svelte';
  import Login from './pages/Login.svelte';
  import History from './pages/History.svelte';
  import Rules from './pages/Rules.svelte';
  import Subscriptions from './pages/Subscriptions.svelte';
  import Channels from './pages/Channels.svelte';
  import Settings from './pages/Settings.svelte';

  let lang = $state(normalizeLang(globalThis.localStorage?.getItem('mibeebell_lang') ?? 'zh-CN'));
  let route = $state(location.hash.replace('#', '') || '/history');
  let authed = $state(!!getToken());
  let unread = $state(0);
  let rulePrefill = $state(null);
  let liveConn = $state('unknown'); // SSE: up | down | unknown — surfaced in the topbar
  // Setup wizard: auto-opens right after the first-run password setup;
  // can be reopened from the History checklist card. setupVersion bumps
  // when it closes so History re-derives the checklist immediately.
  let wizardOpen = $state(false);
  let setupVersion = $state(0);

  function setLang(l) {
    lang = l;
    globalThis.localStorage?.setItem('mibeebell_lang', l);
  }
  // /mesh now lives inside Settings — keep old links working.
  function normalizeRoute(r) { return r === '/mesh' ? '/settings' : r; }
  // Every navigation resets the scroll position — deep-linked or
  // long-scrolled pages must not open halfway down the list.
  function scrollTop() { globalThis.scrollTo?.({ top: 0, behavior: 'instant' }); }
  function nav(r) {
    const next = normalizeRoute(r);
    if (next !== route) { route = next; scrollTop(); }
    location.hash = route;
  }
  function hashChange() {
    const raw = location.hash.replace('#', '') || '/history';
    const next = normalizeRoute(raw);
    if (next !== route) { route = next; scrollTop(); }
    if (route !== raw) location.replace(`#${route}`); // don't let old links linger
  }

  async function refreshUnread() {
    try {
      const r = await api.notifications('?limit=200');
      unread = (r.notifications ?? []).filter((n) => !(n.ReadAt ?? n.read_at)).length;
    } catch { /* keep last value */ }
  }

  function onLogged(freshSetup) {
    authed = true;
    nav('/history');
    if (freshSetup) wizardOpen = true;
  }
  function logout() {
    clearToken();
    stopLive();
    authed = false;
    liveConn = 'unknown';
  }

  // 401 mid-session (expiry/revocation) or endSession() after a password
  // change: fall back to Login instead of leaving a dead shell. The
  // reason drives the message — 'password' already toasted in Settings.
  function onSessionLost(reason) {
    if (!authed) return;
    authed = false;
    liveConn = 'unknown';
    stopLive();
    if (reason !== 'password') toast.bad(t(lang, 'sessionExpired'));
  }

  // fnOS gateway embed: no stored token, but the request may arrive via
  // the NAS desktop session (trusted X-Trim-* identity) — probe once and
  // skip the login screen. Direct access without a token gets Login.
  // (run inside onMount: an init-scope read of `authed` would only see
  // the initial value — the compiler warns state_referenced_locally)
  onMount(() => {
    if (!authed) {
      probeSession()
        .then((s) => { if (s?.via === 'gateway') authed = true; })
        .catch(() => {});
    }
  });

  onMount(() => {
    globalThis.addEventListener?.('hashchange', hashChange);
    const offLive = live.subscribe((ev) => {
      if (ev.kind === 'status') liveConn = ev.connected ? 'up' : 'down';
      if (ev.kind === 'reconnect') liveConn = 'down';
      if (ev.kind === 'notification' && !ev.data?.ReadAt) unread += 1;
      if (ev.kind === 'local-read') unread = Math.max(0, unread - ev.count);
    });
    const offAuth = onAuthLost(onSessionLost);
    return () => {
      globalThis.removeEventListener?.('hashchange', hashChange);
      offLive();
      offAuth();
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
    ["/history", "navHistory", "bell"],
    ["/rules", "navRules", "route"],
    ["/subscriptions", "navSubscriptions", "users"],
    ["/channels", "navChannels", "antenna"],
    ["/settings", "navSettings", "sliders"],
  ];
</script>

{#snippet connBadge()}
  {#if liveConn === 'down'}
    <span class="chip live-off" role="status" title="{t(lang, 'sseDown')}">
      <span class="ldot"></span>{t(lang, 'liveDown')}
    </span>
  {/if}
{/snippet}

{#if !authed}
  <Login {lang} onlogged={onLogged} />
{:else}
  <div class="app">    <header class="topbar">
      <span class="brand"><BellMark size={22} /><span class="t">{t(lang, 'appTitle')}</span></span>
      <nav class="topnav">
        {#each NAV as [r, key, ico]}
          <a
            href={`#${r}`}
            class:active={route === r}
            onclick={() => nav(r)}
          >
            <Icon name={ico} size={16} />
            {t(lang, key)}
            {#if r === '/history' && unread > 0}<span class="navdot" title="{unread}"></span>{/if}
          </a>
        {/each}
      </nav>
      <span class="spacer"></span>
      {@render connBadge()}
      <select
        style="width:auto"
        value={lang}
        onchange={(e) => setLang(e.currentTarget.value)}
        aria-label="language"
      >
        <option value="zh-CN">中文</option>
        <option value="en-US">EN</option>
      </select>
      <button class="ghost" onclick={logout}><Icon name="logout" size={15} /> {t(lang, 'logout')}</button>
    </header>
    <main class="shell">
      {#if route === '/rules'}
        <Rules {lang} prefill={rulePrefill} onprefillconsumed={() => (rulePrefill = null)} />
      {:else if route === '/subscriptions'}
        <Subscriptions {lang} />
      {:else if route === '/channels'}
        <Channels {lang} />
      {:else if route === '/settings'}
        <Settings {lang} />
      {:else}
        <History
          {lang}
          setupVersion={setupVersion}
          onopenwizard={() => (wizardOpen = true)}
          onnav={nav}
          oncreateRule={(n) => { rulePrefill = { Source: n.Source ?? n.source, EventID: n.EventID ?? n.event_id }; nav('/rules'); }}
        />
      {/if}
    </main>
    {#if wizardOpen}
      <SetupWizard {lang} onclose={() => { wizardOpen = false; setupVersion += 1; }} />
    {/if}
    <nav class="bottomnav" aria-label="main">
      {#each NAV as [r, key, ico]}
        <a href={`#${r}`} class:active={route === r} onclick={() => nav(r)}>
          <span class="ico"><Icon name={ico} size={19} /></span>
          <span>{t(lang, key)}</span>
          {#if r === "/history" && unread > 0}<span class="navdot" title="{unread}"></span>{/if}
        </a>
      {/each}
    </nav>
  </div>
{/if}
<!-- Toasts live at the root so a session loss (shell → Login) can still
     surface "session expired" instead of unmounting its own message. -->
<ToastHost />
