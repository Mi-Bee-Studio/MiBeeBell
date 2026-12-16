import { describe, it, expect } from 'vitest';
import { channelSchemas, schemaFor, fieldLabel } from './channelSchema.js';

// The required-key sets must mirror internal/channel factories (mustCfg):
// a mismatch here means the form validates the wrong thing.
describe('channelSchemas required keys match backend factories', () => {
  const required = {
    webhook: ['url'],
    wecom_robot: ['key'],
    dingtalk_robot: ['token'],
    feishu_robot: ['webhook'],
    telegram: ['token', 'chat_id'],
    slack_webhook: ['url'],
    discord_webhook: ['url'],
    smtp: ['host', 'from'], // to optional: subscription deliveries override it (#72 follow-up)
    bark: ['key'],
    ntfy: ['topic'],
    pushover: ['token', 'user'],
    wecom_app: ['corpid', 'agentid', 'secret'],
    twilio: ['account_sid', 'auth_token', 'from', 'to'],
    pagerduty: ['routing_key'],
    opsgenie: ['api_key'],
    line: ['token', 'to'],
  };
  for (const [type, keys] of Object.entries(required)) {
    it(`${type}: required=[${keys.join(',')}]`, () => {
      const sch = channelSchemas[type];
      expect(sch, `schema for ${type}`).toBeTruthy();
      const req = (sch?.fields ?? []).filter((f) => f.required).map((f) => f.key);
      expect(req.sort()).toEqual([...keys].sort());
    });
  }
  it('every field has zh+en labels', () => {
    for (const sch of Object.values(channelSchemas)) {
      for (const f of sch.fields) {
        expect(f.label.zh.length, `${sch} ${f.key} zh`).toBeGreaterThan(0);
        expect(f.label.en.length, `${sch} ${f.key} en`).toBeGreaterThan(0);
      }
    }
  });
  it('schemaFor falls back to null for unknown types', () => {
    expect(schemaFor('nope')).toBeNull();
  });
  it('fieldLabel picks by lang', () => {
    const f = { label: { zh: '地址', en: 'URL' } };
    expect(fieldLabel(f, 'zh-CN')).toBe('地址');
    expect(fieldLabel(f, 'en-US')).toBe('URL');
  });
});
