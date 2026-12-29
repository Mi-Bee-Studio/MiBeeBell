<script>
  import { onMount } from 'svelte';
  import { api, getToken, clearToken, probeSession, onAuthLost } from './lib/api.js';
  import { normalizeLang, t } from './lib/i18n.js';
  import { dayStart } from './lib/notifFilter.js';
  import { toast } from './lib/toast.js';
  import { live, startLive, stopLive } from './lib/live.js';
  import { parseHash, deepLink } from './lib/hashRoute.js';
  import { canLeave } from './lib/unsaved.js';
  import { notifyPref, setNotifyPref, notifyPermission, requestNotifyPermission, shouldNotify, show } from './lib/desktopNotify.js';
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
  const firstHash = parseHash(location.hash.replace('#', ''));
  let route = $state(firstHash.path);
  let deepEvent = $state(firstHash.params.get('event') || ''); // #/history?event=<id> deep link
  let authed = $state(!!getToken());
  let unread = $state(0);
  let rulePrefill = $state(null);
  let liveConn = $state('unknown'); // SSE: up | down | unknown — surfaced in the topbar
  // desktop notifications (PWA M0): SSE notification → Notification API
  // while the page is open; offline push is M1 (HTTPS posture first)
  let notifyOn = $state(notifyPref());
  let notifyPerm = $state(notifyPermission());
  // Setup wizard: auto-opens right after the first-run password setup;
  // can be reopened from the History checklist card. setupVersion bumps
  // when it closes so History re-derives the checklist immediately.
  let wizardOpen = $state(false);
  let setupVersion = $state(0);

  function setLang(l) {
    lang = l;
    globalThis.localStorage?.setItem('mibeebell_lang', l);
    if (typeof document !== 'undefined') document.documentElement.lang = l;
  }
  if (typeof document !== 'undefined') document.documentElement.lang = lang;
  // /mesh now lives inside Settings — keep old links working.
  function normalizeRoute(r) { return r === '/mesh' ? '/settings' : r; }
  // Every navigation resets the scroll position — deep-linked or
  // long-scrolled pages must not open halfway down the list.
  function scrollTop() { globalThis.scrollTo?.({ top: 0, behavior: 'instant' }); }
  function nav(r) {
    const { path, params } = parseHash(r);
    const next = normalizeRoute(path);
    if (next !== route && !canLeave()) return; // unsaved-edit guard (#119)
    deepEvent = params.get('event') || '';
    if (next !== route) { route = next; scrollTop(); }
    location.hash = r;
  }
  function hashChange() {
    const raw = location.hash.replace('#', '') || '/history';
    const { path, params } = parseHash(raw);
    const next = normalizeRoute(path);
    if (next !== route && !canLeave()) { location.hash = '#' + route; return; }
    deepEvent = params.get('event') || '';
    if (next !== route) { route = next; scrollTop(); }
    // a normalized path must not drop the query (deep links survive /mesh → /settings)
    const want = next + (raw.includes('?') ? raw.slice(raw.indexOf('?')) : '');
    if (want !== raw) location.replace(`#${want}`);
  }

  async function toggleDesktopNotify() {
    if (notifyOn) {
      notifyOn = false;
      setNotifyPref(false);
      return;
    }
    notifyPerm = await requestNotifyPermission();
    if (notifyPerm === 'granted') {
      notifyOn = true;
      setNotifyPref(true);
    }
  }

  // Authoritative unread count from the DB — the old ?limit=200 window
  // undercounted whenever more than 200 unread notifications accumulated,
  // and drifted after mark-all-read on the History page.
  async function refreshUnread() {
    try {
      const r = await api.overview(dayStart(Date.now()));
      unread = Number(r.notifications_unread ?? 0);
    } catch { /* keep last value */ }
  }
  let unreadTimer = null;
  function scheduleUnread() {
    clearTimeout(unreadTimer);
    unreadTimer = setTimeout(refreshUnread, 250);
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
      if (ev.kind === 'status') { liveConn = ev.connected ? 'up' : 'down'; if (ev.connected) refreshUnread(); }
      if (ev.kind === 'reconnect') { liveConn = 'down'; refreshUnread(); }
      if (ev.kind === 'notification' && !ev.data?.ReadAt) { unread += 1; scheduleUnread(); }
      if (ev.kind === 'local-read') { unread = Math.max(0, unread - ev.count); scheduleUnread(); }
      if (ev.kind === 'notification' && ev.data) {
        // the open notification center in a visible tab already surfaces it
        const pageSurfacesIt = document.visibilityState === 'visible' && route === '/history';
        if (shouldNotify({ enabled: notifyOn, permission: notifyPerm, pageSurfacesIt, n: ev.data })) {
          show(ev.data, () => {
            globalThis.focus?.();
            nav(deepLink(ev.data.ID ?? ev.data.id));
          });
        }
      }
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
            onclick={(e) => { e.preventDefault(); nav(r); }}
          >
            <Icon name={ico} size={16} />
            {t(lang, key)}
            {#if r === '/history' && unread > 0}<span class="navdot" title="{unread}"></span>{/if}
          </a>
        {/each}
      </nav>
      <span class="spacer"></span>
      {@render connBadge()}
      {#if notifyPerm}
        <button
          class="ghost"
          onclick={toggleDesktopNotify}
          title={t(lang, notifyOn ? 'notifyOnTitle' : 'notifyOffTitle')}
          aria-pressed={notifyOn}
        >
          <Icon name={notifyOn ? 'bell' : 'bellOff'} size={15} />
        </button>
      {/if}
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
        <Rules {lang} prefill={rulePrefill} onprefillconsumed={() => (rulePrefill = null)} onnav={nav} />
      {:else if route === '/subscriptions'}
        <Subscriptions {lang} onnav={nav} />
      {:else if route === '/channels'}
        <Channels {lang} />
      {:else if route === '/settings'}
        <Settings {lang} />
      {:else}
        <History
          {lang}
          setupVersion={setupVersion}
          deeplink={deepEvent}
          ondeeplinkconsumed={() => (deepEvent = '')}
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
        <a href={`#${r}`} class:active={route === r} onclick={(e) => { e.preventDefault(); nav(r); }}>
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
<ToastHost {lang} />
