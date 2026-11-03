import { describe, it, expect } from 'vitest';
import { sortedStringify, ruleSnapshot, channelSnapshot } from './editSnap.js';

describe('sortedStringify', () => {
  it('is key-order insensitive (deep)', () => {
    expect(sortedStringify({ b: 1, a: { d: 2, c: [1, { y: 1, x: 2 }] } }))
      .toBe(sortedStringify({ a: { c: [1, { x: 2, y: 1 }], d: 2 }, b: 1 }));
  });
  it('distinguishes different values', () => {
    expect(sortedStringify({ a: 1 })).not.toBe(sortedStringify({ a: 2 }));
  });
});

describe('ruleSnapshot', () => {
  const blank = () => ({
    Name: '', Match: { source: '', type: '', severity_gte: '' },
    Channels: [], CooldownSeconds: 300, DedupSeconds: 60,
    EscalateAfterSeconds: 0, EscalateTo: [],
    PersistFilter: 0, NotifyResolved: false, Enabled: true, Priority: 100,
  });

  it('is stable right after open (no false dirty)', () => {
    const r = blank();
    expect(ruleSnapshot(r)).toBe(ruleSnapshot(r));
  });
  it('survives deep key reordering (clone via JSON round-trip)', () => {
    const r = blank();
    expect(ruleSnapshot(r)).toBe(ruleSnapshot(JSON.parse(JSON.stringify(r))));
  });
  it('detects a name edit', () => {
    const r = blank();
    const before = ruleSnapshot(r);
    r.Name = 'night-duty';
    expect(ruleSnapshot(r)).not.toBe(before);
  });
  it('detects a nested Match edit and a Priority edit', () => {
    const r = blank();
    const before = ruleSnapshot(r);
    r.Match.source = 'mibee-nvr';
    const mid = ruleSnapshot(r);
    expect(mid).not.toBe(before);
    r.Priority = 50;
    expect(ruleSnapshot(r)).not.toBe(mid);
  });
  it('edit → no change → same snapshot (deep clone of an existing rule)', () => {
    const existing = { ID: 7, Name: 'x', Match: { source: 'a', type: 'b', severity_gte: 'warning' }, Channels: ['wecom'], Priority: 10 };
    expect(ruleSnapshot(existing)).toBe(ruleSnapshot(JSON.parse(JSON.stringify(existing))));
  });
});

describe('channelSnapshot', () => {
  const formEdit = () => ({
    ID: 3, Name: 'wecom-ops', Type: 'wecom', Enabled: true,
    fields: { webhook: 'https://x', secret: '***' },
    extraKeys: ['retry'],
    jsonMode: false,
    configText: '{"webhook":"https://x","secret":"***","retry":3}',
  });

  // mirror of syncJsonFromFields: fields → cfg (drop ''), keep extras
  function toFormCfg(c) {
    const cfg = { ...c.fields };
    for (const [k, v] of Object.entries(cfg)) if (v === '') delete cfg[k];
    const orig = JSON.parse(c.configText);
    for (const k of c.extraKeys ?? []) if (k in orig) cfg[k] = orig[k];
    return cfg;
  }

  it('is stable right after open', () => {
    const c = formEdit();
    expect(channelSnapshot(c)).toBe(channelSnapshot(c));
  });
  it('a plain field edit is detected', () => {
    const c = formEdit();
    const before = channelSnapshot(c);
    c.fields.webhook = 'https://y';
    expect(channelSnapshot(c)).not.toBe(before);
  });
  it('toggling form → json (synced) is NOT dirty', () => {
    const c = formEdit();
    const before = channelSnapshot(c);
    // what the toggle does: sync fields into configText, flip mode
    c.configText = JSON.stringify(toFormCfg(c));
    c.jsonMode = true;
    expect(channelSnapshot(c)).toBe(before);
  });
  it('editing in json mode is detected', () => {
    const c = formEdit();
    c.jsonMode = true;
    const before = channelSnapshot(c);
    c.configText = '{"webhook":"https://z"}';
    expect(channelSnapshot(c)).not.toBe(before);
  });
  it('enabling/disabling and rename are detected', () => {
    const c = formEdit();
    const before = channelSnapshot(c);
    c.Enabled = false;
    expect(channelSnapshot(c)).not.toBe(before);
    c.Enabled = true;
    c.Name = 'renamed';
    expect(channelSnapshot(c)).not.toBe(before);
  });
  it('jsonMode flag itself never leaks into the snapshot', () => {
    const c = formEdit();
    const a = channelSnapshot(c);
    c.jsonMode = !c.jsonMode;
    // mode flip alone (without sync) still compares the same *content* basis:
    // form uses fields-derived cfg; json uses configText parsed — here they
    // describe the same config, so equal.
    expect(channelSnapshot(c)).toBe(a);
  });
  it('invalid json in json mode yields a sentinel that differs from valid', () => {
    const c = formEdit();
    const valid = channelSnapshot(c);
    c.jsonMode = true;
    c.configText = '{oops';
    expect(channelSnapshot(c)).not.toBe(valid);
  });
});
