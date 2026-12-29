// Pure helpers that turn this instance's real events/tokens into concrete,
// clickable field suggestions and plain-language explanations of selectors.
// No DOM, no fetching — pages load /events + /ingest-tokens and pass the rows.

const pick = (o, k) => {
  if (!o) return undefined;
  if (o[k] !== undefined) return o[k];
  const lower = k.charAt(0).toLowerCase() + k.slice(1);
  if (o[lower] !== undefined) return o[lower];
  const snake = k.replace(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase();
  return o[snake];
};

function bump(map, key, weight = 1) {
  const k = String(key ?? '').trim();
  if (!k) return;
  map.set(k, (map.get(k) ?? 0) + weight);
}

function top(map, limit = 8) {
  return [...map.entries()]
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .slice(0, limit)
    .map(([k]) => k);
}

function parsedTags(raw) {
  let obj = raw;
  if (typeof raw === 'string') {
    try { obj = JSON.parse(raw); } catch { return {}; }
  }
  return obj && typeof obj === 'object' && !Array.isArray(obj) ? obj : {};
}

export function parseTagsText(text) {
  return String(text ?? '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
    .map((s) => {
      const i = s.indexOf('=');
      return i < 0 ? [s, ''] : [s.slice(0, i).trim(), s.slice(i + 1).trim()];
    })
    .filter(([k]) => k);
}

// matchHints returns real values seen on THIS instance so a blank rule or
// subscription form can show clickable examples instead of generic guesses.
// Configured ingest sources are weighted first (they represent live entries),
// then observed events, then rule selectors.
// Expression examples are generated from the same real instance values as
// the field chips — no hardcoded source/type/tag literals anywhere in the UI.
function exprExamplesFrom(types, tags, sources) {
  const out = [];
  const [k, v] = String(tags[0] ?? '').split('=');
  if (k && v !== undefined) out.push(`${k} = "${v}" and severity >= warning`);
  if (types[0]) out.push(`type = "${types[0]}"`);
  if (sources[0]) out.push(`source = "${sources[0]}" and severity >= error`);
  return out.slice(0, 3);
}

export function matchHints({ events = [], tokens = [], rules = [] } = {}) {
  const sources = new Map();
  const types = new Map();
  const tags = new Map();

  for (const tk of tokens ?? []) {
    bump(sources, pick(tk, 'DefaultSource') || 'custom', 1000);
  }
  for (const ev of events ?? []) {
    bump(sources, pick(ev, 'Source'));
    bump(types, pick(ev, 'Type'));
    for (const [k, v] of Object.entries(parsedTags(pick(ev, 'Tags') ?? pick(ev, 'TagsJSON')))) {
      if (v !== '' && v != null) bump(tags, `${k}=${v}`);
    }
  }
  for (const r of rules ?? []) {
    const m = pick(r, 'Match') ?? {};
    bump(sources, pick(m, 'source'));
    bump(types, pick(m, 'type'));
  }
  const s = top(sources);
  const t = top(types);
  const g = top(tags);
  return { sources: s, types: t, tags: g, exprExamples: exprExamplesFrom(t, g, s) };
}
// selectorSentence spells out AND semantics in one readable line.
export function selectorSentence(match = {}, tagsText = '', lang = 'zh-CN') {
  const zh = lang !== 'en-US';
  const parts = [];
  if (match?.source) parts.push(zh ? `来源 = ${match.source}` : `Source = ${match.source}`);
  if (match?.type) parts.push(zh ? `类型 = ${match.type}` : `Type = ${match.type}`);
  if (match?.severity_gte) parts.push(zh ? `级别 ≥ ${match.severity_gte}` : `Severity ≥ ${match.severity_gte}`);
  for (const [k, v] of parseTagsText(tagsText)) {
    parts.push(zh ? `标签 ${k}=${v}` : `Tag ${k}=${v}`);
  }
  if (match?.expr) parts.push(zh ? `表达式 ${match.expr}` : `Expression ${match.expr}`);
  if (!parts.length) return zh ? '未填写任何条件 = 匹配全部事件' : 'No conditions = matches every event';
  return parts.join(zh ? ' 且 ' : ' and ');
}