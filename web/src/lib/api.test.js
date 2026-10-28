import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, getToken, setToken, clearToken, severityClass, login } from './api.js';

const store = new Map();
globalThis.localStorage = {
  getItem: (k) => store.get(k) ?? null,
  setItem: (k, v) => store.set(k, v),
  removeItem: (k) => store.delete(k),
};

function mockFetch(handler) {
  globalThis.fetch = vi.fn(handler);
}
afterEach(() => {
  vi.restoreAllMocks();
  store.clear();
});

describe('token storage', () => {
  it('round-trips a token', () => {
    setToken('abc');
    expect(getToken()).toBe('abc');
    clearToken();
    expect(getToken()).toBe('');
  });
});

describe('login', () => {
  it('stores the token on success', async () => {
    mockFetch(async () => ({
      ok: true,
      status: 200,
      json: async () => ({ token: 'T1', stream_token: 'S1' }),
    }));
    const data = await login('pw');
    expect(data.token).toBe('T1');
    expect(getToken()).toBe('T1');
  });

  it('throws with the server message on error', async () => {
    mockFetch(async () => ({
      ok: false,
      status: 401,
      json: async () => ({ error: { code: 'bad_credentials', message: 'wrong password' } }),
    }));
    await expect(login('bad')).rejects.toThrow('wrong password');
  });

  it('clears the token on 401 from any API call', async () => {
    setToken('stale');
    mockFetch(async () => ({ ok: false, status: 401, json: async () => ({}) }));
    await expect(api.listRules()).rejects.toThrow('unauthorized');
    expect(getToken()).toBe('');
  });
});

describe('api paths', () => {
  it('GET requests hit the right path with auth header', async () => {
    setToken('TK');
    mockFetch(async (_url, opts) => {
      expect(_url).toBe('api/v1/rules');
      expect(opts.headers.Authorization).toBe('Bearer TK');
      return { ok: true, status: 200, json: async () => ({ rules: [] }) };
    });
    await api.listRules();
  });

  it('delivers query params', async () => {
    mockFetch(async (url) => {
      expect(url).toContain('notification_id=e1');
      return { ok: true, status: 200, json: async () => ({ deliveries: [1] }) };
    });
    const r = await api.deliveries('e1');
    expect(r.deliveries).toHaveLength(1);
  });
});

describe('severityClass', () => {
  it('maps severities', () => {
    expect(severityClass('critical')).toBe('sev-critical');
    expect(severityClass('bogus')).toBe('sev-info');
  });
});

describe('mesh status', () => {
  it('GETs /api/v1/mesh with the bearer token', async () => {
    setToken('TK');
    mockFetch(async (url, opts) => {
      expect(url).toBe('api/v1/mesh');
      expect(opts.headers.Authorization).toBe('Bearer TK');
      return { ok: true, status: 200, json: async () => ({ node: 'a', members: ['a', 'b'], active_claims: 2 }) };
    });
    const s = await api.mesh();
    expect(s.node).toBe('a');
    expect(s.members).toHaveLength(2);
    expect(s.active_claims).toBe(2);
  });
});
