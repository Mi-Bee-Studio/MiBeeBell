import { describe, it, expect } from 'vitest';
import { hitFromSSE } from './rulesHit.js';

describe('rulesHit', () => {
  it('extracts the hit rule from an SSE notification (PascalCase or snake_case)', () => {
    expect(hitFromSSE({ kind: 'notification', data: { ID: 'n1', RuleID: 4, Source: 'fnos-63' } }))
      .toEqual({ ruleID: 4, source: 'fnos-63', title: '' });
    expect(hitFromSSE({ kind: 'notification', data: { id: 'n2', rule_id: 3, source: 'mibee-nvr', title: 'down' } }))
      .toEqual({ ruleID: 3, source: 'mibee-nvr', title: 'down' });
  });

  it('ignores events that are not rule-attributed notifications', () => {
    expect(hitFromSSE({ kind: 'delivery', data: { RuleID: 4 } })).toBeNull();
    expect(hitFromSSE({ kind: 'notification', data: { ID: 'n1', RuleID: 0 } })).toBeNull();
    expect(hitFromSSE(null)).toBeNull();
  });
});