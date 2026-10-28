// Time formatting helpers (pure, vitest-covered).

// relTime renders a compact relative age like "刚刚" / "3 分钟前" / "2 天前".
// ts may be a Date, a parseable string, or epoch milliseconds.
export function relTime(ts, lang = 'zh-CN') {
  const zh = lang !== 'en-US';
  if (!ts) return '';
  let ms = typeof ts === 'number' ? ts : Date.parse(String(ts));
  if (Number.isNaN(ms)) return '';
  const diff = Date.now() - ms;
  if (diff < 0) return absTime(ts);
  const s = Math.floor(diff / 1000);
  if (s < 10) return zh ? '刚刚' : 'just now';
  if (s < 60) return zh ? `${s} 秒前` : `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return zh ? `${m} 分钟前` : `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return zh ? `${h} 小时前` : `${h}h ago`;
  const d = Math.floor(h / 24);
  if (d < 7) return zh ? `${d} 天前` : `${d}d ago`;
  return absTime(ts);
}

// absTime renders the full local timestamp (tooltip / detail views).
export function absTime(ts) {
  if (!ts) return '';
  let ms = typeof ts === 'number' ? ts : Date.parse(String(ts));
  if (Number.isNaN(ms)) return '';
  const d = new Date(ms);
  const sameYear = d.getFullYear() === new Date().getFullYear();
  const two = (n) => String(n).padStart(2, '0');
  const base = `${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`;
  return sameYear ? base : `${d.getFullYear()}-${base}`;
}

// parseTs coerces API timestamps (ISO string or epoch ms) to epoch ms,
// 0 when unparseable.
export function parseTs(ts) {
  if (!ts) return 0;
  const ms = typeof ts === 'number' ? ts : Date.parse(String(ts));
  return Number.isNaN(ms) ? 0 : ms;
}

// fmtDuration renders "90m" style Go durations for silence windows.
export function fmtDuration(go, lang = 'zh-CN') {
  if (!go) return '';
  const zh = lang !== 'en-US';
  const h = /(\d+(?:\.\d+)?)h/.exec(go);
  const m = /(\d+(?:\.\d+)?)m/.exec(go);
  const s = /(\d+(?:\.\d+)?)s/.exec(go);
  const parts = [];
  if (h) parts.push(zh ? `${Number(h[1])} 小时` : `${Number(h[1])}h`);
  if (m) parts.push(zh ? `${Number(m[1])} 分钟` : `${Number(m[1])}m`);
  if (!parts.length && s) parts.push(zh ? `${Number(s[1])} 秒` : `${Number(s[1])}s`);
  return parts.join(' ');
}
