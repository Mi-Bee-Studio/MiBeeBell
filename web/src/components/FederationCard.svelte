<script>
  // Federation M1 site overview (aggregator side, P2 design §2.3): one row
  // per configured member station — push bookkeeping (did the last silence
  // distribution land?) and forwarding liveness (last event / 24h count by
  // the bell-<site> source convention; a dead-man signal is the existing
  // heartbeat.timeout event on that source). Hidden entirely when this
  // station aggregates nobody.
  import { onDestroy } from 'svelte';
  import { api } from '../lib/api.js';
  import { t, tf } from '../lib/i18n.js';
  import { relTime } from '../lib/time.js';
  import { live } from '../lib/live.js';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', onfiltersource = null } = $props();

  let sites = $state(null);
  let dead = false;
  async function load() {
    try {
      const r = await api.federationSites();
      sites = r.sites ?? [];
      dead = false;
    } catch { dead = true; }
  }
  load();
  const timer = setInterval(load, 60_000);
  // SSE-driven refresh (#132): federation push results + config changes
  // refresh the site rows immediately instead of waiting for the 60s poll.
  const offLive = live.subscribe((ev) => {
    if (ev.kind === 'federation' || ev.kind === 'config' || (ev.kind === 'status' && ev.connected)) load();
  });
  onDestroy(() => { clearInterval(timer); offLive(); });

  function pushClass(s) {
    const p = s.push;
    if (!p || !p.has_push) return 'unknown';
    return p.last_ok ? 'ok' : 'bad';
  }
</script>

{#if sites && sites.length}
  <section class="card fed-card">
    <header class="flow-head">
      <span class="ttl"><Icon name="cluster" size={17} /> {t(lang, 'fedTitle')}</span>
      <span class="sub muted">{t(lang, 'fedSub')}</span>
    </header>
    <div class="fed-rows">
      {#each sites as s (s.name)}
        {@const p = s.push}
        <button class="fed-row" onclick={() => onfiltersource?.(`bell-${s.name}`)}
          title={t(lang, 'fedFilterHint')}>
          <span class="hdot {pushClass(s)}"></span>
          <span class="nm">{s.name}</span>
          <span class="meta muted">
            {#if p && p.has_push}
              {p.last_ok ? t(lang, 'fedPushOk') : t(lang, 'fedPushBad')}
              {#if !p.last_ok && p.error} · {p.error}{/if}
              · {relTime(new Date(p.last_at), lang)}
            {:else}
              {t(lang, 'fedPushNever')}
            {/if}
          </span>
          <span class="spacer"></span>
          {#if s.events_24h > 0 || s.last_event_at}
            <span class="meta muted">
              {tf(lang, 'fedEvents', { n: s.events_24h ?? 0 })}
              {#if s.last_event_at} · {relTime(new Date(s.last_event_at), lang)}{/if}
            </span>
          {:else}
            <span class="meta muted warn-text">{t(lang, 'fedNoEvents')}</span>
          {/if}
        </button>
      {/each}
    </div>
  </section>
{/if}

<style>
  .fed-card { margin-bottom: var(--sp-3); }
  .fed-rows { display: flex; flex-direction: column; gap: 4px; padding: 4px 0; }
  .fed-row {
    display: flex; align-items: center; gap: 10px; width: 100%;
    padding: 7px 10px; background: transparent; border: none; border-radius: var(--radius-sm);
    color: var(--text); text-align: left; cursor: pointer; font: inherit; font-size: 12.5px;
  }
  .fed-row:hover { background: var(--bg-raised); }
  .fed-row .nm { font-weight: 600; min-width: 64px; }
  .fed-row .meta { font-size: 11.5px; }
  .spacer { flex: 1; }
  .warn-text { color: var(--warn); }
  .hdot { width: 8px; height: 8px; border-radius: 50%; flex: none; }
  .hdot.ok { background: var(--ok); box-shadow: 0 0 6px rgba(63, 182, 139, 0.6); }
  .hdot.bad { background: var(--bad); box-shadow: 0 0 6px rgba(229, 101, 111, 0.6); }
  .hdot.unknown { background: var(--muted); }
</style>
