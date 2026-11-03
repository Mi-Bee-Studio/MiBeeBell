import { describe, it, expect } from 'vitest';
import { parseHeaders, formatHeaders } from './headers.js';

describe('parseHeaders', () => {
  it('parses "key: value" lines', () => {
    expect(parseHeaders('Authorization: Bearer abc\nX-Tenant: t1')).toEqual({
      Authorization: 'Bearer abc',
      'X-Tenant': 't1',
    });
  });
  it('keeps colons inside the value (tokens, URLs)', () => {
    expect(parseHeaders('Authorization: Bearer sk:with:colons')).toEqual({
      Authorization: 'Bearer sk:with:colons',
    });
    expect(parseHeaders('Endpoint: http://host:4317')).toEqual({
      Endpoint: 'http://host:4317',
    });
  });
  it('trims keys/values and skips blank and malformed lines', () => {
    const out = parseHeaders('  Key :  padded  \n\nno-colon\n :novalue\nOk:1');
    expect(out).toEqual({ Key: 'padded', Ok: '1' });
  });
  it('empty / null input → empty object', () => {
    expect(parseHeaders('')).toEqual({});
    expect(parseHeaders(null)).toEqual({});
    expect(parseHeaders('   \n  ')).toEqual({});
  });
  it('last duplicate key wins', () => {
    expect(parseHeaders('K: 1\nK: 2')).toEqual({ K: '2' });
  });
});

describe('formatHeaders', () => {
  it('renders one "key: value" line per entry', () => {
    expect(formatHeaders({ A: 'b', C: 'd' })).toBe('A: b\nC: d');
  });
  it('empty object / null → empty string', () => {
    expect(formatHeaders({})).toBe('');
    expect(formatHeaders(null)).toBe('');
  });
  it('round-trips: parse(format(x)) === x', () => {
    const obj = { Authorization: 'Bearer sk:1', 'X-Tenant': 'acme', Endpoint: 'http://h:1' };
    expect(parseHeaders(formatHeaders(obj))).toEqual(obj);
  });
  it('round-trips the other way for stable display', () => {
    const text = 'Authorization: Bearer abc\nX-Tenant: t1';
    expect(formatHeaders(parseHeaders(text))).toBe(text);
  });
});
