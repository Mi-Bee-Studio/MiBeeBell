<script module>
  // Module-level stack of open modals: Esc and the focus trap act on
  // the topmost only, so a nested ConfirmDialog doesn't also close the
  // edit dialog underneath it (M4 fix).
  const stack = [];
</script>

<script>
  // Centered modal with overlay-click / Esc close — but a *dirty* modal
  // (dirty() === true) intercepts any close request with an inline
  // discard prompt instead of silently throwing the form away.
  // Focus is moved into the dialog on open, Tab cycles inside it, and
  // focus returns to the opener on close.
  import Icon from './Icon.svelte';
  import { t } from '../lib/i18n.js';
  import { nextFocus } from '../lib/focusTrap.js';

  let { title = '', onclose, children, footer, dirty = null, lang = 'zh-CN', wide = false } = $props();

  let el = $state(null);
  let confirming = $state(false);
  const self = {};
  let prevFocus = null;

  function requestClose() {
    if (dirty && dirty()) { confirming = true; return; }
    confirming = false;
    onclose?.();
  }

  function focusables() {
    if (!el) return [];
    return [...el.querySelectorAll('a[href], button, input, select, textarea, [tabindex]')]
      .filter((n) => !n.disabled && n.offsetParent !== null);
  }

  function onKey(e) {
    if (stack[stack.length - 1] !== self) return;
    if (e.key === 'Escape') {
      // Esc while the discard prompt is open = keep editing (safe path).
      if (confirming) { confirming = false; return; }
      e.preventDefault();
      requestClose();
    } else if (e.key === 'Tab') {
      const list = focusables();
      const activeIndex = list.indexOf(document.activeElement);
      const next = nextFocus(list.length, activeIndex, e.shiftKey);
      if (next >= 0 && list[next] !== document.activeElement) {
        e.preventDefault();
        list[next].focus();
      }
    }
  }

  $effect(() => {
    stack.push(self);
    prevFocus = document.activeElement;
    document.addEventListener('keydown', onKey);
    const raf = requestAnimationFrame(() => focusables()[0]?.focus());
    return () => {
      stack.splice(stack.indexOf(self), 1);
      document.removeEventListener('keydown', onKey);
      cancelAnimationFrame(raf);
      if (prevFocus?.isConnected) prevFocus.focus?.();
    };
  });
</script>

<div class="overlay" role="presentation" onclick={(e) => e.target === e.currentTarget && requestClose()}>
  <div class="modal" class:wide role="dialog" aria-modal="true" aria-label={title} bind:this={el}>
    <div class="m-head">
      {title}
      <button class="ghost icon x" onclick={requestClose} aria-label={t(lang, 'close')}><Icon name="x" size={15} /></button>
    </div>
    <div class="m-body">
      {@render children?.()}
    </div>
    {#if confirming}
      <div class="discard-bar" role="alert">
        <Icon name="alert" size={15} />
        <span class="tx">{t(lang, 'discardWarn')}</span>
        <button class="sm" onclick={() => (confirming = false)}>{t(lang, 'keepEditing')}</button>
        <button class="sm danger" onclick={() => { confirming = false; onclose?.(); }}>{t(lang, 'discard')}</button>
      </div>
    {/if}
    {#if footer}
      <div class="m-foot">{@render footer?.(requestClose)}</div>
    {/if}
  </div>
</div>
