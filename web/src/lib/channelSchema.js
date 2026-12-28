// Structured form schema per channel type — mirrors internal/channel
// factories (required keys are exactly the mustCfg set there). Drives
// the Channels page editor so users never hand-write JSON.
//
// field.type: text | url | secret | number
// icon: glyph name from lib/icons.js (flat monoline set)
export const channelSchemas = {
  webhook: {
    icon: 'link',
    label: { zh: 'Webhook', en: 'Webhook' },
    desc: { zh: 'POST JSON 到任意 HTTP 地址，支持 HMAC 签名', en: 'POST JSON to any HTTP endpoint, optional HMAC signature' },
    fields: [
      { key: 'url', type: 'url', subLabel: { zh: 'Webhook 地址', en: 'Webhook URL' }, label: { zh: '目标 URL（路由投递用；按人订阅投递用订阅者的 Webhook 地址，可留空）', en: 'Target URL (used by rule deliveries; subscription deliveries use the subscriber\'s webhook URL — optional)' }, placeholder: 'https://example.com/hook' },
      { key: 'secret', type: 'secret', label: { zh: 'HMAC 密钥（可选）', en: 'HMAC secret (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' }, placeholder: 'http://127.0.0.1:7890' },
    ],
  },
  wecom_robot: {
    icon: 'message',
    label: { zh: '企业微信机器人', en: 'WeCom robot' },
    desc: { zh: '企业微信群机器人，需要 Webhook Key', en: 'WeCom group robot via webhook key' },
    fields: [
      { key: 'key', type: 'secret', required: true, label: { zh: '机器人 Key', en: 'Robot key' }, placeholder: 'xxxxxxxx-xxxx-xxxx' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' }, placeholder: 'https://qyapi.weixin.qq.com' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  dingtalk_robot: {
    icon: 'message',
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
    icon: 'message',
    label: { zh: '飞书机器人', en: 'Feishu robot' },
    desc: { zh: '飞书自定义机器人 Webhook', en: 'Feishu custom-bot webhook' },
    fields: [
      { key: 'webhook', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://open.feishu.cn/open-apis/bot/v2/hook/…' },
      { key: 'secret', type: 'secret', label: { zh: '签名密钥（加签，可选）', en: 'Sign secret (optional)' } },
      { key: 'keyword', type: 'text', label: { zh: '自定义关键词（可选，安全模式）', en: 'Custom keyword (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  telegram: {
    icon: 'send',
    label: { zh: 'Telegram', en: 'Telegram' },
    desc: { zh: 'Telegram Bot 推送到指定会话', en: 'Telegram bot push to a chat' },
    fields: [
      { key: 'token', type: 'secret', required: true, label: { zh: 'Bot Token', en: 'Bot token' }, placeholder: '123456:ABC-…' },
      { key: 'chat_id', type: 'text', subLabel: { zh: 'Chat ID', en: 'Chat ID' }, label: { zh: 'Chat ID（路由投递用；按人订阅投递用订阅者的 Chat ID，可留空）', en: 'Chat ID (used by rule deliveries; subscription deliveries use the subscriber\'s chat id — optional)' }, placeholder: '-1001234567890' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，自建网关用）', en: 'API base (optional, for local gateways)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  slack_webhook: {
    icon: 'message',
    label: { zh: 'Slack', en: 'Slack' },
    desc: { zh: 'Slack Incoming Webhook', en: 'Slack incoming webhook' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://hooks.slack.com/services/…' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  discord_webhook: {
    icon: 'message',
    label: { zh: 'Discord', en: 'Discord' },
    desc: { zh: 'Discord 频道 Webhook', en: 'Discord channel webhook' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: 'Webhook 地址', en: 'Webhook URL' }, placeholder: 'https://discord.com/api/webhooks/…' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  smtp: {
    icon: 'mail',
    label: { zh: '邮件 (SMTP)', en: 'Email (SMTP)' },
    desc: { zh: '发送告警邮件到多个收件人', en: 'Deliver alert emails to multiple recipients' },
    fields: [
      { key: 'host', type: 'text', required: true, label: { zh: 'SMTP 服务器', en: 'SMTP host' }, placeholder: 'smtp.example.com' },
      { key: 'port', type: 'text', label: { zh: '端口（默认 25）', en: 'Port (default 25)' }, placeholder: '465' },
      { key: 'from', type: 'text', required: true, label: { zh: '发件人', en: 'From' }, placeholder: 'bell@example.com' },
      { key: 'to', type: 'text', subLabel: { zh: '收件人', en: 'Recipients' }, label: { zh: '收件人（逗号分隔，路由规则投递用；按人订阅投递用订阅者邮箱，可留空）', en: 'Recipients (comma-separated, used by rule deliveries; subscription deliveries use each subscriber\'s address — optional)' }, placeholder: 'ops@example.com, night@example.com' },
      { key: 'username', type: 'text', label: { zh: '用户名（可选）', en: 'Username (optional)' } },
      { key: 'password', type: 'secret', label: { zh: '密码 / 授权码（可选）', en: 'Password / auth code (optional)' } },
      { key: 'accounts_json', type: 'textarea', label: { zh: '多邮箱池（可选，JSON 数组——配了就忽略上面的单邮箱字段）', en: 'Mailbox pool (optional, JSON array — overrides the single-mailbox fields above)' }, placeholder: '[{"host":"smtp.a.com","port":"465","username":"u","password":"p","from":"bell@a.com","limits":{"hour":10,"day":100,"month":1000},"min_interval_seconds":60}]' },
      { key: 'per_recipient_per_hour', type: 'text', label: { zh: '同一收件人每小时上限（可选，0=不限）', en: 'Per-recipient hourly cap (optional, 0 = unlimited)' }, placeholder: '3' },
    ],
  },
  sms_aliyun: {
    icon: 'message',
    label: { zh: '阿里云短信 (插件)', en: 'Aliyun SMS (plugin)' },
    desc: { zh: 'SendSms 模板短信送达手机号——首个插件体系扩展渠道', en: 'SendSms template SMS to phones — first plugin-framework channel' },
    fields: [
      { key: 'access_key_id', type: 'text', required: true, label: { zh: 'AccessKey ID', en: 'AccessKey ID' } },
      { key: 'access_key_secret', type: 'secret', required: true, label: { zh: 'AccessKey Secret', en: 'AccessKey Secret' } },
      { key: 'sign_name', type: 'text', required: true, label: { zh: '短信签名', en: 'Sign name' }, placeholder: 'MiBee' },
      { key: 'template_code', type: 'text', required: true, label: { zh: '模板 Code（模板含 ${content} 变量）', en: 'Template code (template uses ${content})' }, placeholder: 'SMS_123456' },
      { key: 'to', type: 'text', subLabel: { zh: '手机号', en: 'Phones' }, label: { zh: '手机号（逗号分隔，路由投递用；按人订阅投递用订阅者手机号，可留空）', en: 'Phones (comma-separated, used by rule deliveries; subscription deliveries use the subscriber\'s number — optional)' }, placeholder: '13800000000' },
      { key: 'region', type: 'text', label: { zh: '地域（默认 cn-hangzhou）', en: 'Region (default cn-hangzhou)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  bark: {
    icon: 'bell',
    label: { zh: 'Bark (iOS)', en: 'Bark (iOS)' },
    desc: { zh: 'iOS Bark 推送，支持自建服务端', en: 'iOS push via Bark, self-hosted server supported' },
    fields: [
      { key: 'key', type: 'secret', subLabel: { zh: '设备 Key', en: 'Device key' }, label: { zh: '设备 Key（路由投递用；按人订阅投递用订阅者的设备 Key，可留空）', en: 'Device key (used by rule deliveries; subscription deliveries use the subscriber\'s device key — optional)' }, placeholder: 'Bark App 内复制' },
      { key: 'server', type: 'url', label: { zh: '服务端（可选，默认官方）', en: 'Server (optional, default official)' }, placeholder: 'https://api.day.app' },
      { key: 'group', type: 'text', label: { zh: '分组（可选，默认 MiBeeBell）', en: 'Group (optional, default MiBeeBell)' } },
      { key: 'sound', type: 'text', label: { zh: '铃声（可选）', en: 'Sound (optional)' }, placeholder: 'minuet' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  ntfy: {
    icon: 'megaphone',
    label: { zh: 'ntfy', en: 'ntfy' },
    desc: { zh: 'ntfy 通知（ntfy.sh 或自建），手机/桌面均可收', en: 'ntfy notifications (ntfy.sh or self-hosted), phone and desktop' },
    fields: [
      { key: 'topic', type: 'text', subLabel: { zh: '主题', en: 'Topic' }, label: { zh: '主题（路由投递用；按人订阅投递用订阅者的主题，可留空）', en: 'Topic (used by rule deliveries; subscription deliveries use the subscriber\'s topic — optional)' }, placeholder: 'home-alerts' },
      { key: 'server', type: 'url', label: { zh: '服务端（可选，默认 ntfy.sh）', en: 'Server (optional, default ntfy.sh)' }, placeholder: 'https://ntfy.sh' },
      { key: 'token', type: 'secret', label: { zh: '访问令牌（可选，受保护主题用）', en: 'Access token (optional, for protected topics)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  pushover: {
    icon: 'send',
    label: { zh: 'Pushover', en: 'Pushover' },
    desc: { zh: 'Pushover 推送（iOS/Android/桌面，付费应用）', en: 'Pushover notifications (iOS/Android/desktop, paid app)' },
    fields: [
      { key: 'token', type: 'secret', required: true, label: { zh: '应用 API Token', en: 'App API token' } },
      { key: 'user', type: 'secret', subLabel: { zh: '用户 / 群组 Key', en: 'User / group key' }, label: { zh: '用户 / 群组 Key（路由投递用；按人订阅投递用订阅者的 Key，可留空）', en: 'User / group key (used by rule deliveries; subscription deliveries use the subscriber\'s key — optional)' } },
      { key: 'sound', type: 'text', label: { zh: '铃声（可选）', en: 'Sound (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  wecom_app: {
    icon: 'briefcase',
    label: { zh: '企业微信应用消息', en: 'WeCom app message' },
    desc: { zh: '自建应用推送到成员（含微信插件），可 @指定人', en: 'Self-built app push to members (incl. WeChat plugin)' },
    fields: [
      { key: 'corpid', type: 'text', required: true, label: { zh: '企业 ID (corpid)', en: 'Corp ID' }, placeholder: 'wwxxxxxxxx' },
      { key: 'agentid', type: 'text', required: true, label: { zh: '应用 ID (agentid)', en: 'Agent ID' }, placeholder: '1000002' },
      { key: 'secret', type: 'secret', required: true, label: { zh: '应用 Secret', en: 'App secret' } },
      { key: 'to_user', type: 'text', label: { zh: '接收人（可选，默认 @all）', en: 'Recipients (optional, default @all)' }, placeholder: 'zhangsan|lisi' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  twilio: {
    icon: 'phone',
    label: { zh: 'Twilio 短信', en: 'Twilio SMS' },
    desc: { zh: '付费短信渠道，建议只挂 critical 升级链', en: 'Paid SMS, recommended for critical escalation only' },
    fields: [
      { key: 'account_sid', type: 'text', required: true, label: { zh: 'Account SID', en: 'Account SID' }, placeholder: 'ACxxxxxxxx' },
      { key: 'auth_token', type: 'secret', required: true, label: { zh: 'Auth Token', en: 'Auth token' } },
      { key: 'from', type: 'text', required: true, label: { zh: '发件号码 (E.164)', en: 'From (E.164)' }, placeholder: '+15000000000' },
      { key: 'to', type: 'text', subLabel: { zh: '收件号码 (E.164)', en: 'To (E.164)' }, label: { zh: '收件号码 (E.164)（路由投递用；按人订阅投递用订阅者号码，可留空）', en: 'To (E.164) (used by rule deliveries; subscription deliveries use the subscriber\'s number — optional)' }, placeholder: '+8615000000000' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  pagerduty: {
    icon: 'siren',
    label: { zh: 'PagerDuty', en: 'PagerDuty' },
    desc: { zh: 'Events v2 事件（dedup_key 自动关联），建议挂升级链', en: 'Events v2 (dedup_key correlated), for escalation chains' },
    fields: [
      { key: 'routing_key', type: 'secret', required: true, label: { zh: '集成路由 Key', en: 'Integration routing key' }, placeholder: '32 位 Events v2 路由键' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  opsgenie: {
    icon: 'bell',
    label: { zh: 'Opsgenie', en: 'Opsgenie' },
    desc: { zh: 'Opsgenie 告警（severity→P1-P4），建议挂升级链', en: 'Opsgenie alerts (severity→P1-P4), for escalation chains' },
    fields: [
      { key: 'api_key', type: 'secret', required: true, label: { zh: 'GenieKey API Key', en: 'GenieKey API key' } },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  line: {
    icon: 'message',
    label: { zh: 'LINE', en: 'LINE' },
    desc: { zh: 'LINE Messaging API 文本推送', en: 'LINE Messaging API text push' },
    fields: [
      { key: 'token', type: 'secret', required: true, label: { zh: 'Channel Access Token', en: 'Channel access token' } },
      { key: 'to', type: 'text', subLabel: { zh: '用户/群组 ID', en: 'User / group ID' }, label: { zh: '用户/群组 ID（路由投递用；按人订阅投递用订阅者 ID，可留空）', en: 'User / group ID (used by rule deliveries; subscription deliveries use the subscriber\'s id — optional)' }, placeholder: 'Uxxxxxxxx' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional, default official)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  'bell-forward': {
    icon: 'cluster',
    label: { zh: 'Bell 联邦转发', en: 'Bell federation forward' },
    desc: { zh: '把已通知的事件上报给聚合站 Bell（联邦 M0）；聚合站侧就是普通 webhook 摄取', en: 'Forward notified events to an aggregator Bell (federation M0); the aggregator just receives a webhook ingest' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: '聚合站摄取地址', en: 'Aggregator ingest URL' }, placeholder: 'http://hub:9080/hook/<token>' },
      { key: 'site', type: 'text', label: { zh: '本站名称（进 dedup_key 与信封）', en: 'Site name (into dedup_key and envelope)' }, placeholder: 'home' },
      { key: 'source', type: 'text', label: { zh: '只转该来源（可选）', en: 'Only this source (optional)' } },
      { key: 'type', type: 'text', label: { zh: '只转该类型（可选）', en: 'Only this type (optional)' } },
      { key: 'severity_gte', type: 'text', label: { zh: '级别下限（可选）', en: 'Severity floor (optional)' }, placeholder: 'error' },
      { key: 'tags', type: 'text', label: { zh: '标签过滤（可选，k=v,k=v）', en: 'Tag filter (optional, k=v,k=v)' } },
      { key: 'expr', type: 'text', label: { zh: '条件表达式（可选，与规则同语法）', en: 'Condition expression (optional, rule syntax)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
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

// recipientFieldKeys returns fields that name a person (marked with
// subLabel): broadcast channels require them at creation; template channels
// leave them to each subscriber's overrides.
export function recipientFieldKeys(schema) {
  return (schema?.fields ?? []).filter((f) => !!f.subLabel).map((f) => f.key);
}
