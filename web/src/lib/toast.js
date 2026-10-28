// Toast store: a tiny hand-rolled observable (no svelte/store import so
// the module stays loadable in plain-node vitest without svelte).
let seq = 0;
let subs = [];

// toasts is the current list; push() notifies subscribers.
export const toasts = {
  list: [],
  push(kind, text, ttlMs = 3800) {
    const id = ++seq;
    toasts.list = [...toasts.list, { id, kind, text, out: false }];
    toasts.notify();
    if (ttlMs > 0) {
      setTimeout(() => toasts.dismiss(id), ttlMs);
    }
    return id;
  },
  dismiss(id) {
    const t = toasts.list.find((x) => x.id === id);
    if (!t || t.out) return;
    t.out = true;
    toasts.notify();
    setTimeout(() => {
      toasts.list = toasts.list.filter((x) => x.id !== id);
      toasts.notify();
    }, 260);
  },
  subscribe(fn) {
    subs = [...subs, fn];
    fn(toasts.list);
    return () => { subs = subs.filter((f) => f !== fn); };
  },
  notify() { for (const fn of subs) fn(toasts.list); },
};

export const toast = {
  ok: (text) => toasts.push('ok', text),
  bad: (text) => toasts.push('bad', text, 6000),
  info: (text) => toasts.push('info', text),
};
