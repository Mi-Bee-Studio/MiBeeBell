import { describe, it, expect } from 'vitest';
import { icons, iconNames, iconPaths, hasIcon, severityIcon } from './icons.js';

describe('icons', () => {
  it('exposes a non-empty set with stable names', () => {
    expect(iconNames.length).toBeGreaterThan(30);
  });

  it('every icon has at least one path of well-formed-looking data', () => {
    for (const [name, paths] of Object.entries(icons)) {
      expect(paths.length, `${name} has paths`).toBeGreaterThan(0);
      for (const d of paths) {
        expect(typeof d, `${name} path is a string`).toBe('string');
        expect(/^[Mm][^A-Z]*[a-zA-Z]/.test(d) || /^M/.test(d), `${name}: "${d}" starts a path`).toBe(true);
        expect(d.endsWith('z') || /[0-9]/.test(d), `${name}: "${d}" carries coordinates`).toBe(true);
      }
    }
  });

  it('iconPaths returns [] for unknown names (no throw in templates)', () => {
    expect(iconPaths('nope')).toEqual([]);
    expect(hasIcon('nope')).toBe(false);
    expect(hasIcon('bell')).toBe(true);
  });

  it('severityIcon maps all severities to known icons', () => {
    for (const sev of ['info', 'warning', 'error', 'critical', 'bogus']) {
      expect(hasIcon(severityIcon(sev)), `${sev} → known icon`).toBe(true);
    }
  });

  it('nav and channel glyphs referenced by the UI exist', () => {
    for (const name of ['bell', 'route', 'antenna', 'sliders', 'cluster', 'flow', 'grid', 'cube', 'zap']) {
      expect(hasIcon(name), name).toBe(true);
    }
    for (const name of ['link', 'mail', 'message', 'phone', 'smartphone', 'send', 'globe', 'siren', 'megaphone', 'briefcase']) {
      expect(hasIcon(name), name).toBe(true);
    }
  });
});
