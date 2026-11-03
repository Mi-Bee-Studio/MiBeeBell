// Notification list filtering — pure functions extracted from
// History.svelte so the exact behaviour behind the severity segment,
// unread toggle, and search box is unit-testable.
// pascal reads a field that may arrive PascalCase (Go JSON) or
// snake_case (re-encoded proxies).
export function pascal(n, k) {
  return n[k] ?? n[k.toLowerCase()];
}

// filterNotifications({sev, unreadOnly, search}) → the visible list.
// search is case-insensitive substring over title/source/body/sourceref.
export function filterNotifications(list, { sev = '', unreadOnly = false, search = '' } = {}) {
  const q = search.trim().toLowerCase();
  return list.filter((n) => {
    if (sev && pascal(n, 'Severity') !== sev) return false;
    if (unreadOnly && pascal(n, 'ReadAt')) return false;
    if (q) {
      const hay = `${pascal(n, 'Title') ?? ''} ${pascal(n, 'Source') ?? ''} ${pascal(n, 'Body') ?? ''} ${pascal(n, 'SourceRef') ?? ''}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

// unreadCount: items with no ReadAt (null/undefined/empty = unread).
export function unreadCount(list) {
  return list.filter((n) => !pascal(n, 'ReadAt')).length;
}
