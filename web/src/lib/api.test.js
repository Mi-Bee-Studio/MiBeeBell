import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, getToken, setToken, clearToken, severityClass, login, setupPassword, setupStatus, onAuthLost, endSession, noteColor, noteIcon, sevColor, sevIcon } from './api.js';

describe('noteColor / noteIcon', () => {
  it('a recovery wears the ok tone and a check, whatever its severity', () => {
    expect(noteColor('critical', true)).toBe('var(--ok)');
    expect(noteIcon('critical', true)).toBe('check');
  });
  it('a fault keeps its severity tone', () => {
    expect(noteColor('critical', false)).toBe(sevColor('critical'));
    expect(noteIcon('error', undefined)).toBe(sevIcon('error'));
  });
});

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

  it('setupPassword posts to auth/setup and stores the token', async () => {
    mockFetch(async (url) => {
      expect(url).toBe('api/v1/auth/setup');
      return { ok: true, status: 200, json: async () => ({ token: 'T9', stream_token: 'S9' }) };
    });
    const data = await setupPassword('first-run-pw');
    expect(data.token).toBe('T9');
    expect(getToken()).toBe('T9');
  });

  it('setupStatus reports needs_setup without auth', async () => {
    setToken('');
    mockFetch(async (url) => {
      expect(url).toBe('api/v1/auth/setup-status');
      return { ok: true, status: 200, json: async () => ({ needs_setup: true }) };
    });
    expect((await setupStatus()).needs_setup).toBe(true);
  });

  it('GET with a null body sends no request body (real fetch throws on GET+body)', async () => {
    setToken('');
    mockFetch(async (_url, opts) => {
      // regression: JSON.stringify(null) === "null" used to be sent as a
      // body on this GET — fetch throws "cannot have body" and the first-run
      // setup form never appeared (Login fell back to the login wall).
      expect(opts.body).toBeUndefined();
      return { ok: true, status: 200, json: async () => ({ needs_setup: true }) };
    });
    expect((await setupStatus()).needs_setup).toBe(true);
  });

  it('aiQuery posts the question to /ai/query', async () => {
    setToken('TK');
    mockFetch(async (url, opts) => {
      expect(url).toBe('api/v1/ai/query');
      expect(opts.method).toBe('POST');
      expect(JSON.parse(opts.body).q).toBe('昨天的严重告警');
      return { ok: true, status: 200, json: async () => ({ filter: { severity: 'critical', since_hours: 24 }, total: 3, notifications: [] }) };
    });
    const r = await api.aiQuery('昨天的严重告警');
    expect(r.filter.severity).toBe('critical');
    expect(r.total).toBe(3);
  });

  it('aiCorrelate hits GET /ai/correlate with hours', async () => {
    setToken('TK');
    mockFetch(async (url) => {
      expect(url).toBe('api/v1/ai/correlate?hours=24');
      return { ok: true, status: 200, json: async () => ({ clusters: [{ signals: 3, cause: 'x' }], hours: 24 }) };
    });
    const r = await api.aiCorrelate(24);
    expect(r.clusters).toHaveLength(1);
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

  it('deliveryStats GETs /deliveries/stats with the hours window', async () => {
    setToken('TK');
    mockFetch(async (url, opts) => {
      expect(url).toBe('api/v1/deliveries/stats?hours=24');
      expect(opts.headers.Authorization).toBe('Bearer TK');
      return { ok: true, status: 200, json: async () => ({ stats: [] }) };
    });
    const r = await api.deliveryStats(24);
    expect(r.stats).toEqual([]);
  });

  it('overview passes the local day-start boundary', async () => {
    setToken('TK');
    mockFetch(async (url) => {
      expect(url).toBe('api/v1/overview?day_start_ms=12345');
      return { ok: true, status: 200, json: async () => ({ notifications_unread: 7 }) };
    });
    expect((await api.overview(12345)).notifications_unread).toBe(7);
  });

  it('flowStats GETs the full-retained traffic aggregates', async () => {
    setToken('TK');
    mockFetch(async (url) => {
      expect(url).toBe('api/v1/flow/stats');
      return { ok: true, status: 200, json: async () => ({ sources: {}, rules: {}, edges: [] }) };
    });
    expect((await api.flowStats()).edges).toEqual([]);
  });

  it('markAllRead POSTs the server-side mark-all endpoint', async () => {
    setToken('TK');
    mockFetch(async (url, opts) => {
      expect(url).toBe('api/v1/notifications/read-all');
      expect(opts.method).toBe('POST');
      return { ok: true, status: 200, json: async () => ({ status: 'read', count: 12 }) };
    });
    expect((await api.markAllRead()).count).toBe(12);
  });

  it('feedback sends the endpoint action vocabulary, not {useful}', async () => {
    const bodies = [];
    mockFetch(async (url, opts) => {
      expect(url).toBe('api/v1/events/ev%2F1/feedback');
      bodies.push(JSON.parse(opts.body));
      return { ok: true, status: 200, json: async () => ({ status: 'recorded' }) };
    });
    await api.feedback('ev/1', true);
    await api.feedback('ev/1', false);
    expect(bodies).toEqual([{ action: 'confirm' }, { action: 'false_positive' }]);
  });

  it('getEvent and previewRule hit their endpoints', async () => {
    const seen = [];
    mockFetch(async (url, opts) => {
      seen.push(`${opts.method} ${url}`);
      return { ok: true, status: 200, json: async () => ({}) };
    });
    await api.getEvent('e 1');
    await api.previewRule({ match: { expr: 'zone = lab' } });
    expect(seen).toEqual(['GET api/v1/events/e%201', 'POST api/v1/rules/preview']);
  });

  it('non-2xx errors carry the structured error body', async () => {
    mockFetch(async () => ({
      ok: false,
      status: 400,
      json: async () => ({ error: { code: 'bad_expr', message: 'expr: expected_value at 6', expr_code: 'expected_value', pos: 6 } }),
    }));
    const err = await api.previewRule({}).catch((e) => e);
    expect(err.message).toBe('expr: expected_value at 6');
    expect(err.status).toBe(400);
    expect(err.body).toMatchObject({ code: 'bad_expr', expr_code: 'expected_value', pos: 6 });
  });
});

