import { describe, it, expect } from 'vitest';
import { channelSchemas, schemaFor, fieldLabel } from './channelSchema.js';

// The required-key sets must mirror internal/channel factories (mustCfg):
// a mismatch here means the form validates the wrong thing.
describe('channelSchemas required keys match backend factories', () => {
  const required = {
    webhook: [], // url optional: subscription deliveries override it (#72 follow-up)
    wecom_robot: ['key'],
    dingtalk_robot: ['token'],
    feishu_robot: ['webhook'],
    telegram: ['token'], // chat_id optional: subscription deliveries override it
    slack_webhook: ['url'],
    discord_webhook: ['url'],
    smtp: ['host', 'from'], // to optional: subscription deliveries override it (#72 follow-up)
    bark: [], // key optional: subscription deliveries override it
    ntfy: [], // topic optional: subscription deliveries override it
    pushover: ['token'], // user optional: subscription deliveries override it
    wecom_app: ['corpid', 'agentid', 'secret'],
    twilio: ['account_sid', 'auth_token', 'from'], // to optional: subscription deliveries override it
    pagerduty: ['routing_key'],
    opsgenie: ['api_key'],
    line: ['token'], // to optional: subscription deliveries override it
    sms_aliyun: ['access_key_id', 'access_key_secret', 'sign_name', 'template_code'], // to optional: subscription deliveries override it
    qqbot: ['app_id', 'secret'], // openid optional: subscription deliveries override it
    gotify: ['server'], // token optional: per-person subscription deliveries override it
    home_assistant: ['server', 'token'], // service optional: subscription deliveries override it
    mqtt_out: ['broker'], // topic optional: subscription deliveries override it
    matrix: ['server', 'token'], // room_id optional: subscription deliveries override it
    apprise_api: ['url'], // key optional: subscription deliveries override it
    dingtalk_app: ['app_key', 'secret', 'agent_id'], // to_user optional: subscription deliveries override it
    feishu_app: ['app_id', 'secret'], // receive_id optional: subscription deliveries override it
    clawbot: ['app_id', 'secret'], // openid optional: subscription deliveries override it
    sms_tencent: ['secret_id', 'secret_key', 'sdk_app_id', 'sign_name', 'template_id'], // to optional: subscription deliveries override it
    wechat_mp: ['appid', 'secret', 'template_id', 'data'], // touser optional: subscription deliveries override it
    twilio_voice: ['account_sid', 'auth_token', 'from'], // to optional: subscription deliveries override it
    issue: ['token'], // repo/project_id validated per provider at the backend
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
  it('recipient fields are unambiguous per channel mode (no "optional" on a required broadcast field)', () => {
    const f = schemaFor('webhook').fields.find((x) => x.key === 'url');
    expect(fieldLabel(f, 'zh-CN', 'broadcast')).toContain('广播渠道必填');
    expect(fieldLabel(f, 'zh-CN', 'broadcast')).not.toContain('可留空');
    expect(fieldLabel(f, 'zh-CN', 'template')).toContain('订阅模板可留空');
    expect(fieldLabel(f, 'en-US', 'broadcast')).toContain('required for broadcast');
    expect(fieldLabel(f, 'en-US', 'template')).toContain('optional in subscription template');
  });
});
