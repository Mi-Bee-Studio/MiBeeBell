// Route-leave guard registry for pages with unsaved edits (Settings, #119).
// Pure state, no DOM: App.svelte calls canLeave() before navigating and a
// page registers a predicate that returns true when leaving is allowed.
let guard = null;

export function setLeaveGuard(fn) {
  guard = typeof fn === 'function' ? fn : null;
  return () => { if (guard === fn) guard = null; };
}

export function canLeave() {
  return guard ? guard() !== false : true;
}