describe('session-loss bus (401 → login)', () => {
  it('401 on an authed call notifies subscribers once per failure', async () => {
    const seen = [];
    const off = onAuthLost((r) => seen.push(r));
    setToken('stale');
    mockFetch(async () => ({ ok: false, status: 401, json: async () => ({}) }));
    await expect(api.listRules()).rejects.toThrow('unauthorized');
    expect(seen).toHaveLength(1);
    expect(getToken()).toBe('');
    off();
  });

  it('401 without a token (login failure / gateway probe) does NOT signal loss', async () => {
    const seen = [];
    const off = onAuthLost((r) => seen.push(r));
    clearToken();
    mockFetch(async () => ({ ok: false, status: 401, json: async () => ({}) }));
    await expect(login('bad')).rejects.toThrow();
    expect(seen).toHaveLength(0);
    off();
  });

  it('other status codes never signal loss', async () => {
    const seen = [];
    const off = onAuthLost((r) => seen.push(r));
    setToken('TK');
    mockFetch(async () => ({ ok: false, status: 500, json: async () => ({}) }));
    await expect(api.listRules()).rejects.toThrow('500');
    expect(seen).toHaveLength(0);
    off();
  });

  it('endSession clears the token and notifies (password change path)', () => {
    const seen = [];
    const off = onAuthLost((r) => seen.push(r));
    setToken('TK');
    endSession();
    expect(getToken()).toBe('');
    expect(seen).toHaveLength(1);
    off();
  });

  it('unsubscribe stops delivery; one bad subscriber cannot break the rest', async () => {
    const a = [];
    const offA = onAuthLost((r) => a.push(r));
    offA();
    const offBad = onAuthLost(() => { throw new Error('boom'); });
    const b = [];
    const offB = onAuthLost((r) => b.push(r));
    setToken('stale');
    mockFetch(async () => ({ ok: false, status: 401, json: async () => ({}) }));
    await expect(api.listRules()).rejects.toThrow('unauthorized');
    expect(a).toHaveLength(0);
    expect(b).toHaveLength(1);
    offBad();
    offB();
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
