import { describe, expect, it } from 'vitest';
import {
  isReservedTag,
  visibleTags,
  formatTags,
  normalizeSelector,
  matchFromEditor,
  exprErrorView,
  exprBlocksSave,
  isExprError,
  previewView,
  EXPR_EXAMPLES,
} from './ruleExpr.js';
import { parseTags } from './silenceForm.js';

describe('reserved tags', () => {
  it('hides the server compatibility guard and any __bell_ key', () => {
    expect(isReservedTag('__bell_expr__')).toBe(true);
    expect(isReservedTag('zone')).toBe(false);
    expect(visibleTags({ zone: 'lab', __bell_expr__: '1' })).toEqual({ zone: 'lab' });
    expect(visibleTags(null)).toEqual({});
  });
  it('formatTags is the inverse of parseTags (minus reserved keys)', () => {
    const text = formatTags({ zone: 'lab', rack: '3', __bell_expr__: '1' });
    expect(text).toBe('zone=lab, rack=3');
    expect(parseTags(text)).toEqual({ zone: 'lab', rack: '3' });
    expect(formatTags(undefined)).toBe('');
  });
});

describe('normalizeSelector', () => {
  it('trims and maps a lone * to "any" (empty)', () => {
    expect(normalizeSelector('  mibee-nvr ')).toBe('mibee-nvr');
    expect(normalizeSelector('*')).toBe('');
    expect(normalizeSelector(' * ')).toBe('');
    expect(normalizeSelector('health.*')).toBe('health.*');
    expect(normalizeSelector(null)).toBe('');
  });
});

describe('matchFromEditor', () => {
  it('builds the API selector, expression verbatim', () => {
    expect(matchFromEditor({ source: '*', type: ' health.lost ', severity_gte: 'warning', tagsText: 'zone=lab', expr: ' zone = lab ' }))
      .toEqual({ source: '', type: 'health.lost', severity_gte: 'warning', tags: { zone: 'lab' }, expr: ' zone = lab ' });
  });
  it('tolerates missing fields', () => {
    expect(matchFromEditor({})).toEqual({ source: '', type: '', severity_gte: '', tags: {}, expr: '' });
  });
});

describe('exprErrorView', () => {
  it('maps the code to an i18n key and splits around the caret', () => {
    const v = exprErrorView({ code: 'bad_expr', expr_code: 'expected_value', pos: 6, detail: 'end of expression' }, 'zone =');
    expect(v).toEqual({ key: 'exprErrExpectValue', detail: 'end of expression', col: 7, before: 'zone =', after: '', text: 'zone =' });
  });
  it('counts runes like the server (CJK before the caret)', () => {
    const v = exprErrorView({ expr_code: 'unexpected_token', pos: 11 }, '前院 = 1 and ~');
    expect(v.before.endsWith('and ')).toBe(true);
    expect(v.after).toBe('~');
  });
  it('clamps positions and falls back to a generic key', () => {
    const v = exprErrorView({ expr_code: 'mystery', pos: 99 }, 'ab');
    expect(v.key).toBe('exprErrGeneric');
    expect(v.col).toBe(3);
    expect(exprErrorView(null, '').col).toBe(1);
  });
  it('trims long context to 24 chars on each side', () => {
    const s = 'x'.repeat(40) + '!' + 'y'.repeat(40);
    const v = exprErrorView({ expr_code: 'unexpected_token', pos: 40 }, s);
    expect(v.before).toBe('x'.repeat(24));
    expect(v.after).toBe('!' + 'y'.repeat(23));
  });
});

describe('isExprError', () => {
  it('only 400 selector errors render inline', () => {
    expect(isExprError({ status: 400, body: { code: 'bad_expr' } })).toBe(true);
    expect(isExprError({ status: 400, body: { code: 'bad_match' } })).toBe(true);
    expect(isExprError({ status: 400, body: { code: 'missing' } })).toBe(false);
    expect(isExprError({ status: 500, body: { code: 'bad_expr' } })).toBe(false);
    expect(isExprError(new Error('x'))).toBe(false);
  });
});

describe('exprBlocksSave', () => {
  const err = exprErrorView({ expr_code: 'unexpected_token', pos: 11 }, '前院 = 1 and ~');
  it('blocks saving while the known-bad expression is unchanged', () => {
    expect(exprBlocksSave(err, '前院 = 1 and ~')).toBe(true);
  });
  it('releases as soon as the text is edited (the server re-validates on save)', () => {
    expect(exprBlocksSave(err, '前院 = 1 and x')).toBe(false);
    expect(exprBlocksSave(err, '')).toBe(false);
  });
  it('no error, nothing to block', () => {
    expect(exprBlocksSave(null, 'zone = lab')).toBe(false);
    expect(exprBlocksSave(undefined, undefined)).toBe(false);
  });
  it('treats a missing expression as empty text', () => {
    expect(exprBlocksSave(exprErrorView({ expr_code: 'expected_value', pos: 0 }, ''), undefined)).toBe(true);
  });
});

describe('previewView', () => {
  it('normalizes counts and flags', () => {
    const v = previewView({ scanned: 500, matched: 3, ranked: true, wins: 2, unrouted: 1, shadowed: 1,
      taken_from: [{ rule: 'catch-all', count: 1 }], shadowed_by: [{ rule: 'team', count: 1 }], since: 123, samples: [{ id: 'e1' }] });
    expect(v).toMatchObject({ scanned: 500, matched: 3, wins: 2, unrouted: 1, shadowed: 1, since: 123, dead: false, allShadowed: false });
    expect(v.takenFrom).toHaveLength(1);
    expect(v.samples).toHaveLength(1);
  });
  it('dead = scanned events but zero matches', () => {
    expect(previewView({ scanned: 10, matched: 0 }).dead).toBe(true);
    expect(previewView({ scanned: 0, matched: 0 }).dead).toBe(false);
  });
  it('allShadowed only when ranked and every hit is kept elsewhere', () => {
    expect(previewView({ scanned: 9, matched: 4, ranked: true, wins: 0, shadowed: 4 }).allShadowed).toBe(true);
    expect(previewView({ scanned: 9, matched: 4, ranked: false, wins: 0 }).allShadowed).toBe(false);
  });
  it('null in, null out; missing arrays default empty', () => {
    expect(previewView(null)).toBeNull();
    const v = previewView({ scanned: 1, matched: 1 });
    expect(v.takenFrom).toEqual([]);
    expect(v.samples).toEqual([]);
  });
});

describe('EXPR_EXAMPLES', () => {
  it('offers a handful of copyable expressions', () => {
    expect(EXPR_EXAMPLES.length).toBeGreaterThanOrEqual(3);
    expect(EXPR_EXAMPLES[0]).toContain('and');
  });
});
