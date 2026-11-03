<script>
  import { onMount } from 'svelte';
  import { login } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import BellMark from '../components/BellMark.svelte';

  let { lang = 'zh-CN', onlogged } = $props();

  let password = $state('');
  let error = $state('');
  let busy = $state(false);
  let pwEl = $state(null);

  // focus the password field on render (a11y: no `autofocus` attribute)
  onMount(() => pwEl?.focus());

  async function submit() {
    if (!password || busy) return;
    error = '';
    busy = true;
    try {
      await login(password);
      onlogged?.();
    } catch (e) {
      error = e.status === 401 ? t(lang, 'loginFailed') : e.message;
    } finally {
      busy = false;
    }
  }
</script>

<div class="login-wrap">
  <form class="login-card" onsubmit={(e) => { e.preventDefault(); submit(); }}>
    <BellMark size={52} />
    <h1>{t(lang, 'appTitle')} · {t(lang, 'appSubtitle')}</h1>
    <div class="sub">{t(lang, 'loginHint')}</div>
    <label class="sr" for="pw">{t(lang, 'password')}</label>
    <input id="pw" type="password" bind:value={password} bind:this={pwEl} placeholder={t(lang, 'password')} />
    <div class="err">{error}</div>
    <button class="primary" type="submit" disabled={busy || !password} style="width:100%">
      {busy ? t(lang, 'loading') : t(lang, 'login')}
    </button>
  </form>
</div>
