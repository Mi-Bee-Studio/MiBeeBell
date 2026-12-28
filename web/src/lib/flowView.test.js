import { describe, it, expect } from 'vitest';
import { nodeTipParts, isDragGesture } from './flowView.js';

const tierLabel = (x) => ({ sources: '入口', rules: '路由', channels: '渠道' }[x] ?? x);

describe('nodeTipParts', () => {
  it('normal node → label/count/type/health, no state', () => {
    expect(nodeTipParts({ label: 'wecom-ops', count: 12, kind: 'channel', health: 'ok', type: 'wecom' }, tierLabel))
      .toEqual({ label: 'wecom-ops', count: 12, state: null, type: 'wecom', health: 'ok', agg: false });
  });
  it('missing optional fields degrade safely', () => {
    expect(nodeTipParts({ label: 'x', count: 0 }, tierLabel))
      .toEqual({ label: 'x', count: 0, state: null, type: '', health: '', agg: false });
  });
  it('aggregate node → tier ×N label, agg flag on', () => {
    expect(nodeTipParts({ agg: 5, tier: 'rules', count: 30 }, tierLabel))
      .toEqual({ label: '路由 ×5', count: 30, state: null, type: '', health: '', agg: true });
  });
  it('ghost beats disabled for state (deleted rule/channel)', () => {
    expect(nodeTipParts({ label: '#9', count: 3, ghost: true, enabled: false }, tierLabel).state).toBe('ghost');
    expect(nodeTipParts({ label: 'x', count: 0, enabled: false }, tierLabel).state).toBe('disabled');
    expect(nodeTipParts({ label: 'x', count: 1, enabled: true }, tierLabel).state).toBeNull();
  });
  it('null node → null (callers skip the tip)', () => {
    expect(nodeTipParts(null, tierLabel)).toBeNull();
  });
  it('health passes through raw (renderers translate)', () => {
    expect(nodeTipParts({ label: 'a', count: 1, health: 'bad' }, tierLabel).health).toBe('bad');
    expect(nodeTipParts({ label: 'a', count: 1, health: '' }, tierLabel).health).toBe('');
  });
});

describe('isDragGesture', () => {
  it('distinguishes click from orbit drag', () => {
    expect(isDragGesture({ x: 0, y: 0 }, { x: 2, y: 2 })).toBe(false);
    expect(isDragGesture({ x: 0, y: 0 }, { x: 10, y: 0 })).toBe(true);
    expect(isDragGesture(null, { x: 1, y: 1 })).toBe(false);
  });
});
