// Pure SSE → rule-hit descriptor for the Rules page's live hit animation.
export function hitFromSSE(ev) {
  if (!ev || ev.kind !== 'notification' || !ev.data) return null;
  const d = ev.data;
  const ruleID = Number(d.RuleID ?? d.rule_id ?? 0);
  if (!ruleID) return null;
  return {
    ruleID,
    source: String(d.Source ?? d.source ?? ''),
    title: String(d.Title ?? d.title ?? ''),
  };
}