import { describe, expect, it } from 'vitest';
import {
  scopedMatchFrom,
  parseTags,
  validateSilenceForm,
  SILENCE_SCOPED_DURATIONS,
} from './silenceForm.js';

describe('scopedMatchFrom', () => {
  it('prefills source+type from a PascalCase notification', () => {
    expect(scopedMatchFrom({ Source: 'mibee-nvr', SourceRef: 'cam-1', Type: 'health.lost' }))
      .toEqual({ source: 'mibee-nvr', type: 'health.lost', tags: {} });
  });
  it('accepts snake_case fields', () => {
    expect(scopedMatchFrom({ source: 'mibee-nvr', type: 'device_lost' }))
      .toEqual({ source: 'mibee-nvr', type: 'device_lost', tags: {} });
  });
  it('NO source_ref fallback: notifications carry no type, and source_ref is a device id — a fabricated type selector would match nothing', () => {
    expect(scopedMatchFrom({ Source: 'custom', SourceRef: 'cam-e2e' }))
      .toEqual({ source: 'custom', type: '', tags: {} });
  });
});

describe('parseTags', () => {
  it('parses k=v pairs, trims, drops empties', () => {
    expect(parseTags('zone=lab, rack = 3 ,, bad')).toEqual({ zone: 'lab', rack: '3' });
  });
  it('empty input → empty object', () => {
    expect(parseTags('')).toEqual({});
    expect(parseTags('   ')).toEqual({});
  });
  it('value may contain = (first split wins)', () => {
    expect(parseTags('expr=a=b')).toEqual({ expr: 'a=b' });
  });
});

describe('validateSilenceForm', () => {
  const ok = { source: 'mibee-nvr', type: '', tagsText: '', mode: 'abs', starts: 1000, ends: 2000, cron: '', comment: 'x' };
  it('accepts a valid absolute window', () => {
    expect(validateSilenceForm(ok)).toEqual([]);
  });
  it('requires at least one selector (source/type/tags)', () => {
    const errs = validateSilenceForm({ ...ok, source: '', type: '', tagsText: 'zone=lab' });
    expect(errs).toEqual([]);
    const errs2 = validateSilenceForm({ ...ok, source: '', type: '', tagsText: '' });
    expect(errs2).toContain('selector');
  });
  it('absolute window needs ends > starts', () => {
    expect(validateSilenceForm({ ...ok, ends: 1000 })).toContain('window');
  });
  it('daily window form validates HH:MM-HH:MM and ignores bounds', () => {
    expect(validateSilenceForm({ ...ok, mode: 'daily', cron: '23:00-06:00' })).toEqual([]);
    expect(validateSilenceForm({ ...ok, mode: 'daily', cron: '25:00-06:00' })).toContain('cron');
    expect(validateSilenceForm({ ...ok, mode: 'daily', cron: '9:00-10:00' })).toContain('cron');
  });
  it('daily mode does not require the absolute window', () => {
    const errs = validateSilenceForm({ ...ok, mode: 'daily', cron: '08:00-09:00', ends: 1000 });
    expect(errs).toEqual([]);
  });
});

describe('SILENCE_SCOPED_DURATIONS', () => {
  it('offers the shared quick durations', () => {
    expect(SILENCE_SCOPED_DURATIONS.map((d) => d.label)).toEqual(['1h', '6h', '24h']);
  });
});
