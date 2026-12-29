<script>
  import { onMount } from 'svelte';
  import { login, setupPassword, setupStatus } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import BellMark from '../components/BellMark.svelte';
  import Icon from '../components/Icon.svelte';

  // `onlogged(true)` = fresh install (password just created) — App opens
  // the setup wizard in that case; a normal login passes nothing.
  let { lang = 'zh-CN', onlogged } = $props();

  // Fresh install (no admin password hash yet) shows the setup form
  // instead of a login wall; a configured install shows plain login.
  let needsSetup = $state(false);
  let password = $state('');
  let confirm = $state('');
  let error = $state('');
  let busy = $state(false);
  let pwEl = $state(null);
  let showPw = $state(false);

  onMount(async () => {
    try {
      needsSetup = (await setupStatus()).needs_setup === true;
    } catch { /* endpoint unreachable: default to login */ }
    pwEl?.focus();
  });

  async function submit() {
    if (busy) return;
    if (needsSetup) {
      if (!password || password.length < 8) { error = t(lang, 'pwTooShort'); return; }
      if (password !== confirm) { error = t(lang, 'pwMismatch'); return; }
    } else if (!password) return;
    error = '';
    busy = true;
    try {
      if (needsSetup) await setupPassword(password);
      else await login(password);
      onlogged?.(needsSetup);
    } catch (e) {
      error = e.status === 401 ? t(lang, 'loginFailed') : (e.friendly || e.message);
    } finally {
      busy = false;
    }
  }
</script>

<div class="login-wrap">
  <form class="login-card" onsubmit={(e) => { e.preventDefault(); submit(); }}>
    <BellMark size={52} />
    <h1>{t(lang, 'appTitle')} · {t(lang, 'appSubtitle')}</h1>
    {#if needsSetup}
      <div class="sub">{t(lang, 'setupHint')}</div>
      <label class="sr" for="pw">{t(lang, 'password')}</label>
      <div class="pw-field">
        <input id="pw" type={showPw ? 'text' : 'password'} bind:value={password} bind:this={pwEl} placeholder={t(lang, 'newPassword')} autocomplete="new-password" />
        <button type="button" class="ghost icon" onclick={() => (showPw = !showPw)} aria-label={t(lang, showPw ? 'hidePassword' : 'showPassword')} aria-pressed={showPw}>
          <Icon name="eye" size={15} />
        </button>
      </div>
      <label class="sr" for="pw2">{t(lang, 'confirmPassword')}</label>
      <input id="pw2" type={showPw ? 'text' : 'password'} bind:value={confirm} placeholder={t(lang, 'confirmPassword')} autocomplete="new-password" />
    {:else}
      <div class="sub">{t(lang, 'loginHint')}</div>
      <label class="sr" for="pw">{t(lang, 'password')}</label>
      <div class="pw-field">
        <input id="pw" type={showPw ? 'text' : 'password'} bind:value={password} bind:this={pwEl} placeholder={t(lang, 'password')} autocomplete="current-password" />
        <button type="button" class="ghost icon" onclick={() => (showPw = !showPw)} aria-label={t(lang, showPw ? 'hidePassword' : 'showPassword')} aria-pressed={showPw}>
          <Icon name="eye" size={15} />
        </button>
      </div>
    {/if}
    <div class="err">{error}</div>
    <button class="primary" type="submit" disabled={busy || !password || (needsSetup && password !== confirm)} style="width:100%">
      {busy ? t(lang, 'loading') : t(lang, needsSetup ? 'setupSave' : 'login')}
    </button>
  </form>
</div>
