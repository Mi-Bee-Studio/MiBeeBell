// nextFocus: Tab / Shift+Tab cycle decision for the modal focus trap.
// items: ordered count (or list) of focusable elements in the dialog;
// active: index of the currently focused element, -1 = focus is
// outside (or nowhere) → Tab enters at first, Shift+Tab at last.
// Returns the index to focus, or -1 when there is nothing focusable.
export function nextFocus(items, active, shift) {
  const n = Array.isArray(items) ? items.length : items;
  if (n <= 0) return -1;
  if (active < 0 || active >= n) return shift ? n - 1 : 0;
  if (shift) return active === 0 ? n - 1 : active - 1;
  return active === n - 1 ? 0 : active + 1;
}
