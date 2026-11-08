// Rule-editor logic (pure, Vitest-covered): selector normalization,
// reserved-tag hiding, expression-error localization and the hit-preview
// summary for POST /rules/preview. Rules and silences share the selector
// shape, so the silence form reuses these too.

// parseTags reads the "k=v, k2=v2" input into the match tag map.
// Values may contain '=' (first split wins); empty fragments are dropped.
export function parseTags(text) {
  const out = {};
  for (const part of String(text ?? '').split(',')) {
    const frag = part.trim();
    if (!frag || !frag.includes('=')) continue;
    const i = frag.indexOf('=');
    const k = frag.slice(0, i).trim();
    const v = frag.slice(i + 1).trim();
    if (k) out[k] = v;
  }
  return out;
}

// isReservedTag: keys the server writes for compatibility, never shown or
// edited. Selectors with an expression carry "__bell_expr__" so builds that
// predate expressions fail closed instead of matching everything.
export function isReservedTag(k) {
  return String(k).startsWith('__bell_');
}

export function visibleTags(tags) {
  const out = {};
  for (const [k, v] of Object.entries(tags ?? {})) {
    if (!isReservedTag(k)) out[k] = v;
  }
  return out;
}

// formatTags renders a tag map back into the "k=v, k2=v2" input form.
export function formatTags(tags) {
  return Object.entries(visibleTags(tags)).map(([k, v]) => `${k}=${v}`).join(', ');
}

// normalizeSelector trims; a lone "*" means "any". The old placeholder
// advertised "*" as "all", but the matcher compares literally — a rule
// saved with "*" never fired.
export function normalizeSelector(v) {
  const s = String(v ?? '').trim();
  return s === '*' ? '' : s;
}

// matchFromEditor builds the Match payload from the editor fields. The
// expression is sent verbatim so server error positions line up with the
// text the user sees.
export function matchFromEditor(f) {
  return {
    source: normalizeSelector(f?.source),
    type: normalizeSelector(f?.type),
    severity_gte: f?.severity_gte || '',
    tags: parseTags(f?.tagsText),
    expr: String(f?.expr ?? ''),
  };
}

const EXPR_ERR_KEYS = {
  unexpected_token: 'exprErrUnexpected',
  unterminated_string: 'exprErrUnterminated',
  expected_operator: 'exprErrExpectOp',
  expected_value: 'exprErrExpectValue',
  unclosed_paren: 'exprErrUnclosed',
  empty_list: 'exprErrEmptyList',
  unknown_severity: 'exprErrSeverity',
  bad_regex: 'exprErrRegex',
  bad_number: 'exprErrNumber',
  too_long: 'exprErrTooLong',
  too_deep: 'exprErrTooDeep',
};

// exprErrorView turns a bad_expr error body into what the editor renders:
// an i18n key, the offending detail, a 1-based column and the text around
// the caret. Positions are rune offsets (Go) — Array.from splits by code
// point, so CJK and emoji line up.
export function exprErrorView(body, text) {
  const chars = Array.from(String(text ?? ''));
  const pos = Math.max(0, Math.min(Number(body?.pos) || 0, chars.length));
  return {
    key: EXPR_ERR_KEYS[body?.expr_code] ?? 'exprErrGeneric',
    detail: String(body?.detail ?? ''),
    col: pos + 1,
    before: chars.slice(Math.max(0, pos - 24), pos).join(''),
    after: chars.slice(pos, pos + 24).join(''),
    text: String(text ?? ''), // the expression this error was computed for
  };
}

// exprBlocksSave reports whether a known expression error still applies to
// what is being edited: the save button stays disabled until the text
// changes (the server re-validates on save either way, so a not-yet-checked
// edit is never blocked).
export function exprBlocksSave(err, expr) {
  return !!err && err.text === String(expr ?? '');
}

// isExprError tells a selector validation failure (render inline, keep
// the form open) from transport/server failures (toast).
export function isExprError(err) {
  return err?.status === 400 && (err?.body?.code === 'bad_expr' || err?.body?.code === 'bad_match');
}

// previewView condenses a /rules/preview response for the panel. `dead`
// flags a selector that matched nothing recently (typo / wrong type);
// `allShadowed` a rule whose every hit is kept by higher-precedence rules.
export function previewView(res) {
  if (!res) return null;
  const n = (v) => Number(v) || 0;
  const view = {
    scanned: n(res.scanned),
    matched: n(res.matched),
    ranked: !!res.ranked,
    wins: n(res.wins),
    unrouted: n(res.unrouted),
    shadowed: n(res.shadowed),
    takenFrom: res.taken_from ?? [],
    shadowedBy: res.shadowed_by ?? [],
    since: n(res.since),
    samples: res.samples ?? [],
  };
  view.dead = view.scanned > 0 && view.matched === 0;
  view.allShadowed = view.ranked && view.matched > 0 && view.wins === 0;
  return view;
}

// EXPR_EXAMPLES feed the clickable hints under the expression box.
export const EXPR_EXAMPLES = [
  'zone = lab and severity >= warning',
  'zone in (lab, office)',
  'type =~ "health\\..*" and not camera_name = 前院',
  'disk_pct > 90',
];
