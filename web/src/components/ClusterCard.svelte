<script>
  // Cluster (mesh) status card — lives inside Settings since 2026-11
  // (it used to be its own top-level page). Polls /mesh while mounted.
  import { onDestroy } from 'svelte';
  import { api } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN' } = $props();

  let status = $state(null);
  let error = $state('');

  async function load() {
    try {
      status = await api.mesh();
      error = '';
    } catch (e) { error = e.message; }
  }
  load();
  const timer = setInterval(load, 5000);
  onDestroy(() => clearInterval(timer));
</script>

<div class="card" style="margin-bottom:14px" id="cluster">
  <div class="row" style="justify-content:space-between">
    <div>
      <strong><Icon name="cluster" size={15} /> {t(lang, 'clusterSection')}</strong>
      <p class="hint" style="margin:4px 0 0">{t(lang, 'clusterSectionDesc')}</p>
    </div>
    {#if status && status.enabled !== false}
      <span class="chip accent"><Icon name="zap" size={12} /> {t(lang, 'meshMembers')} {status.members?.length ?? 0}</span>
    {/if}
  </div>

  {#if error}
    <p class="form-err">{error}</p>
  {:else if status && status.enabled === false}
    <p class="muted" style="margin:12px 0 0">{t(lang, 'meshDisabled')}</p>
  {:else if status}
    <div class="stats" style="margin:12px 0 0">
      <div class="stat accent"><span class="v">{status.members?.length ?? 0}</span><span class="k">{t(lang, 'meshMembers')}</span></div>
      <div class="stat ok"><span class="v">{status.active_claims ?? 0}</span><span class="k">{t(lang, 'meshClaims')}</span></div>
      <div class="stat"><span class="v mono" style="font-size:15px;padding-top:4px">{status.node}</span><span class="k">{t(lang, 'meshNode')}</span></div>
    </div>
    <div class="mesh-grid">
      <div class="mesh-node self">
        <span class="nd"></span>
        <span class="nm">{status.node}</span>
        <span class="tag chip accent">{t(lang, 'meshSelf')}</span>
      </div>
      {#each (status.members ?? []).filter((m) => m !== status.node) as m (m)}
        <div class="mesh-node">
          <span class="nd"></span>
          <span class="nm">{m}</span>
          <span class="tag chip">{t(lang, 'meshNode')}</span>
        </div>
      {/each}
    </div>
    <p class="hint" style="margin-top:12px">{t(lang, 'meshClaimHint')}</p>
  {/if}
</div>
