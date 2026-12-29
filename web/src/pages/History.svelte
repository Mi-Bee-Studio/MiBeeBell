<script>
  import { onDestroy } from 'svelte';
  import { api, noteColor, noteIcon, deliveryLabel, sevLabel, outcomeLabel, recipientLabel, friendlyMessage } from '../lib/api.js';
  import { t, tf, gateLabel } from '../lib/i18n.js';
  import { relTime, absTime, parseTs } from '../lib/time.js';
  import { toast } from '../lib/toast.js';
  import { live, liveChipState } from '../lib/live.js';
  import { pascal, filterNotifications, overviewStats, dayStart, aiSummaryOf, aiStateOf } from '../lib/notifFilter.js';
  import SeverityBadge from '../components/SeverityBadge.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import SetupChecklist from '../components/SetupChecklist.svelte';
  import SilenceManager from '../components/SilenceManager.svelte';
  import ConfirmDialog from '../components/ConfirmDialog.svelte';
  import Modal from '../components/Modal.svelte';
  import Icon from '../components/Icon.svelte';
  import FlowGraph from '../components/FlowGraph.svelte';
import FederationCard from '../components/FederationCard.svelte';
  import { checklistFrom, checklistDone } from '../lib/setupGuide.js';
  import { scopedMatchFrom, SILENCE_SCOPED_DURATIONS } from '../lib/silenceForm.js';
  import { visibleTags } from '../lib/ruleExpr.js';

  let { lang = 'zh-CN', setupVersion = 0, onopenwizard, onnav, oncreateRule,
    deeplink = '', ondeeplinkconsumed } = $props();

  let notifications = $state([]);
  let allSilences = $state([]);    // manager view: includes scheduled/expired
  // active windows derive from the ticking clock so they expire on time
  let silences = $derived(allSilences.filter((x) => parseTs(pascal(x, 'EndsAt') ?? pascal(x, 'ends_at')) > now));
  let overview = $state(null);     // authoritative DB counters (never window-limited)
  let overviewTimer = null;
  let silMgrOpen = $state(false);  // silence-manager modal
  // scoped "silence this" from a notification card: {match, label} pending confirm
  let scopedPending = $state(null);
  let error = $state('');
  let loaded = $state(false);      // first-load gate: skeleton, not empty-state flash
  let limit = $state(50);          // load-more window (reactive: the
                                   // "load more" gate reads it after +=)
  let sevFilter = $state('');      // '' = all
  let personFilter = $state(0);    // subscription id; 0 = everyone (P2)
  let subsList = $state([]);       // subscriptions for the person picker
  let unreadOnly = $state(false);
  let search = $state('');
  let aiSource = $state('');       // exact source filter applied by AI query (#120)
  // AI natural-language query (ai-roadmap nl-query): the LLM translates
  // the question into a structured filter which we apply to the existing
  // controls — results and the parsed filter stay fully transparent.
  let aiAsk = $state(false);       // modal open
  let aiQ = $state('');            // question
  let aiBusy = $state(false);
  let aiResult = $state(null);     // { filter, total, conversation_id, follow_up }
  let aiConv = $state('');         // multi-turn conversation id (#122)

  async function runAIQuery() {
    if (!aiQ.trim() || aiBusy) return;
    aiBusy = true;
    try {
      const r = await api.aiQuery(aiQ.trim(), aiConv);
      aiResult = r;
      aiConv = r?.conversation_id || '';
    } catch (e) {
      toast.bad(e.friendly || e.message);
    } finally {
      aiBusy = false;
    }
  }

  function applyAIResult() {
    const f = aiResult?.filter ?? {};
    sevFilter = f.severity || '';
    unreadOnly = !!f.unread;
    search = f.keyword || '';
    aiSource = f.source || ''; // exact match, never merged into substring search
    sinceMs = f.since_hours ? Date.now() - f.since_hours * 3600_000 : 0;
    aiAsk = false;
  }

  // Root-cause correlation (ai-roadmap correlate): recent notifications
  // clustered by time proximity + source relations; LLM adds a one-line
  // probable cause per cluster when a tier-2 provider is configured.
  // End-to-end trace drill-down (#125): one notification from ingress
  // through gates/rule to deliveries, recipients and escalations.
  let traceOpen = $state(null);
  let traceData = $state(null);
  let traceBusy = $state(false);
  async function openTrace(n) {
    const id = pascal(n, 'ID');
    traceOpen = n; traceData = null; traceBusy = true;
    try { traceData = await api.notificationTrace(id); }
    catch (e) { toast.bad(e.friendly || e.message); }
    finally { traceBusy = false; }
  }
  async function openTraceById(id) {
    await openTrace({ ID: id });
    const target = notifications.find((n) => pascal(n, 'ID') === id);
    if (target) traceOpen = target;
  }
  let corrOpen = $state(false);
  let corrBusy = $state(false);
  let corrClusters = $state(null);
  let corrHours = $state(24);

  async function openCorrelate() {
    corrOpen = true;
    if (corrClusters !== null || corrBusy) return;
    corrBusy = true;
    try {
      const r = await api.aiCorrelate(corrHours);
      corrClusters = r.clusters ?? [];
    } catch (e) {
      toast.bad(e.friendly || e.message);
      corrClusters = [];
    } finally {
      corrBusy = false;
    }
  }

  async function rerunCorrelate() {
    corrClusters = null;
    await openCorrelate();
  }
  let expanded = $state(null);     // notification id
  let deliveries = $state([]);
  let eventDetails = $state({});  // notification ID → original ingested event
  let aiStatus = $state(null);    // /ai/status: real analyzers & budget
  let failedNotifs = $state({});  // notification ID → has failed delivery (SSE + detail)
  let loadingMore = $state(false);
  let sentinel = $state(null);
  let freshIds = $state([]);
  let pendingSilence = $state(null); // duration key → confirm dialog (mis-click guard)
  let tested = new Set();          // feedback already sent (event ids)
  let pollTimer = null;
  let now = $state(Date.now());
  // stream chip: seeded from the shared bus (this view may mount long after
  // the stream connected — no new status event will come), then tracked
  let liveOn = $state(live.connected);
  let liveSeen = $state(live.connected);
  let liveChip = $derived(liveChipState({ connected: liveOn, seen: liveSeen, lastEventId: live.lastEventId }));

  // Setup checklist (onboarding UX): the four milestones with jump
  // links, derived from the real lists. Loaded while incomplete — a
  // finished install never pays for it (and SSE arrivals flip the
  // "first alert" item locally without a refetch).
  let setupItems = $state(null);
  let setupDismissed = $state(globalThis.localStorage?.getItem('mibeebell_setup_dismissed') === '1');

  async function loadSetup() {
    try {
      const [c, r, tk] = await Promise.all([api.listChannels(), api.listRules(), api.listIngestTokens()]);
      setupItems = checklistFrom({
        channels: c.channels ?? [],
        rules: r.rules ?? [],
        tokens: tk.tokens ?? [],
        notifications,
      });
    } catch { setupItems = null; }
  }
  function dismissSetup() {
    setupDismissed = true;
    globalThis.localStorage?.setItem('mibeebell_setup_dismissed', '1');
  }
  function markAlertArrived() {
    if (setupItems) setupItems = setupItems.map((i) => (i.key === 'alert' ? { ...i, done: true } : i));
  }
  $effect(() => {
    // initial + after every wizard close (setupVersion bump)
    if (setupVersion >= 0) loadSetup();
  });

  const SEVS = ['info', 'warning', 'error', 'critical'];
  const SILENCE_KEYS = { '30m': 'silence30m', '1h': 'silence1h', '6h': 'silence6h', '24h': 'silence24h' };

  // Single load entry point (#120): person filter + limit live in one
  // query, and no $effect re-runs it — changing limit/person calls load()
  // explicitly so the page never fires duplicate fetches.
  async function load() {
    api.listSubscriptions().then((r) => { subsList = r.subscriptions ?? []; }).catch(() => {});
    try {
      const q = new URLSearchParams({ limit: String(limit) });
      if (personFilter) q.set('subscription_id', String(personFilter));
      const [n, s] = await Promise.all([api.notifications(`?${q.toString()}`), api.listSilences()]);
      notifications = n.notifications ?? [];
      // all silences feed the manager; the chips row derives live ones
      allSilences = s.silences ?? [];
      error = '';
      api.aiStatus().then((x) => (aiStatus = x)).catch(() => {});
      loadOverview();
    } catch (e) {
      error = e.friendly || friendlyMessage(e, lang);
    } finally {
      loaded = true;
      // checklist fetch and this load race on mount: whichever finishes
      // later must still flip the "first alert" item
      if (notifications.length > 0) markAlertArrived();
    }
  }

  // filtered list: severity seg + unread toggle + substring search + the
  // NL-query time window (sinceMs, set by the AI ask box)
  // (pure logic lives in lib/notifFilter.js and is unit-tested)
  let sinceMs = $state(0);
  let filtered = $derived(filterNotifications(notifications, { sev: sevFilter, unreadOnly, search, source: aiSource })
    .filter((n) => !sinceMs || parseTs(pascal(n, 'CreatedAt')) >= sinceMs));

  // header cards: today / today-critical / unread — one pass in
  // lib/notifFilter.js (day-boundary logic was hand-written twice here)
  // Authoritative DB counters for the four header cards. Until the first
  // overview response arrives, fall back to the loaded list so the cards are
  // never blank; once loaded they always reflect the full retained tables.
  async function loadOverview() {
    try {
      const r = await api.overview(dayStart(now));
      // the API speaks snake_case (notifications_today / …); the cards read
      // the short {today, critical, unread} shape overviewStats() returns
      overview = {
        today: Number(r.notifications_today ?? 0),
        critical: Number(r.notifications_critical_today ?? 0),
        unread: Number(r.notifications_unread ?? 0),
      };
    } catch { /* keep last value */ }
  }
  function scheduleOverview() {
    clearTimeout(overviewTimer);
    overviewTimer = setTimeout(loadOverview, 250);
  }
  let stats = $derived(overview ?? overviewStats(notifications, now));
  let todayCount = $derived(stats.today);
  let todayCritical = $derived(stats.critical);
  let unreadCountStat = $derived(stats.unread);

  async function toggle(n) {
    const id = pascal(n, 'ID');
    if (expanded === id) { expanded = null; return; }
    expanded = id;
    deliveries = [];
    api.deliveries(id).then((d) => {
      if (expanded !== id) return;
      deliveries = d.deliveries ?? [];
      const bad = deliveries.some((x) => (x.Status ?? x.status) === 'failed');
      if (bad) failedNotifs = { ...failedNotifs, [id]: true };
    }).catch((e) => toast.bad(e.friendly || e.message));
    const evId = pascal(n, 'EventID');
    if (evId && !eventDetails[id]) {
      api.getEvent(evId).then((ev) => {
        if (expanded === id) eventDetails = { ...eventDetails, [id]: ev };
      }).catch(() => {});
    }
    if (!pascal(n, 'ReadAt')) markRead(n);
  }

  async function markRead(n) {
    try {
      await api.markRead(pascal(n, 'ID'));
      n.ReadAt = n.ReadAt ?? new Date().toISOString();
      live.emit({ kind: 'local-read', count: 1 });
      notifications = notifications;
      loadOverview();
    } catch { /* optimistic anyway */ }
  }

  async function markAllRead() {
    // Server-side mark-all: the authoritative unread counter can exceed the
    // loaded page, so marking only visible rows would leave the badge and
    // header card disagreeing with the button's promise.
    try {
      const r = await api.markAllRead();
      const ts = new Date().toISOString();
      for (const n of notifications) if (!pascal(n, 'ReadAt')) n.ReadAt = ts;
      notifications = notifications;
      live.emit({ kind: 'local-read', count: Number(r.count ?? 0) });
      loadOverview();
      toast.ok(t(lang, 'saved'));
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  async function sendFeedback(n, useful) {
    const ev = pascal(n, 'EventID');
    if (!ev || tested.has(ev)) return;
    tested.add(ev);
    try {
      await api.feedback(ev, useful);
      toast.ok(t(lang, 'feedbackThanks'));
    } catch (e) {
      tested.delete(ev);
      toast.bad(e.friendly || e.message);
    }
  }

  // Global silence (mutes EVERYTHING) — explicit catch-all window; always
  // goes through a confirm (v0.3: dedup_key is not a silence target).
  function askSilence(duration) { pendingSilence = duration; }
  async function confirmSilence() {
    const duration = pendingSilence;
    pendingSilence = null;
    if (!duration) return;
    try {
      await api.quickSilence('all', duration);
      toast.ok(t(lang, 'silenceCreated'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  async function liftSilence(id) {
    try {
      await api.deleteSilence(id);
      toast.ok(t(lang, 'silenceDeleted'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  // Scoped "silence this" — mutes only this notification's source+type for
  // the chosen duration (match-scoped absolute window).
  // Notifications carry no type: it comes from the event (pruned by
  // retention → source-only scope, which the confirm dialog spells out).
  async function askScopedSilence(n, label) {
    let ev = null;
    const id = pascal(n, 'EventID');
    if (id) {
      try { ev = await api.getEvent(id); } catch { /* pruned: source-only scope */ }
    }
    scopedPending = { match: scopedMatchFrom(n, ev), label };
  }
  async function confirmScopedSilence() {
    const p = scopedPending;
    scopedPending = null;
    if (!p) return;
    const ms = SILENCE_SCOPED_DURATIONS.find((d) => d.label === p.label)?.ms ?? 3600_000;
    try {
      await api.createSilence({
        match: p.match,
        starts_at: Date.now(),
        ends_at: Date.now() + ms,
        comment: `scoped ${p.label}`,
      });
      toast.ok(t(lang, 'silenceCreated'));
      await load();
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  function copyTrace(id) {
    try { navigator.clipboard?.writeText(id); toast.ok(t(lang, 'copied')); } catch { /* insecure context */ }
  }

  function aiStatusLine() {
    const names = (aiStatus?.analyzers ?? []).map((a) => a.name).join(' + ');
    if (!names) return t(lang, 'aiOffStatus');
    return tf(lang, 'aiCurrentAnalyzers', {
      names, used: aiStatus?.tier2_used_today ?? 0, budget: aiStatus?.daily_budget ?? 0,
    });
  }
  // Per-notification AI truth: only claim AI intervention when this very row
  // carries AI output (summary prepended / degradation annotation).
  function aiState(n) {
    return aiStateOf(n, eventDetails[pascal(n, 'ID')]);
  }
  function aiText(n) {
    const state = aiState(n);
    if (state === 'degraded') {
      const st = String(pascal(n, 'AIStatus') ?? '').trim();
      return st ? `${t(lang, 'aiDegraded')}：${st}` : t(lang, 'aiDegraded');
    }
    return state === 'applied' ? t(lang, 'aiAppliedSummary') : t(lang, 'aiNotApplied');
  }
  function aiColor(n) {
    const state = aiState(n);
    return state === 'degraded' ? 'var(--warn)' : state === 'applied' ? 'var(--ok)' : 'var(--muted)';
  }
  function aiSummary(n) {
    return aiSummaryOf(n, eventDetails[pascal(n, 'ID')]);
  }

  function prettyBody(n) {
    if (!n) return '';
    const raw = pascal(n, 'Body') ?? '';
    if (!raw) return '';
    try { return JSON.stringify(JSON.parse(raw), null, 2); } catch { return raw; }
  }

  function delivClass(st) {
    if (st === 'sent') return 'ok';
    if (st.startsWith('skipped')) return 'skip';
    return 'bad';
  }

  // SSE: live insert + delivery refresh for the open card.
  const unsubLive = live.subscribe((ev) => {
    if (ev.kind === "status") { liveOn = ev.connected; liveSeen = true; if (ev.connected) loadOverview(); }
    if (ev.kind === 'reconnect') { liveSeen = true; loadOverview(); }
    if (ev.kind === 'notification' && ev.data) {
      const d = ev.data;
      if (!notifications.some((n) => pascal(n, 'ID') === (d.ID ?? d.id))) {
        notifications = [d, ...notifications];
        freshIds = [...freshIds, d.ID ?? d.id];
        markAlertArrived();
        setTimeout(() => { freshIds = freshIds.filter((x) => x !== (d.ID ?? d.id)); }, 1200);
        scheduleOverview();
        if (d.Resolved) {
          toast.ok(d.Title ?? t(lang, 'appTitle')); // a recovery is good news, never a red alarm
        } else if (d.Severity === 'critical' || d.Severity === 'error') {
          toast.bad(d.Title ?? t(lang, 'appTitle'));
        }
      }
    }
    if (ev.kind === 'delivery' && ev.data?.status === 'failed' && ev.data?.notification_id) {
      const nid = String(ev.data.notification_id);
      if (!failedNotifs[nid]) failedNotifs = { ...failedNotifs, [nid]: true };
    }
    if (ev.kind === 'delivery' && expanded && ev.data?.notification_id === expanded) {
      api.deliveries(expanded).then((x) => (deliveries = x.deliveries ?? [])).catch(() => {});
    }
  });

  // #/history?event=<id> deep link (notification click, shared links):
  // once the list is loaded, expand the card, mark it read and scroll it
  // into view; consumed either way so a stale link never sticks.
  $effect(() => {
    if (!deeplink || !loaded) return;
    const target = notifications.find((n) => pascal(n, 'ID') === deeplink);
    if (target) {
      if (expanded !== deeplink) toggle(target);
      requestAnimationFrame(() => {
        document.querySelector(`[data-notif="${CSS.escape(deeplink)}"]`)
          ?.scrollIntoView({ block: 'center', behavior: 'smooth' });
      });
    }
    ondeeplinkconsumed?.();
  });

  // Seamless infinite scroll: load the next page as the sentinel enters the
  // viewport instead of growing an explicit "load more" button row.
  async function loadNextPage() {
    if (loadingMore || notifications.length < limit) return;
    loadingMore = true;
    try { limit += 50; await load(); } finally { loadingMore = false; }
  }
  $effect(() => {
    if (!sentinel || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) loadNextPage();
    }, { rootMargin: '300px' });
    io.observe(sentinel);
    return () => io.disconnect();
  });

  load();
  loadOverview();
  pollTimer = setInterval(() => { if (!live.connected) { load(); loadOverview(); } }, 12000);
  const tickTimer = setInterval(() => { now = Date.now(); loadOverview(); }, 30000); // relative times + day rollover + silence expiry
  onDestroy(() => { unsubLive(); clearInterval(overviewTimer); clearInterval(pollTimer); clearInterval(tickTimer); });
</script>

<div class="page-head">
  <div>
    <h1><Icon name="bell" size={19} /> {t(lang, 'navHistory')}</h1>
    <div class="sub">
      {#if liveChip === 'on'}<span class="chip accent"><Icon name="zap" size={12} /> {t(lang, 'liveOn')}</span>
      {:else}<span class="chip">{t(lang, { connecting: 'liveConnecting', reconnecting: 'liveReconnecting', off: 'liveOff' }[liveChip])}</span>{/if}
    </div>
  </div>
  <div class="row">
    <button onclick={markAllRead} disabled={unreadCountStat === 0}>{t(lang, 'markAllRead')}</button>
    <div class="seg seg-wrap">
      {#each [['30m','silence30m'],['1h','silence1h'],['6h','silence6h'],['24h','silence24h']] as [d, k]}
        <button onclick={() => askSilence(d)}>{t(lang, k)}</button>
      {/each}
    </div>
    <button class="ghost" onclick={() => (silMgrOpen = true)} title={t(lang, 'silenceManagerTitle')}>
      <Icon name="bellOff" size={14} /> {t(lang, 'silenceManager')}
    </button>
  </div>
</div>

<div class="stats">
  <div class="stat accent"><span class="v">{todayCount}</span><span class="k">{t(lang, 'today')}</span></div>
  <div class="stat {unreadCountStat ? 'warn' : ''}"><span class="v">{unreadCountStat}</span><span class="k">{t(lang, 'unreadStat')}</span></div>
  <div class="stat {todayCritical ? 'bad' : ''}"><span class="v">{todayCritical}</span><span class="k">{t(lang, 'criticalStat')}</span></div>
  <div class="stat {silences.length ? 'ok' : ''}"><span class="v">{silences.length}</span><span class="k">{t(lang, 'activeSilences')}</span></div>
</div>

<FlowGraph {lang} notifications={notifications} onopennotif={openTraceById} />

<FederationCard {lang} onfiltersource={(src) => (search = src)} />

{#if setupItems && !checklistDone(setupItems) && !setupDismissed}
  <SetupChecklist {lang} items={setupItems} onopenwizard={onopenwizard} onnav={onnav} ondismiss={dismissSetup} />
{/if}

{#if silences.length}
  <div class="row" style="margin-bottom:14px">
    {#each silences as s (s.ID ?? s.id)}
      <span class="chip accent" title="{absTime(pascal(s,'StartsAt') ?? pascal(s,'starts_at'))} → {absTime(pascal(s,'EndsAt') ?? pascal(s,'ends_at'))}">
        <Icon name="bellOff" size={13} /> {t(lang,'expiresAt')} {relTime(pascal(s, 'EndsAt') ?? pascal(s, 'ends_at'), lang)}
        <button class="ghost sm" onclick={() => liftSilence(s.ID ?? s.id)} aria-label={t(lang, 'ariaLift')}><Icon name="x" size={12} /></button>
      </span>
    {/each}
  </div>
{/if}

<div class="toolbar">
  <div class="seg">
    <button class:on={!sevFilter} onclick={() => (sevFilter = '')}>{t(lang, 'all')}</button>
    {#each SEVS as sv}
      <button class:on={sevFilter === sv} onclick={() => (sevFilter = sv)}>{sevLabel(lang, sv)}</button>
    {/each}
  </div>
  {#if subsList.length}
    <select style="width:auto" value={personFilter}
      onchange={(e) => { personFilter = Number(e.currentTarget.value); load(); }}
      aria-label={t(lang, 'personView')} title={t(lang, 'personViewHint')}>
      <option value={0}>{t(lang, 'personViewAll')}</option>
      {#each subsList as sb (sb.ID)}
        <option value={sb.ID}>{sb.Name}</option>
      {/each}
    </select>
  {/if}
  <label class="pk" style="cursor:pointer">
    <input type="checkbox" checked={unreadOnly} onchange={(e) => (unreadOnly = e.currentTarget.checked)} />
    <span>{t(lang, 'filterUnread')}</span>
  </label>
  <div class="grow search">
    <Icon name="search" size={15} class="sico" />
    <input placeholder={t(lang, 'searchPlaceholder')} bind:value={search} />
  </div>
  {#if sinceMs}
    <button class="chip" onclick={() => (sinceMs = 0)} title={t(lang, 'clear')}>
      <Icon name="clock" size={11} /> ≤{Math.round((Date.now() - sinceMs) / 3600_000)}h ×
    </button>
  {/if}
  {#if aiSource}
    <button class="chip" onclick={() => (aiSource = '')} title={t(lang, 'exactSourceChip')}>
      {tf(lang, 'sourceChip', { name: aiSource })} ×
    </button>
  {/if}
  <button class="ghost sm" onclick={() => { aiAsk = true; }} title={t(lang, 'aiQueryTitle')}>
    <Icon name="bot" size={13} /> AI
  </button>
  <button class="ghost sm" onclick={openCorrelate} title={t(lang, 'aiCorrelateTitle')}>
    <Icon name="cluster" size={13} />
  </button>
</div>

{#if error}<p class="form-err">{error} <button class="sm" onclick={() => load()}>{t(lang, 'retry')}</button></p>{/if}

{#if !loaded && !error}
  <!-- first load: skeleton rows instead of flashing the empty state -->
  <div class="skel-list" aria-busy="true" aria-label={t(lang, 'loading')}>
    {#each Array(5) as _}
      <div class="skel skel-card">
        <div class="skel-line w70"></div>
        <div class="skel-line w40"></div>
      </div>
    {/each}
  </div>
{:else if filtered.length === 0}
  <EmptyState
    art="bell"
    title={t(lang, notifications.length ? 'emptyNotifFiltered' : 'emptyNotifTitle')}
    desc={notifications.length ? '' : t(lang, 'emptyNotifDesc')}
  >
    {#snippet action()}
      <!-- the wizard entry only belongs to the truly-empty list; a filtered
           empty view is not a setup problem. The {#if} lives INSIDE the
           snippet: a snippet wrapped in {#if} is never passed as a prop. -->
      {#if notifications.length === 0}
        <button class="primary" onclick={onopenwizard}><Icon name="flag" size={14} /> {t(lang, 'setupOpenWizard')}</button>
      {/if}
    {/snippet}
  </EmptyState>
{:else}
  <div class="notif-list">
    {#each filtered as n (pascal(n, 'ID'))}
      <div
        data-notif={pascal(n, 'ID')}
        class="notif {expanded === pascal(n, 'ID') ? 'open' : ''} {freshIds.includes(pascal(n, 'ID')) ? 'fresh' : ''}"
        class:unread={!pascal(n, 'ReadAt')}
        style="--sev:{noteColor(pascal(n, 'Severity'), pascal(n, 'Resolved'))}"
        role="button"
        tabindex="0"
        aria-expanded={expanded === pascal(n, 'ID')}
        onclick={() => toggle(n)}
        onkeydown={(e) => {
          // Only the card itself toggles — Enter/Space pressed on a
          // nested control (feedback, silence, links) must not
          // bubble up and collapse the card underneath the user.
          if (e.target !== e.currentTarget) return;
          if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggle(n); }
        }}
      >
        <div class="sev-ico" style="background:color-mix(in srgb, {noteColor(pascal(n, 'Severity'), pascal(n, 'Resolved'))} 16%, transparent);color:{noteColor(pascal(n, 'Severity'), pascal(n, 'Resolved'))}"><Icon name={noteIcon(pascal(n, 'Severity'), pascal(n, 'Resolved'))} size={17} /></div>
        <div class="main">
          <div class="t1">
            <span class="title">{pascal(n, 'Title')}</span>
            {#if pascal(n, 'Resolved')}
              <span class="badge resolved"><Icon name="check" size={11} /> {t(lang, 'resolvedBadge')}</span>
            {:else}
              <SeverityBadge sev={pascal(n, 'Severity')} {lang} />
            {/if}
            {#if failedNotifs[pascal(n, 'ID')]}<span class="badge" style="color:var(--bad);border-color:var(--bad)"><Icon name="alert" size={11} /> {t(lang, 'deliveryFailedBadge')}</span>{/if}
            {#if pascal(n, 'Escalated')}<span class="badge esc"><Icon name="chevronsUp" size={11} /> {t(lang, 'escalated')}</span>{/if}
            {#if pascal(n, 'AIStatus')}<span class="badge ai-degraded" title={pascal(n, 'AIStatus')}><Icon name="bot" size={11} /> {t(lang, 'aiDegraded')}</span>{/if}
          </div>
          <div class="t2">
            {#if pascal(n, 'Source')}<span class="chip" title={t(lang, 'source')}>{tf(lang, 'sourceChip', { name: pascal(n, 'Source') })}</span>{/if}
            {#if pascal(n, 'SourceRef')}<span class="mono">{pascal(n, 'SourceRef')}</span>{/if}
            <span title={absTime(pascal(n, 'CreatedAt'))}>{relTime(pascal(n, 'CreatedAt'), lang)}</span>
          </div>

          {#if expanded === pascal(n, 'ID')}
            <div class="notif-detail" onclick={(e) => e.stopPropagation()} role="presentation">
              <div class="kv">
                <span class="k">{t(lang, 'source')}</span><span class="v">{pascal(n, 'Source') || t(lang, 'never')}</span>
                <span class="k">{t(lang, 'eventKey')}</span><span class="v mono">{pascal(n, 'EventID')}</span>
                {#if pascal(n, 'AIStatus')}
                  <span class="k">AI</span><span class="v" style="color:var(--warn)">{pascal(n, 'AIStatus')}</span>
                {/if}
                {#if pascal(n, 'TraceID')}
                  <span class="k">{t(lang, 'traceIdLabel')}</span><span class="v mono">{pascal(n, 'TraceID')}</span>
                {/if}
                {#if pascal(n, 'SnapshotURL')}
                  <span class="k">{t(lang, 'snapshotKey')}</span><span class="v"><a href={pascal(n, 'SnapshotURL')} target="_blank" rel="noopener">{pascal(n, 'SnapshotURL')}</a></span>
                {/if}
              </div>
              <p class="hint" style="margin:8px 0 6px"><Icon name="activity" size={12} /> {t(lang, 'compareTitle')}</p>
              <div class="compare">
                <div class="cmp-col">
                  <div class="cmp-t">{t(lang, 'compareRaw')}</div>
                  {#if eventDetails[pascal(n, 'ID')]}
                    {@const ev = eventDetails[pascal(n, 'ID')]}
                    <div class="kv">
                      <span class="k">{t(lang, 'source')}</span><span class="v mono">{pascal(ev, 'Source') || '—'}</span>
                      <span class="k">{t(lang, 'matchType')}</span><span class="v mono">{pascal(ev, 'Type') || '—'}</span>
                      <span class="k">{t(lang, 'severity')}</span><span class="v">{pascal(ev, 'Severity') ? sevLabel(lang, pascal(ev, 'Severity')) : '—'}</span>
                      <span class="k">{t(lang, 'eventKey')}</span><span class="v mono">{pascal(ev, 'SourceRef') || '—'}</span>
                    </div>
                    {#if prettyBody(ev)}<pre class="snippet">{prettyBody(ev)}</pre>{/if}
                    {#if ev.Tags && Object.keys(visibleTags(ev.Tags)).length}
                      <div class="row" style="flex-wrap:wrap;gap:4px;margin-top:6px">
                        {#each Object.entries(visibleTags(ev.Tags)) as [k, v] (k)}<span class="chip mono">{k}={v}</span>{/each}
                      </div>
                    {/if}
                  {:else}
                    <p class="hint">{t(lang, 'comparePruned')}</p>
                  {/if}
                </div>
                <div class="cmp-col">
                  <div class="cmp-t">{t(lang, 'compareOut')}</div>
                  <div class="kv">
                    <span class="k">{t(lang, 'severity')}</span><span class="v">{pascal(n, 'Resolved') ? t(lang, 'resolvedBadge') : pascal(n, 'Severity') ? sevLabel(lang, pascal(n, 'Severity')) : '—'}</span>
                    <span class="k">{t(lang, 'compareRule')}</span><span class="v mono">#{pascal(n, 'RuleID') || '—'}</span>
                    <span class="k" title={aiStatusLine()}>AI</span><span class="v" style="color:{aiColor(n)}">{aiText(n)}</span>
                  </div>
                  {#if aiSummary(n)}<p class="hint" style="margin:6px 0 4px"><Icon name="bot" size={12} /> {t(lang, 'aiSummaryLabel')}：{aiSummary(n)}</p>{/if}
                  {#if prettyBody(n)}<pre class="snippet">{prettyBody(n)}</pre>{/if}
                </div>
              </div>

              <div class="muted" style="font-size:12px;margin:8px 0 4px">{t(lang, 'deliveries')}</div>
              {#if deliveries.length}
                <div class="deliv">
                  {#each deliveries as d (d.ID ?? d.id)}
                    <div class="row">
                      <span class="dot {delivClass(d.Status ?? d.status)}"></span>
                      <span class="chn">{d.ChannelName ?? d.channel_name}</span>
                      <span class="meta">
                        {deliveryLabel(lang, d.Status ?? d.status)}
                        ×{d.Attempt ?? d.attempt}
                        {#if d.Error ?? d.error}· {d.Error ?? d.error}{/if}
                      </span>
                    </div>
                  {/each}
                </div>
              {:else}
                <p class="muted" style="font-size:12px">{t(lang, 'noDeliveries')}</p>
              {/if}

              <div class="row" style="margin-top:12px">
                <span class="muted" style="font-size:12px">{t(lang, 'feedbackQ')}</span>
                <button class="sm" onclick={() => sendFeedback(n, true)} disabled={tested.has(pascal(n, 'EventID'))}><Icon name="thumbsUp" size={13} /> {t(lang, 'useful')}</button>
                <button class="sm" onclick={() => sendFeedback(n, false)} disabled={tested.has(pascal(n, 'EventID'))}><Icon name="thumbsDown" size={13} /> {t(lang, 'falseAlarm')}</button>
                {#if !pascal(n, 'ReadAt')}
                  <button class="sm ghost" onclick={() => markRead(n)}>{t(lang, 'markRead')}</button>
                {/if}
                <button class="sm" onclick={() => openTrace(n)}><Icon name="activity" size={13} /> {t(lang, 'traceOpen')}</button>
                <!-- silence v2: mute this source+type, not everything -->
                <span class="row" style="gap:4px;margin-left:4px">
                  {#each SILENCE_SCOPED_DURATIONS as d}
                    <button class="sm ghost" title={t(lang, 'silenceScopedTitle')} onclick={() => askScopedSilence(n, d.label)}>
                      <Icon name="bellOff" size={12} /> {d.label}
                    </button>
                  {/each}
                </span>
                {#if pascal(n, 'SourceRef')}
                  <button class="sm ghost" onclick={() => oncreateRule?.(n)}><Icon name="route" size={13} /> {t(lang, 'ruleFromThis')}</button>
                {/if}
              </div>
            </div>
          {/if}
        </div>
        <div class="when" title={absTime(pascal(n, 'CreatedAt'))}>{relTime(pascal(n, 'CreatedAt'), lang)}</div>
      </div>
    {/each}
  </div>
  {#if notifications.length >= limit}
    <div class="loadmore" bind:this={sentinel}>
      {#if loadingMore}<span class="hint">{t(lang, 'loadingMore')}</span>
      {:else}<button onclick={loadNextPage}>{t(lang, 'loadMore')}</button>{/if}
    </div>
  {/if}
{/if}

{#if pendingSilence}
  <ConfirmDialog
    {lang}
    title={t(lang, 'silenceConfirmTitle')}
    desc={t(lang, 'silenceConfirmDesc') + ' · ' + t(lang, SILENCE_KEYS[pendingSilence])}
    danger={true}
    onconfirm={confirmSilence}
    oncancel={() => (pendingSilence = null)}
  />
{/if}

{#if scopedPending}
  <ConfirmDialog
    {lang}
    title={t(lang, 'silenceScopedTitle')}
    desc={`${scopedPending.match.source || '*'} · ${scopedPending.match.type || '*'} → ${scopedPending.label}`}
    onconfirm={confirmScopedSilence}
    oncancel={() => (scopedPending = null)}
  />
{/if}

{#if silMgrOpen}
  <SilenceManager
    {lang}
    silences={allSilences}
    onclose={() => (silMgrOpen = false)}
    onchanged={load}
  />
{/if}

{#if aiAsk}
  <Modal title={t(lang, 'aiQueryTitle')} onclose={() => { aiAsk = false; aiResult = null; aiConv = ''; }}>
    <p class="hint">{t(lang, 'aiQueryDesc')}</p>
    <input bind:value={aiQ} placeholder={t(lang, 'aiQueryPlaceholder')} />
    <div class="err">{aiBusy ? t(lang, 'loading') : ''}</div>
    {#if aiResult}
      <div style="margin-top:10px">
        <p class="hint">{t(lang, 'aiQueryParsed')}:</p>
        <div style="display:flex;gap:6px;flex-wrap:wrap">
          {#if aiResult.filter.since_hours}<span class="chip"><Icon name="clock" size={11} /> {aiResult.filter.since_hours}h</span>{/if}
          {#if aiResult.filter.severity}<span class="chip">{sevLabel(lang, aiResult.filter.severity)}</span>{/if}
          {#if aiResult.filter.source}<span class="chip">{aiResult.filter.source}</span>{/if}
          {#if aiResult.filter.keyword}<span class="chip">“{aiResult.filter.keyword}”</span>{/if}
          {#if aiResult.filter.unread}<span class="chip">{t(lang, 'filterUnread')}</span>{/if}
          <span class="chip accent">{t(lang, 'aiQueryTotal')}: {aiResult.total}</span>
          {#if aiResult.follow_up}<span class="chip">{t(lang, 'aiQueryFollowUp')}</span>{/if}
        </div>
        <button class="primary" style="margin-top:12px" onclick={applyAIResult}>
          <Icon name="search" size={13} /> {t(lang, 'aiQueryApply')}
        </button>
      </div>
    {/if}
    <button style="margin-top:10px" disabled={aiBusy || !aiQ.trim()} onclick={runAIQuery}>
      <Icon name="bot" size={13} /> {t(lang, 'aiQueryRun')}
    </button>
  </Modal>
{/if}

{#if corrOpen}
  <Modal title={t(lang, 'aiCorrelateTitle')} onclose={() => (corrOpen = false)}>
    <p class="hint">{t(lang, 'aiCorrelateDesc')}</p>
    <div class="row" style="gap:8px;align-items:center;margin:6px 0 10px">
      <label class="lbl" for="corr-h" style="margin:0">{t(lang, 'aiCorrelateWindow')}</label>
      <select id="corr-h" bind:value={corrHours} onchange={rerunCorrelate} style="max-width:120px">
        <option value={1}>1h</option>
        <option value={6}>6h</option>
        <option value={24}>24h</option>
        <option value={168}>7d</option>
      </select>
    </div>
    {#if corrBusy}
      <p class="hint">{t(lang, 'loading')}</p>
    {:else if corrClusters?.length === 0}
      <p class="hint">{t(lang, 'aiCorrelateEmpty')}</p>
    {:else}
      <div style="display:flex;flex-direction:column;gap:10px;max-height:420px;overflow:auto">
        {#each corrClusters as c, i (i)}
          <div class="item-card" style="padding:10px 12px">
            <div style="font-size:12.5px">{c.cause}</div>
            <div class="row" style="gap:6px;margin-top:6px;flex-wrap:wrap">
              <span class="chip">{tf(lang, 'aiCorrelateSignals', { n: c.signals })}</span>
              <span class="chip">{sevLabel(lang, c.severity)}</span>
              {#each c.sources as s}<span class="chip">{s}</span>{/each}
              <span class="muted" style="font-size:11px">{absTime(c.first_seen)} – {absTime(c.last_seen)}</span>
            </div>
            {#if c.titles?.length}
              <div class="muted mono" style="font-size:11px;margin-top:4px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title={c.titles.join(' · ')}>
                {c.titles.join(' · ')}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </Modal>
{/if}

{#if traceOpen}
  <Modal title={t(lang, 'traceTitle')} onclose={() => (traceOpen = null)} {lang}>
    {#if traceBusy}
      <p class="hint">{t(lang, 'traceLoading')}</p>
    {:else if !traceData}
      <p class="hint">{t(lang, 'traceEmpty')}</p>
    {:else}
      {@const d = traceData}
      {@const out = d.outcome}
      <div class="trace-flow" style="display:flex;flex-direction:column;gap:10px">
        <section>
          <div class="lbl">{t(lang, 'traceEntry')}</div>
          {#if d.event}
            <div class="row" style="gap:6px;flex-wrap:wrap">
              <span class="chip">{d.event.Source}</span>
              <span class="chip">{d.event.Type}</span>
              <span class="chip">{sevLabel(lang, d.event.Severity)}</span>
              {#if d.event.SourceRef}<span class="mono" style="font-size:11px">{d.event.SourceRef}</span>{/if}
              <span class="muted mono" style="font-size:11px">{d.event.ID}</span>
            </div>
          {:else}
            <p class="muted" style="font-size:12px">{t(lang, 'traceEmpty')}</p>
          {/if}
        </section>
        <section>
          <div class="lbl">{t(lang, 'traceGates')}</div>
          {#if out}
            <div class="row" style="gap:6px;flex-wrap:wrap">
              <span class="chip {out.outcome === 'dropped' ? '' : 'accent'}" style={out.outcome === 'dropped' ? 'border-color:var(--warn)' : ''}>
                {outcomeLabel(lang, out.outcome)}{#if out.gate} · {gateLabel(lang, out.gate)}{/if}
              </span>
              {#if out.reason}<span class="muted" style="font-size:12px">{out.reason}</span>{/if}
            </div>
          {:else}
            <p class="muted" style="font-size:12px">—</p>
          {/if}
        </section>
        <section>
          <div class="lbl">{t(lang, 'traceRule')}</div>
          {#if d.rule}
            <div class="row" style="gap:6px;flex-wrap:wrap">
              <span class="chip accent">#{d.rule.ID} · {d.rule.Name}</span>
              {#each d.rule.Channels ?? [] as ch}<span class="chip">{ch}</span>{/each}
              {#each d.rule.EscalateTo ?? [] as ch}<span class="chip" style="border-style:dashed">{ch} ↑</span>{/each}
            </div>
          {:else}
            <p class="muted" style="font-size:12px">—</p>
          {/if}
        </section>
        <section>
          <div class="lbl">{t(lang, 'traceNotify')}</div>
          <div class="row" style="gap:6px;flex-wrap:wrap">
            <span class="chip">{sevLabel(lang, pascal(d.notification, 'Severity'))}</span>
            <span>{pascal(d.notification, 'Title')}</span>
            {#if pascal(d.notification, 'Escalated')}<span class="chip accent">{t(lang, 'traceEscalation')}</span>{/if}
            {#if pascal(d.notification, 'AIStatus')}<span class="chip">{pascal(d.notification, 'AIStatus')}</span>{/if}
          </div>
        </section>
        <section>
          <div class="lbl">{t(lang, 'traceDeliveries')}</div>
          {#if (d.deliveries ?? []).length}
            {#each d.deliveries as dl (dl.ID)}
              <div class="row" style="gap:6px;font-size:12px">
                <span class="dot {delivClass(dl.Status)}"></span>
                <span class="mono">{dl.ChannelName}</span>
                <span class="chip">{deliveryLabel(lang, dl.Status)}</span>
                <span class="muted">×{dl.Attempt}</span>
                {#if dl.Error}<span class="muted" style="font-size:11px">{dl.Error}</span>{/if}
              </div>
            {/each}
          {:else}
            <p class="muted" style="font-size:12px">—</p>
          {/if}
        </section>
        {#if (d.recipients ?? []).length}
          <section>
            <div class="lbl">{t(lang, 'traceRecipients')}</div>
            {#each d.recipients as r (r.ID)}
              <div class="row" style="gap:6px;font-size:12px">
                <span class="chip">{r.SubscriptionName || ('#' + r.SubscriptionID)}</span>
                <span class="chip">{recipientLabel(lang, r.Outcome)}</span>
              </div>
            {/each}
          </section>
        {/if}
        {#if (d.escalations ?? []).length}
          <section>
            <div class="lbl">{t(lang, 'traceEscalation')}</div>
            {#each d.escalations as es (es.ID)}
              <div class="row" style="gap:6px;font-size:12px">
                <span class="chip">{t(lang, 'traceDedupKey')}: {es.DedupKey}</span>
                <span class="chip">{es.Fired ? t(lang, 'traceEscalation') : es.Cancelled ? t(lang, 'traceEscCancelled') : t(lang, 'traceEscPending')}</span>
                <span class="muted">{tf(lang, 'tracePlannedAt', { t: absTime(es.DueAt) })}</span>
              </div>
            {/each}
          </section>
        {/if}
        {#if d.trace_id}
          <section>
            <div class="lbl">{t(lang, 'traceIdLabel')}</div>
            <div class="row" style="gap:8px">
              <code class="mono" style="font-size:12px;word-break:break-all">{d.trace_id}</code>
              <button class="sm" onclick={() => copyTrace(d.trace_id)}><Icon name="copy" size={12} /></button>
            </div>
          </section>
        {/if}
      </div>
    {/if}
  </Modal>
{/if}
