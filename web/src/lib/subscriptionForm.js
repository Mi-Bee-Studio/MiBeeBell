// Per-person subscription editor logic (P2 subscription layer) — pure
// functions behind the Subscriptions page. A subscription is a selector
// (shared with rules and silences), a destination (an existing channel +
// that person's recipient fields, e.g. their own ntfy topic) and quiet
// hours. The backend validates everything again; this module shapes the
// UI's input and catches mistakes before a round-trip.

import { formatTags, matchFromEditor } from './ruleExpr.js';
import { schemaFor } from './channelSchema.js';

export const DEFAULT_QUIET = '23:00-07:00';

const DAILY_RE = /^\d{2}:\d{2}-\d{2}:\d{2}$/;

// validQuietHours: strict "HH:MM-HH:MM", hours 0-23, minutes 0-59.
export function validQuietHours(s) {
  const v = String(s ?? '').trim();
  if (!DAILY_RE.test(v)) return false;
  return v.split('-').every((hm) => {
    const [h, m] = hm.split(':').map(Number);
    return h <= 23 && m <= 59;
  });
}

// blankSubscription: a new subscriber — critical breaks through quiet
// hours, low severities wait for the summary, recoveries included
// (the owner-adopted defaults, docs/p2-design.md §5).
export function blankSubscription() {
  return {
    Name: '',
    Match: { source: '', type: '', severity_gte: '', expr: '' },
    TagsText: '',
    Channel: '',
    Overrides: {},
    QuietOn: false,
    QuietHours: DEFAULT_QUIET,
    CriticalBypass: true,
    QuietDigest: true,
    NotifyResolved: true,
    Enabled: true,
  };
}

// draftFrom turns a server row (PascalCase, masked credential overrides)
// into an editor draft. A masked value stays "***" — sending it back
// unchanged keeps the stored secret.
export function draftFrom(sub) {
  const s = sub ?? {};
  const match = { source: '', type: '', severity_gte: '', expr: '', ...(s.Match ?? {}) };
  const quiet = String(s.QuietHours ?? '').trim();
  return {
    ID: s.ID,
    Name: s.Name ?? '',
    Match: { source: match.source ?? '', type: match.type ?? '', severity_gte: match.severity_gte ?? '', expr: match.expr ?? '' },
    TagsText: formatTags(match.tags),
    Channel: s.Channel ?? '',
    Overrides: { ...(s.Overrides ?? {}) },
    QuietOn: quiet !== '',
    QuietHours: quiet || DEFAULT_QUIET,
    CriticalBypass: !!s.CriticalBypass,
    QuietDigest: !!s.QuietDigest,
    NotifyResolved: !!s.NotifyResolved,
    Enabled: s.Enabled !== false,
  };
}

// keys the API masks on read (mirrors maskOverrides / maskConfig): a "***"
// in these fields means "unchanged — keep the stored value".
const MASKED_KEYS = new Set(['key', 'token', 'secret', 'password', 'webhook', 'url']);

// recipientFieldsFor lists the per-person fields the chosen channel type
// accepts (server truth: recipient_keys from GET /subscriptions), labelled
// from the channel form schema.
export function recipientFieldsFor(type, recipientKeys) {
  const keys = recipientKeys?.[type] ?? [];
  const schema = schemaFor(type);
  return keys.map((key) => {
    const f = schema?.fields?.find((x) => x.key === key);
    return {
      key,
      // subLabel is the concise subscription-context name (the channel-form
      // label carries routing-vs-subscription semantics text that would be
      // noise here — this form IS the subscription side).
      label: f?.subLabel ?? f?.label ?? { zh: key, en: key },
      placeholder: f?.placeholder ?? '',
      secret: f?.type === 'secret',
      masked: MASKED_KEYS.has(key),
    };
  });
}

// bodyFrom builds the POST/PUT body: the selector via the shared editor
// helper, overrides narrowed to the channel type's recipient fields (a
// switched channel must not carry the old type's fields), quiet hours only
// when switched on.
export function bodyFrom(draft, channelType, recipientKeys) {
  const allowed = new Set(recipientKeys?.[channelType] ?? []);
  const overrides = {};
  for (const [k, v] of Object.entries(draft.Overrides ?? {})) {
    const val = String(v ?? '').trim();
    if (allowed.has(k) && val) overrides[k] = val;
  }
  return {
    Name: String(draft.Name ?? '').trim(),
    Match: matchFromEditor({ ...draft.Match, tagsText: draft.TagsText }),
    Channel: draft.Channel,
    Overrides: overrides,
    QuietHours: draft.QuietOn ? String(draft.QuietHours ?? '').trim() : '',
    CriticalBypass: !!draft.CriticalBypass,
    QuietDigest: !!draft.QuietDigest,
    NotifyResolved: !!draft.NotifyResolved,
    Enabled: !!draft.Enabled,
  };
}

// validateSubscriptionDraft returns error keys (empty = valid):
//   name    — a name is required
//   channel — a destination channel is required
//   quiet   — quiet hours on but not a valid daily window
export function validateSubscriptionDraft(d) {
  const errs = [];
  if (!String(d?.Name ?? '').trim()) errs.push('name');
  if (!String(d?.Channel ?? '').trim()) errs.push('channel');
  if (d?.QuietOn && !validQuietHours(d.QuietHours)) errs.push('quiet');
  return errs;
}

// destinationLabel: "ntfy-ops → topic=zhang" for the subscription card
// (masked credentials stay masked).
export function destinationLabel(sub) {
  const ov = Object.entries(sub?.Overrides ?? {}).filter(([, v]) => v);
  if (!ov.length) return sub?.Channel ?? '';
  return `${sub.Channel} → ${ov.map(([k, v]) => `${k}=${v}`).join(', ')}`;
}

// windowLabel renders a daily window with an en dash ("23:00–07:00").
export function windowLabel(w) {
  return String(w ?? '').trim().replace('-', '–');
}
