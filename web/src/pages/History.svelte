<script>
  import { onDestroy } from 'svelte';
  import { api, sevColor, sevIcon } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import { relTime, absTime, parseTs, fmtDuration } from '../lib/time.js';
  import { toast } from '../lib/toast.js';
  import { live } from '../lib/live.js';
  import SeverityBadge from '../components/SeverityBadge.svelte';
  import EmptyState from '../components/EmptyState.svelte';
  import Icon from '../components/Icon.svelte';
  import FlowGraph from '../components/FlowGraph.svelte';

  let { lang = 'zh-CN', oncreateRule } = $props();

  let notifications = $state([]);
  let silences = $state([]);
  let error = $state('');
  let limit = 50;
  let sevFilter = $state('');      // '' = all
  let unreadOnly = $state(false);
  let search = $state('');
  let expanded = $state(null);     // notification id
  let deliveries = $state([]);
  let freshIds = $state([]);
  let tested = new Set();          // feedback already sent (event ids)
  let pollTimer = null;
  let now = $state(Date.now());
  let liveOn = $state(false);

  const SEVS = ['info', 'warning', 'error', 'critical'];

  function pascal(n, k) { return n[k] ?? n[k.toLowerCase()]; }

  async function load() {
    try {
      const [n, s] = await Promise.all([api.notifications(`?limit=${limit}`), api.listSilences()]);
      notifications = n.notifications ?? [];
      silences = (s.silences ?? []).filter((x) => parseTs(pascal(x, 'EndsAt') ?? pascal(x, 'ends_at')) > Date.now());
      error = '';
    } catch (e) {
      error = e.message;
    }
  }

  // filtered list: severity seg + unread toggle + substring search
  let filtered = $derived(
    notifications.filter((n) => {
      if (sevFilter && pascal(n, 'Severity') !== sevFilter) return false;
      if (unreadOnly && pascal(n, 'ReadAt')) return false;
      if (search) {
        const q = search.toLowerCase();
        const hay = `${pascal(n, 'Title') ?? ''} ${pascal(n, 'Source') ?? ''} ${pascal(n, 'Body') ?? ''} ${pascal(n, 'SourceRef') ?? ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    })
  );

  let todayCount = $derived.by(() => {
    const d = new Date();
    const start = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    return notifications.filter((n) => parseTs(pascal(n, 'CreatedAt')) >= start).length;
  });
  let todayCritical = $derived.by(() => {
    const d = new Date();
    const start = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    return notifications.filter((n) => parseTs(pascal(n, 'CreatedAt')) >= start && pascal(n, 'Severity') === 'critical').length;
  });
  let unreadCount = $derived(filteredUnreadCount(notifications));
  function filteredUnreadCount(list) { return list.filter((n) => !pascal(n, 'ReadAt')).length; }

  async function toggle(n) {
    const id = pascal(n, 'ID');
    if (expanded === id) { expanded = null; return; }
    expanded = id;
    deliveries = [];
    api.deliveries(id).then((d) => { if (expanded === id) deliveries = d.deliveries ?? []; }).catch(() => {});
    if (!pascal(n, 'ReadAt')) markRead(n);
  }

  async function markRead(n) {
    try {
      await api.markRead(pascal(n, 'ID'));
      n.ReadAt = n.ReadAt ?? new Date().toISOString();
      live.emit({ kind: 'local-read', count: 1 });
      notifications = notifications;
    } catch { /* optimistic anyway */ }
  }

  async function markAllRead() {
    const targets = notifications.filter((n) => !pascal(n, 'ReadAt'));
    if (!targets.length) return;
    try {
      await Promise.all(targets.map((n) => api.markRead(pascal(n, 'ID'))));
      for (const n of targets) n.ReadAt = new Date().toISOString();
      notifications = notifications;
      live.emit({ kind: 'local-read', count: targets.length });
      toast.ok(t(lang, 'saved'));
    } catch (e) { toast.bad(e.message); }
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
      toast.bad(e.message);
    }
  }

  async function silence(kind, duration) {
    try {
      if (kind === 'all') await api.quickSilence('all', duration);
      else await api.quickSilence(kind, duration);
      toast.ok(t(lang, 'silenceCreated'));
      await load();
    } catch (e) { toast.bad(e.message); }
  }

  async function liftSilence(id) {
    try {
      await api.deleteSilence(id);
      toast.ok(t(lang, 'silenceDeleted'));
      await load();
    } catch (e) { toast.bad(e.message); }
  }

  function prettyBody(n) {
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
    if (ev.kind === "status") liveOn = ev.connected;
    if (ev.kind === 'notification' && ev.data) {
      const d = ev.data;
      if (!notifications.some((n) => pascal(n, 'ID') === (d.ID ?? d.id))) {
        notifications = [d, ...notifications];
        freshIds = [...freshIds, d.ID ?? d.id];
        setTimeout(() => { freshIds = freshIds.filter((x) => x !== (d.ID ?? d.id)); }, 1200);
        if (d.Severity === 'critical' || d.Severity === 'error') {
          toast.bad(d.Title ?? t(lang, 'appTitle'));
        }
      }
    }
    if (ev.kind === 'delivery' && expanded && ev.data?.notification_id === expanded) {
      api.deliveries(expanded).then((x) => (deliveries = x.deliveries ?? [])).catch(() => {});
    }
  });

  load();
  pollTimer = setInterval(() => { if (!live.connected) load(); }, 12000);
  const tickTimer = setInterval(() => (now = Date.now()), 30000); // refresh relative times
  onDestroy(() => { unsubLive(); clearInterval(pollTimer); clearInterval(tickTimer); });
</script>

<div class="page-head">
  <div>
    <h1><Icon name="bell" size={19} /> {t(lang, 'navHistory')}</h1>
    <div class="sub">
      {#if liveOn}<span class="chip accent"><Icon name="zap" size={12} /> {t(lang, 'liveOn')}</span>
      {:else}<span class="chip">{t(lang, live.lastEventId ? 'liveReconnecting' : 'liveOff')}</span>{/if}
    </div>
  </div>
  <div class="row">
    <button onclick={markAllRead} disabled={unreadCount === 0}>{t(lang, 'markAllRead')}</button>
    <div class="seg">
      {#each [['30m','silence30m'],['1h','silence1h'],['6h','silence6h'],['24h','silence24h']] as [d, k]}
        <button onclick={() => silence('all', d)}>{t(lang, k)}</button>
      {/each}
    </div>
  </div>
</div>

<div class="stats">
  <div class="stat accent"><span class="v">{todayCount}</span><span class="k">{t(lang, 'today')}</span></div>
  <div class="stat {unreadCount ? 'warn' : ''}"><span class="v">{unreadCount}</span><span class="k">{t(lang, 'unreadStat')}</span></div>
  <div class="stat {todayCritical ? 'bad' : ''}"><span class="v">{todayCritical}</span><span class="k">{t(lang, 'criticalStat')}</span></div>
  <div class="stat {silences.length ? 'ok' : ''}"><span class="v">{silences.length}</span><span class="k">{t(lang, 'activeSilences')}</span></div>
</div>

<FlowGraph {lang} notifications={notifications} />

{#if silences.length}
  <div class="row" style="margin-bottom:14px">
    {#each silences as s (s.ID ?? s.id)}
      <span class="chip accent" title="{absTime(pascal(s,'StartsAt') ?? pascal(s,'starts_at'))} → {absTime(pascal(s,'EndsAt') ?? pascal(s,'ends_at'))}">
        <Icon name="bellOff" size={13} /> {t(lang,'expiresAt')} {relTime(pascal(s, 'EndsAt') ?? pascal(s, 'ends_at'), lang)}
        <button class="ghost sm" onclick={() => liftSilence(s.ID ?? s.id)} aria-label="lift"><Icon name="x" size={12} /></button>
      </span>
    {/each}
  </div>
{/if}

<div class="toolbar">
  <div class="seg">
    <button class:on={!sevFilter} onclick={() => (sevFilter = '')}>{t(lang, 'all')}</button>
    {#each SEVS as sv}
      <button class:on={sevFilter === sv} onclick={() => (sevFilter = sv)}>{sv}</button>
    {/each}
  </div>
  <label class="pk" style="cursor:pointer">
    <input type="checkbox" checked={unreadOnly} onchange={(e) => (unreadOnly = e.currentTarget.checked)} />
    <span>{t(lang, 'filterUnread')}</span>
  </label>
  <div class="grow search">
    <Icon name="search" size={15} class="sico" />
    <input placeholder={t(lang, 'searchPlaceholder')} bind:value={search} />
  </div>
</div>

{#if error}<p class="form-err">{error}</p>{/if}

{#if filtered.length === 0}
  <EmptyState
    art="bell"
    title={t(lang, notifications.length ? 'emptyNotifFiltered' : 'emptyNotifTitle')}
    desc={notifications.length ? '' : t(lang, 'emptyNotifDesc')}
  />
{:else}
  <div class="notif-list">
    {#each filtered as n (pascal(n, 'ID'))}
      <div
        class="notif {expanded === pascal(n, 'ID') ? 'open' : ''} {freshIds.includes(pascal(n, 'ID')) ? 'fresh' : ''}"
        class:unread={!pascal(n, 'ReadAt')}
        style="--sev:{sevColor(pascal(n, 'Severity'))}"
        role="button"
        tabindex="0"
        onclick={() => toggle(n)}
        onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && toggle(n)}
      >
        <div class="sev-ico" style="background:color-mix(in srgb, {sevColor(pascal(n, 'Severity'))} 16%, transparent);color:{sevColor(pascal(n, 'Severity'))}"><Icon name={sevIcon(pascal(n, 'Severity'))} size={17} /></div>
        <div class="main">
          <div class="t1">
            <span class="title">{pascal(n, 'Title')}</span>
            <SeverityBadge sev={pascal(n, 'Severity')} />
            {#if pascal(n, 'Escalated')}<span class="badge esc"><Icon name="chevronsUp" size={11} /> {t(lang, 'escalated')}</span>{/if}
            {#if pascal(n, 'AIStatus')}<span class="badge ai-degraded" title={pascal(n, 'AIStatus')}><Icon name="bot" size={11} /> {t(lang, 'aiDegraded')}</span>{/if}
          </div>
          <div class="t2">
            {#if pascal(n, 'Source')}<span class="chip">{pascal(n, 'Source')}</span>{/if}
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
              {#if prettyBody(n)}<pre class="snippet">{prettyBody(n)}</pre>{/if}

              <div class="muted" style="font-size:12px;margin:8px 0 4px">{t(lang, 'deliveries')}</div>
              {#if deliveries.length}
                <div class="deliv">
                  {#each deliveries as d (d.ID ?? d.id)}
                    <div class="row">
                      <span class="dot {delivClass(d.Status ?? d.status)}"></span>
                      <span class="chn">{d.ChannelName ?? d.channel_name}</span>
                      <span class="meta">
                        {(d.Status ?? d.status).startsWith('skipped') ? (d.Status ?? d.status).slice(8) : t(lang, (d.Status ?? d.status) === 'sent' ? 'sent' : 'failed')}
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
    <div class="loadmore">
      <button onclick={async () => { limit += 50; await load(); }}>{t(lang, 'loadMore')}</button>
    </div>
  {/if}
{/if}
