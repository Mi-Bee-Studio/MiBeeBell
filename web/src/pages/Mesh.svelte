<script>
  import { onDestroy } from 'svelte';
  import { api } from '../lib/api.js';
  import { t } from '../lib/i18n.js';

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

<div class="page-head">
  <div>
    <h1>🕸 {t(lang, 'navMesh')}</h1>
    <div class="sub">{#if status && status.enabled !== false}{t(lang, 'meshEnabledNote')}{/if}</div>
  </div>
</div>

{#if error}
  <p class="form-err">{error}</p>
{:else if status && status.enabled === false}
  <div class="card" style="padding:24px">
    <p class="muted" style="margin:0">🕸 {t(lang, 'meshDisabled')}</p>
  </div>
{:else if status}
  <div class="stats">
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
  <p class="muted" style="margin-top:16px;font-size:12.5px">{t(lang, 'meshClaimHint')}</p>
{/if}
