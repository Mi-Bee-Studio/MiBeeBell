import { describe, it, expect } from 'vitest';
import { matchHints, selectorSentence, parseTagsText } from './matchGuide.js';

describe('matchGuide', () => {
  const tokens = [{ default_source: 'mibee-nvr' }, { default_source: 'fnos-63' }];
  const events = [
    { source: 'fnos-63', type: 'device_lost', severity: 'warning', tags: { zone: 'lab', rack: '3' } },
    { source: 'fnos-63', type: 'device_lost', severity: 'warning', tags: { zone: 'lab' } },
    { source: 'legacy', type: 'heartbeat.timeout', severity: 'error', tags: { env: 'prod' } },
  ];
  const rules = [{ Match: { source: 'mibee-steward', type: 'system.notice' } }];

  it('derives real source/type/tag suggestions from tokens, events and rules', () => {
    const h = matchHints({ tokens, events, rules });
    expect(h.sources).toContain('mibee-nvr');
    expect(h.sources).toContain('fnos-63');
    expect(h.sources).toContain('legacy');
    expect(h.sources).toContain('mibee-steward');
    expect(h.types).toContain('device_lost');
    expect(h.types).toContain('heartbeat.timeout');
    expect(h.types).toContain('system.notice');
    expect(h.tags).toContain('zone=lab');
    expect(h.tags).toContain('rack=3');
    expect(h.tags).toContain('env=prod');
  });

  it('accepts tags as a JSON string (API shape)', () => {
    const h = matchHints({ events: [{ source: 'x', type: 'y', tags_json: '{"host":"cam-1"}' }] });
    expect(h.tags).toContain('host=cam-1');
  });

  it('parses tag text into pairs', () => {
    expect(parseTagsText('zone=lab, rack=3')).toEqual([['zone', 'lab'], ['rack', '3']]);
    expect(parseTagsText('  ')).toEqual([]);
  });

  it('explains AND semantics in plain language', () => {
    expect(selectorSentence({}, '', 'zh-CN')).toContain('匹配全部');
    const s = selectorSentence({ source: 'fnos-63', type: 'device_lost', severity_gte: 'warning', expr: 'rack = 3' }, 'zone=lab', 'zh-CN');
    expect(s).toContain('来源 = fnos-63');
    expect(s).toContain('类型 = device_lost');
    expect(s).toContain('级别 ≥ warning');
    expect(s).toContain('标签 zone=lab');
    expect(s).toContain('表达式');
    expect(s.split('且').length).toBe(5);
    const en = selectorSentence({ source: 'fnos-63' }, '', 'en-US');
    expect(en).toContain('Source = fnos-63');
  });
});