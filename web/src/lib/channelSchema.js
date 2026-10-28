// Structured form schema per channel type — mirrors internal/channel
// factories (required keys are exactly the mustCfg set there). Drives
// the Channels page editor so users never hand-write JSON.
//
// field.type: text | url | secret | number
export const channelSchemas = {
  webhook: {
    icon: '🔗',
    label: { zh: 'Webhook', en: 'Webhook' },
    desc: { zh: 'POST JSON 到任意 HTTP 地址，支持 HMAC 签名', en: 'POST JSON to any HTTP endpoint, optional HMAC signature' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: '目标 URL', en: 'Target URL' }, placeholder: 'https://example.com/hook' },
      { key: 'secret', type: 'secret', label: { zh: 'HMAC 密钥（可选）', en: 'HMAC secret (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' }, placeholder: 'http://127.0.0.1:7890' },
    ],
  },
  wecom_robot: {
    icon: '💬',
    label: { zh: '企业微信机器人', en: 'WeCom robot' },
    desc: { zh: '企业微信群机器人，需要 Webhook Key', en: 'WeCom group robot via webhook key' },
    fields: [
      { key: 'key', type: 'secret', required: true, label: { zh: '机器人 Key', en: 'Robot key' }, placeholder: 'xxxxxxxx-xxxx-xxxx' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' }, placeholder: 'https://qyapi.weixin.qq.com' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  dingtalk_robot: {
    icon: '💬',
    label: { zh: '钉钉机器人', en: 'DingTalk robot' },
    desc: { zh: '钉钉群机器人，支持加签模式', en: 'DingTalk group robot, supports signing' },
    fields: [
      { key: 'token', type: 'secret', required: true, label: { zh: 'Access Token', en: 'Access token' } },
      { key: 'secret', type: 'secret', label: { zh: '加签密钥（可选）', en: 'Signing secret (optional)' } },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  feishu_robot: {
    icon: '💬',
    label: { zh: '飞书机器人', en: 'Feishu robot' },
    desc: { zh: '飞书自定义机器人 Webhook', en: 'Feishu custom-bot webhook' },
    fields: [
      { key: 'webhook', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://open.feishu.cn/open-apis/bot/v2/hook/…' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  telegram: {
    icon: '✈️',
    label: { zh: 'Telegram', en: 'Telegram' },
    desc: { zh: 'Telegram Bot 推送到指定会话', en: 'Telegram bot push to a chat' },
    fields: [
      { key: 'token', type: 'secret', required: true, label: { zh: 'Bot Token', en: 'Bot token' }, placeholder: '123456:ABC-…' },
      { key: 'chat_id', type: 'text', required: true, label: { zh: 'Chat ID', en: 'Chat ID' }, placeholder: '-1001234567890' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，自建网关用）', en: 'API base (optional, for local gateways)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  slack_webhook: {
    icon: '💬',
    label: { zh: 'Slack', en: 'Slack' },
    desc: { zh: 'Slack Incoming Webhook', en: 'Slack incoming webhook' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://hooks.slack.com/services/…' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  discord_webhook: {
    icon: '🎮',
    label: { zh: 'Discord', en: 'Discord' },
    desc: { zh: 'Discord 频道 Webhook', en: 'Discord channel webhook' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://discord.com/api/webhooks/…' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  smtp: {
    icon: '📧',
    label: { zh: '邮件 (SMTP)', en: 'Email (SMTP)' },
    desc: { zh: '发送告警邮件到多个收件人', en: 'Deliver alert emails to multiple recipients' },
    fields: [
      { key: 'host', type: 'text', required: true, label: { zh: 'SMTP 服务器', en: 'SMTP host' }, placeholder: 'smtp.example.com' },
      { key: 'port', type: 'text', label: { zh: '端口（默认 25）', en: 'Port (default 25)' }, placeholder: '465' },
      { key: 'from', type: 'text', required: true, label: { zh: '发件人', en: 'From' }, placeholder: 'bell@example.com' },
      { key: 'to', type: 'text', required: true, label: { zh: '收件人（逗号分隔）', en: 'Recipients (comma-separated)' }, placeholder: 'ops@example.com, night@example.com' },
      { key: 'username', type: 'text', label: { zh: '用户名（可选）', en: 'Username (optional)' } },
      { key: 'password', type: 'secret', label: { zh: '密码 / 授权码（可选）', en: 'Password / auth code (optional)' } },
    ],
  },
  scout: {
    icon: '📱',
    label: { zh: '蜂探 App', en: 'MiBee Scout' },
    desc: { zh: '投递到蜂探通知中心（随通知表落库）', en: 'Deliver to the Scout notification center (stored in the notifications table)' },
    fields: [
      { key: 'name', type: 'text', label: { zh: '站点名（可选）', en: 'Site name (optional)' }, placeholder: 'scout' },
    ],
  },
};

export function schemaFor(typeName) {
  return channelSchemas[typeName] || null;
}

export function fieldLabel(f, lang = 'zh-CN') {
  return lang === 'en-US' ? f.label.en : f.label.zh;
}

// splitMasked keeps "***"-masked secret values untouched on save (the
// backend keeps the stored value when it receives the mask).
export function isMasked(v) {
  return v === '***' || v === '"***"';
}
