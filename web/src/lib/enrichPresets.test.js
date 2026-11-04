import { describe, it, expect } from 'vitest';
import { enrichPresets } from './enrichPresets.js';

describe('enrichPresets', () => {
  it('every preset is structurally complete', () => {
    expect(enrichPresets.length).toBeGreaterThan(0);
    for (const p of enrichPresets) {
      expect(p.id).toMatch(/^[a-z0-9-]+$/);
      expect(p.name).toBe(p.id);
      expect(['pre_route', 'post_route', 'pre_dispatch']).toContain(p.stage);
      expect(p.urlHint).toMatch(/^https?:\/\/</, 'URL hints are placeholders, never real hosts');
      expect(p.timeoutSeconds).toBeGreaterThan(0);
      expect(typeof p.docKey).toBe('string');
    }
  });

  it('carries no hardcoded hosts, IPs or credentials', () => {
    const blob = JSON.stringify(enrichPresets);
    expect(blob).not.toMatch(/\b\d{1,3}(\.\d{1,3}){3}\b/);
    expect(blob).not.toMatch(/localhost/i);
    expect(blob).not.toMatch(/(api[_-]?key|token)\s*[:=]\s*['"][A-Za-z0-9]{8,}/i);
  });

  it('includes the NVR vision bridge preset', () => {
    expect(enrichPresets.some((p) => p.id === 'nvr-vision')).toBe(true);
  });
});
