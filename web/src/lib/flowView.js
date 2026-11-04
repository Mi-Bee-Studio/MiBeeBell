// Flow-view presentation helpers shared by the 2D SVG and 3D three.js
// renderers — the tooltip text and the click-vs-drag decision used to
// be hand-assembled twice with drifting semantics (order of ghost /
// type / health differed between views). Pure and unit-tested.

// nodeTipParts normalizes a layout node into the bits a tooltip shows.
//   state: 'ghost' | 'disabled' | null   (ghost wins — a deleted rule
//          still carrying traffic is the more important fact)
//   agg:   aggregate node → label is "<tier> ×<n>"
// Returns null for a missing node so callers can skip the tip.
export function nodeTipParts(n, tierLabel = (x) => x) {
  if (!n) return null;
  if (n.agg) {
    return {
      label: `${tierLabel(n.tier)} ×${n.agg}`, count: n.count ?? 0,
      state: null, type: '', health: '', agg: true,
    };
  }
  return {
    label: String(n.label ?? ''), count: n.count ?? 0,
    state: n.ghost ? 'ghost' : n.enabled === false ? 'disabled' : null,
    type: n.type ?? '', health: n.health ?? '', agg: false,
  };
}

// isDragGesture: pointer travel beyond `threshold` px means the user was
// orbiting the 3D camera, not clicking a node (a click must not fight
// the drag that follows it).
export function isDragGesture(from, to, threshold = 6) {
  if (!from || !to) return false;
  return Math.hypot(to.x - from.x, to.y - from.y) > threshold;
}
