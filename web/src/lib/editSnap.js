// Edit snapshots — the "did the user actually change anything?" core
// behind Modal's discard guard (P0: Esc/overlay-click used to throw
// away form input without warning). Pure and unit-tested; components
// only compare strings.

// sortedStringify: deep key-order-insensitive serialization, so a
// JSON round-trip / field reordering never fakes a dirty state.
export function sortedStringify(v) {
  if (Array.isArray(v)) return `[${v.map(sortedStringify).join(',')}]`;
  if (v && typeof v === 'object') {
    const keys = Object.keys(v).sort();
    return `{${keys.map((k) => `${JSON.stringify(k)}:${sortedStringify(v[k])}`).join(',')}}`;
  }
  return JSON.stringify(v ?? null);
}

// ruleSnapshot: whole rule, deep-order-insensitive.
export function ruleSnapshot(rule) {
  return sortedStringify(rule);
}

// channelSnapshot: identity (Name/Type/Enabled) + the *effective*
// config, independent of form/json view mode — toggling the view must
// never look dirty, but any content edit must.
export function channelSnapshot(ch) {
  const id = sortedStringify({ Name: ch.Name, Type: ch.Type, Enabled: ch.Enabled });
  return `${id}|${sortedStringify(effectiveConfig(ch))}`;
}

// effectiveConfig: what would be persisted if we saved right now.
// json view → parsed configText; form view → fields (drop '') merged
// with preserved extra keys. Invalid json → sentinel (dirty-able).
export function effectiveConfig(ch) {
  if (ch.jsonMode) {
    try {
      const parsed = JSON.parse(ch.configText);
      return parsed && typeof parsed === 'object' ? parsed : { __invalid: String(parsed) };
    } catch {
      return { __invalid: true };
    }
  }
  const cfg = {};
  for (const [k, v] of Object.entries(ch.fields ?? {})) if (v !== '') cfg[k] = v;
  let orig = {};
  try { orig = JSON.parse(ch.configText); } catch { orig = {}; }
  for (const k of ch.extraKeys ?? []) if (k in orig) cfg[k] = orig[k];
  return cfg;
}
