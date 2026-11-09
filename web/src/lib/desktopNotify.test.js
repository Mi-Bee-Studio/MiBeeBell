import { describe, it, expect, vi, beforeEach } from 'vitest';
import {
  notifyPref, setNotifyPref, notifyPermission, requestNotifyPermission,
  shouldNotify, buildOptions, show,
} from './desktopNotify.js';
import { parseHash, deepLink } from './hashRoute.js';

describe('notify pref', () => {
  // node test env has no localStorage: install the web-storage stub the
  // lib's optional chaining targets
  beforeEach(() => {
    const store = new Map();
    globalThis.localStorage = {
      getItem: (k) => (store.has(k) ? store.get(k) : null),
      setItem: (k, v) => store.set(k, String(v)),
      removeItem: (k) => store.delete(k),
      clear: () => store.clear(),
    };
  });
  it('defaults off and round-trips', () => {
    expect(notifyPref()).toBe(false);
    setNotifyPref(true);
    expect(notifyPref()).toBe(true);
    setNotifyPref(false);
    expect(notifyPref()).toBe(false);
  });
});

describe('notifyPermission / request', () => {
  it('reports unsupported as empty string', () => {
    expect(notifyPermission(undefined)).toBe('');
  });
  it('reads the injected implementation', () => {
    expect(notifyPermission({ permission: 'granted' })).toBe('granted');
  });
  it('requests through the injected implementation', async () => {
    const N = { permission: 'default', requestPermission: vi.fn().mockResolvedValue('granted') };
    expect(await requestNotifyPermission(N)).toBe('granted');
    expect(N.requestPermission).toHaveBeenCalled();
  });
});

describe('shouldNotify', () => {
  const n = { ID: 'n1', Title: 'x' };
  it('needs opt-in AND granted permission', () => {
    expect(shouldNotify({ enabled: true, permission: 'granted', n })).toBe(true);
    expect(shouldNotify({ enabled: false, permission: 'granted', n })).toBe(false);
    expect(shouldNotify({ enabled: true, permission: 'denied', n })).toBe(false);
    expect(shouldNotify({ enabled: true, permission: '', n })).toBe(false);
  });
  it('stays quiet when the page already surfaces it', () => {
    expect(shouldNotify({ enabled: true, permission: 'granted', pageSurfacesIt: true, n })).toBe(false);
  });
  it('requires a real notification (id) and skips read ones', () => {
    expect(shouldNotify({ enabled: true, permission: 'granted', n: {} })).toBe(false);
    expect(shouldNotify({ enabled: true, permission: 'granted', n: null })).toBe(false);
    expect(shouldNotify({ enabled: true, permission: 'granted', n: { ...n, ReadAt: 123 } })).toBe(false);
  });
  it('recoveries included (the all-clear pops too)', () => {
    expect(shouldNotify({ enabled: true, permission: 'granted', n: { ...n, Resolved: true } })).toBe(true);
  });
});

describe('buildOptions / show', () => {
  it('body joins source/ref, tag dedupes by id', () => {
    expect(buildOptions({ ID: 'n1', Title: 't', Source: 'mibee-nvr', SourceRef: 'cam-1' }))
      .toEqual({ body: 'mibee-nvr/cam-1', tag: 'n1' });
    expect(buildOptions({ id: 'n2', title: 't' })).toEqual({ tag: 'n2' });
  });
  it('show constructs through the injected implementation and wires click', () => {
    let clicked;
    const inst = { onclick: null };
    const N = function Fake(title, opts) { this.title = title; this.opts = opts; return inst; };
    N.permission = 'granted';
    const out = show({ ID: 'n1', Title: '离线' }, (e, n) => { clicked = n.ID; }, N);
    expect(out).toBe(inst);
    inst.onclick();
    expect(clicked).toBe('n1');
  });
  it('show is null-safe without the API or permission', () => {
    expect(show({ ID: 'n' }, null, undefined)).toBeNull();
    const Denied = function () {};
    Denied.permission = 'denied';
    expect(show({ ID: 'n' }, null, Denied)).toBeNull();
  });
});

describe('hash routing', () => {
  it('parses plain paths and query deep links', () => {
    expect(parseHash('/history')).toEqual({ path: '/history', params: expect.any(URLSearchParams) });
    expect(parseHash('/history').params.get('event')).toBeNull();
    const { path, params } = parseHash('/history?event=abc%2Fdef');
    expect(path).toBe('/history');
    expect(params.get('event')).toBe('abc/def');
    expect(parseHash('?event=x').path).toBe('/history');
    expect(parseHash('').path).toBe('/history');
    expect(parseHash(undefined).path).toBe('/history');
  });
  it('deepLink encodes the id', () => {
    expect(deepLink('a/b')).toBe('#/history?event=a%2Fb');
    expect(deepLink('')).toBe('#/history');
  });
});
