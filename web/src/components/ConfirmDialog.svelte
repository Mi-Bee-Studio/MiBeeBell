<script>
  import Modal from './Modal.svelte';
  import { t } from '../lib/i18n.js';
  let { lang = 'zh-CN', title = '', desc = '', danger = true, onconfirm, oncancel } = $props();
</script>

<Modal {title} onclose={oncancel}>
      <p style="margin:8px 0 4px;color:var(--text-2)">{desc}</p>
      {#snippet footer()}
        <button onclick={oncancel}>{t(lang, 'cancel')}</button>
        <button class={danger ? 'danger' : 'primary'} onclick={onconfirm}>{t(lang, 'confirm')}</button>
      {/snippet}
</Modal>
