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
      { key: 'url', type: 'url', subLabel: { zh: 'Webhook 地址', en: 'Webhook URL' }, label: { zh: '目标 URL', en: 'Target URL' }, placeholder: 'https://example.com/hook' },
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
      { key: 'chat_id', type: 'text', subLabel: { zh: 'Chat ID', en: 'Chat ID' }, label: { zh: 'Chat ID', en: 'Chat ID' }, placeholder: '-1001234567890' },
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
      { key: 'to', type: 'text', subLabel: { zh: '收件人', en: 'Recipients' }, label: { zh: '收件人（逗号分隔）', en: 'Recipients (comma-separated)' }, placeholder: 'ops@example.com, night@example.com' },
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
      { key: 'to', type: 'text', subLabel: { zh: '手机号', en: 'Phones' }, label: { zh: '手机号（逗号分隔）', en: 'Phones (comma-separated)' }, placeholder: '13800000000' },
      { key: 'region', type: 'text', label: { zh: '地域（默认 cn-hangzhou）', en: 'Region (default cn-hangzhou)' } },
      { key: 'daily_budget_events', type: 'number', label: { zh: '日预算事件数（可选，触顶跳过并记审计）', en: 'Daily budget in events (optional; skip + audit at the cap)' }, placeholder: '20' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  bark: {
    icon: 'bell',
    label: { zh: 'Bark (iOS)', en: 'Bark (iOS)' },
    desc: { zh: 'iOS Bark 推送，支持自建服务端', en: 'iOS push via Bark, self-hosted server supported' },
    fields: [
      { key: 'key', type: 'secret', subLabel: { zh: '设备 Key', en: 'Device key' }, label: { zh: '设备 Key', en: 'Device key' }, placeholder: 'Bark App 内复制' },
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
      { key: 'topic', type: 'text', subLabel: { zh: '主题', en: 'Topic' }, label: { zh: '主题', en: 'Topic' }, placeholder: 'home-alerts' },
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
      { key: 'user', type: 'secret', subLabel: { zh: '用户 / 群组 Key', en: 'User / group key' }, label: { zh: '用户 / 群组 Key', en: 'User / group key' } },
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
      { key: 'to', type: 'text', subLabel: { zh: '收件号码 (E.164)', en: 'To (E.164)' }, label: { zh: '收件号码 (E.164)', en: 'To (E.164)' }, placeholder: '+8615000000000' },
      { key: 'daily_budget_events', type: 'number', label: { zh: '日预算事件数（可选，触顶跳过并记审计）', en: 'Daily budget in events (optional; skip + audit at the cap)' }, placeholder: '10' },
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
      { key: 'to', type: 'text', subLabel: { zh: '用户/群组 ID', en: 'User / group ID' }, label: { zh: '用户/群组 ID', en: 'User / group ID' }, placeholder: 'Uxxxxxxxx' },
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
  qqbot: {
    icon: 'message',
    label: { zh: 'QQ 官方机器人', en: 'QQ official bot' },
    desc: { zh: '主动推送至 QQ 群聊/单聊（目标是 openid，非 QQ 号）；支持扫码快速获取凭据', en: 'Active push to QQ group chats / single chats (openids, not QQ numbers); supports QR scan to obtain credentials' },
    fields: [
      { key: 'app_id', type: 'text', required: true, label: { zh: 'AppID', en: 'AppID' }, placeholder: '102345678' },
      { key: 'secret', type: 'secret', required: true, label: { zh: 'AppSecret', en: 'AppSecret' } },
      { key: 'target', type: 'text', label: { zh: '目标类型（可选：user=单聊 / group=群聊，默认 user）', en: 'Target (optional: user | group, default user)' } },
      { key: 'openid', type: 'text', subLabel: { zh: 'OpenID', en: 'OpenID' }, label: { zh: '群/用户 OpenID', en: 'Group / user openid' }, placeholder: '从开放平台后台获取' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方；覆盖后 token 端点随动）', en: 'API base (optional; the token endpoint follows it)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  gotify: {
    icon: 'megaphone',
    label: { zh: 'Gotify', en: 'Gotify' },
    desc: { zh: '自托管推送，severity 映射 priority（恢复恒为 3）', en: 'Self-hosted push, severity mapped to priority (recoveries capped at 3)' },
    fields: [
      { key: 'server', type: 'url', required: true, label: { zh: '服务端地址', en: 'Server URL' }, placeholder: 'https://push.example.com' },
      { key: 'token', type: 'secret', subLabel: { zh: '应用 Token', en: 'App token' }, label: { zh: '应用 Token', en: 'App token' }, placeholder: 'Gotify 应用令牌' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  home_assistant: {
    icon: 'bell',
    label: { zh: 'Home Assistant', en: 'Home Assistant' },
    desc: { zh: '推送到 HA notify 服务，可联动语音播报/屏幕/灯效', en: 'Push to an HA notify service (voice, screens, lights)' },
    fields: [
      { key: 'server', type: 'url', required: true, label: { zh: 'HA 地址', en: 'HA URL' }, placeholder: 'http://homeassistant.local:8123' },
      { key: 'token', type: 'secret', required: true, label: { zh: '长期访问令牌', en: 'Long-lived access token' } },
      { key: 'service', type: 'text', subLabel: { zh: '服务', en: 'Service' }, label: { zh: 'notify 服务（如 notify.mobile_app_pixel）', en: 'Notify service (e.g. notify.mobile_app_pixel)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  mqtt_out: {
    icon: 'link',
    label: { zh: 'MQTT 出站', en: 'MQTT outbound' },
    desc: { zh: '把告警发布到 MQTT 主题（内网零外部依赖，severity 映射 QoS）', en: 'Publish alerts to an MQTT topic (LAN, severity mapped to QoS)' },
    fields: [
      { key: 'broker', type: 'text', required: true, label: { zh: 'Broker 地址', en: 'Broker' }, placeholder: 'tcp://192.168.1.10:1883' },
      { key: 'username', type: 'text', label: { zh: '用户名（可选）', en: 'Username (optional)' } },
      { key: 'password', type: 'secret', label: { zh: '密码（可选）', en: 'Password (optional)' } },
      { key: 'topic', type: 'text', subLabel: { zh: '主题', en: 'Topic' }, label: { zh: '发布主题', en: 'Topic' }, placeholder: 'mibee/bell/notify/alerts' },
      { key: 'client_id', type: 'text', label: { zh: '客户端 ID 前缀（可选，默认 mibee-bell）', en: 'Client-id prefix (optional, default mibee-bell)' } },
      { key: 'retain', type: 'text', label: { zh: 'retain（可选：true/1 开启保留消息）', en: 'Retain (optional: true/1)' } },
    ],
  },
  matrix: {
    icon: 'message',
    label: { zh: 'Matrix', en: 'Matrix' },
    desc: { zh: 'Matrix 房间消息（txnId 幂等，重投由服务端去重）', en: 'Matrix room messages (txnId idempotency)' },
    fields: [
      { key: 'server', type: 'url', required: true, label: { zh: 'Homeserver', en: 'Homeserver' }, placeholder: 'https://matrix.org' },
      { key: 'token', type: 'secret', required: true, label: { zh: 'Access Token', en: 'Access token' } },
      { key: 'room_id', type: 'text', subLabel: { zh: '房间', en: 'Room' }, label: { zh: '房间 ID（!xxx:server 或 #alias:server）', en: 'Room ID (!xxx:server or #alias:server)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  apprise_api: {
    icon: 'link',
    label: { zh: 'Apprise 桥接', en: 'Apprise bridge' },
    desc: { zh: '转发给自跑的 Apprise API 实例（200+ 格式，Bell 保持单二进制）', en: 'Bridge to a self-run Apprise API instance (200+ formats, Bell stays single-binary)' },
    fields: [
      { key: 'url', type: 'url', required: true, label: { zh: 'Apprise API 地址', en: 'Apprise API URL' }, placeholder: 'http://127.0.0.1:8000' },
      { key: 'key', type: 'text', subLabel: { zh: '存储 Key', en: 'Storage key' }, label: { zh: '存储 Key（Apprise 配置键）', en: 'Storage key (Apprise config key)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  dingtalk_app: {
    icon: 'briefcase',
    label: { zh: '钉钉应用消息', en: 'DingTalk app message' },
    desc: { zh: '企业应用直达成员（token 缓存），与群机器人互补', en: 'Enterprise-app direct-to-member (cached token)' },
    fields: [
      { key: 'app_key', type: 'text', required: true, label: { zh: 'AppKey', en: 'AppKey' } },
      { key: 'secret', type: 'secret', required: true, label: { zh: 'AppSecret', en: 'AppSecret' } },
      { key: 'agent_id', type: 'text', required: true, label: { zh: 'Agent ID', en: 'Agent ID' }, placeholder: '1000002' },
      { key: 'to_user', type: 'text', subLabel: { zh: '成员', en: 'Member' }, label: { zh: 'userid_list（逗号分隔）', en: 'userid_list (comma-separated)' } },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  feishu_app: {
    icon: 'briefcase',
    label: { zh: '飞书应用消息', en: 'Feishu app message' },
    desc: { zh: '企业应用直达成员（tenant_access_token 缓存），与群机器人互补', en: 'Enterprise-app direct-to-member (cached tenant token)' },
    fields: [
      { key: 'app_id', type: 'text', required: true, label: { zh: 'App ID', en: 'App ID' } },
      { key: 'secret', type: 'secret', required: true, label: { zh: 'App Secret', en: 'App secret' } },
      { key: 'receive_id', type: 'text', subLabel: { zh: '接收人', en: 'Recipient' }, label: { zh: 'receive_id（按左侧类型取值）', en: 'receive_id (per the type on the left)' } },
      { key: 'receive_id_type', type: 'text', label: { zh: '类型（可选：open_id/user_id/union_id/email，默认 open_id）', en: 'Type (optional: open_id | user_id | union_id | email)' } },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  clawbot: {
    icon: 'bell',
    label: { zh: 'ClawBot（微信 · 实验性）', en: 'ClawBot (WeChat · experimental)' },
    desc: { zh: '微信 ClawBot（iLink 协议）：支持微信扫码绑定，仅能在用户先发消息打开的回复窗口内回复，不能无人值守冷启动', en: 'WeChat ClawBot (iLink protocol): scan with WeChat to bind; replies only inside a window a user opens by messaging the bot first — not unattended cold-start' },
    fields: [
      { key: 'bot_token', type: 'secret', required: true, label: { zh: 'Bot Token（扫码自动填入，可手动填写）', en: 'Bot token (auto-filled by QR, or paste manually)' } },
      { key: 'openid', type: 'text', subLabel: { zh: '用户 ID', en: 'User ID' }, label: { zh: '用户 ID（from_user_id）', en: 'User ID (from_user_id)' }, placeholder: '给对方发消息后由核心轮询器登记' },
      { key: 'baseurl', type: 'url', label: { zh: '业务 API 地址（可选，默认官方）', en: 'Business API base (optional, default official)' }, placeholder: 'https://ilinkai.weixin.qq.com' },
      { key: 'ilink_bot_id', type: 'text', label: { zh: 'Bot 账号 ID（扫码自动填入）', en: 'Bot account ID (auto-filled by QR)' } },
      { key: 'ilink_user_id', type: 'text', label: { zh: '扫码用户 ID（扫码自动填入）', en: 'Scanner user ID (auto-filled by QR)' } },
      { key: 'session_ttl_hours', type: 'text', label: { zh: '回复窗口小时数（可选，默认 24，1-168）', en: 'Reply window hours (optional, default 24, 1-168)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  sms_tencent: {
    icon: 'phone',
    label: { zh: '腾讯云短信 (插件)', en: 'Tencent Cloud SMS (plugin)' },
    desc: { zh: 'TC3 签名模板短信送达手机号（纯标准库，无 SDK）', en: 'TC3-signed template SMS to phones (pure stdlib, no SDK)' },
    fields: [
      { key: 'secret_id', type: 'text', required: true, label: { zh: 'SecretId', en: 'SecretId' } },
      { key: 'secret_key', type: 'secret', required: true, label: { zh: 'SecretKey', en: 'SecretKey' } },
      { key: 'sdk_app_id', type: 'text', required: true, label: { zh: 'SmsSdkAppId', en: 'SmsSdkAppId' }, placeholder: '1400000000' },
      { key: 'sign_name', type: 'text', required: true, label: { zh: '签名内容', en: 'Sign name' }, placeholder: 'MiBee' },
      { key: 'template_id', type: 'text', required: true, label: { zh: '模板 ID（第一参数=渲染正文）', en: 'Template ID (first param = rendered text)' } },
      { key: 'to', type: 'text', subLabel: { zh: '手机号', en: 'Phones' }, label: { zh: '手机号（逗号分隔）', en: 'Phones (comma-separated)' }, placeholder: '13800000000' },
      { key: 'region', type: 'text', label: { zh: '地域（默认 ap-guangzhou）', en: 'Region (default ap-guangzhou)' } },
      { key: 'daily_budget_events', type: 'number', label: { zh: '日预算事件数（可选，触顶跳过并记审计）', en: 'Daily budget in events (optional; skip + audit at the cap)' }, placeholder: '20' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  wechat_mp: {
    icon: 'message',
    label: { zh: '微信小程序订阅消息', en: 'WeChat mini-program subscribe message' },
    desc: { zh: '个人主体可达微信的官方路径；一次授权一条——只挂 critical 低频规则', en: 'The official personal-creator WeChat path; one authorization = one message — pair with critical low-frequency rules only' },
    fields: [
      { key: 'appid', type: 'text', required: true, label: { zh: '小程序 AppID', en: 'Mini-program AppID' } },
      { key: 'secret', type: 'secret', required: true, label: { zh: '小程序 Secret', en: 'Mini-program secret' } },
      { key: 'template_id', type: 'text', required: true, label: { zh: '模板 ID', en: 'Template ID' } },
      { key: 'touser', type: 'text', subLabel: { zh: 'OpenID', en: 'OpenID' }, label: { zh: '用户 OpenID（小程序侧收集）', en: 'User openid (collected by the mini program)' } },
      { key: 'page', type: 'text', label: { zh: '点击跳转页（可选）', en: 'Tap target page (optional)' }, placeholder: 'pages/alerts/alerts' },
      { key: 'data', type: 'textarea', required: true, label: { zh: '模板字段映射 JSON（占位符 ${title}/${body}/${content}/${severity}/${time}）', en: 'Template field map JSON (placeholders ${title}/${body}/${content}/${severity}/${time})' }, placeholder: '{"thing1":{"value":"${content}"}}' },
      { key: 'daily_budget_events', type: 'number', label: { zh: '日预算事件数（可选，触顶跳过并记审计）', en: 'Daily budget in events (optional; skip + audit at the cap)' }, placeholder: '10' },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  twilio_voice: {
    icon: 'phone',
    label: { zh: 'Twilio 语音电话', en: 'Twilio voice call' },
    desc: { zh: 'TwiML 播报标题+正文；付费，建议只挂升级链并配日预算', en: 'TwiML speaks title + body; paid — escalation chains only, with a daily budget' },
    fields: [
      { key: 'account_sid', type: 'text', required: true, label: { zh: 'Account SID', en: 'Account SID' }, placeholder: 'ACxxxxxxxx' },
      { key: 'auth_token', type: 'secret', required: true, label: { zh: 'Auth Token', en: 'Auth token' } },
      { key: 'from', type: 'text', required: true, label: { zh: '拨出号码 (E.164)', en: 'From (E.164)' }, placeholder: '+15000000000' },
      { key: 'to', type: 'text', subLabel: { zh: '接听号码 (E.164)', en: 'To (E.164)' }, label: { zh: '接听号码 (E.164)', en: 'To (E.164)' }, placeholder: '+8615000000000' },
      { key: 'daily_budget_events', type: 'number', label: { zh: '日预算事件数（可选，触顶跳过并记审计）', en: 'Daily budget in events (optional; skip + audit at the cap)' }, placeholder: '5' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方）', en: 'API base (optional)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },
  issue: {
    icon: 'link',
    label: { zh: 'GitHub/GitLab 开单', en: 'GitHub/GitLab issue' },
    desc: { zh: '故障自动开单，恢复自动注释并关单（dedup_key 配对）', en: 'Faults auto-file issues; recoveries comment + close them (dedup_key pairing)' },
    fields: [
      { key: 'provider', type: 'text', label: { zh: 'Provider（可选：github | gitlab，默认 github）', en: 'Provider (optional: github | gitlab, default github)' } },
      { key: 'repo', type: 'text', label: { zh: '仓库 owner/name（github 必填）', en: 'Repo owner/name (required for github)' }, placeholder: 'Mi-Bee-Studio/MiBeeBell' },
      { key: 'project_id', type: 'text', label: { zh: '项目 ID（gitlab 必填）', en: 'Project ID (required for gitlab)' } },
      { key: 'token', type: 'secret', required: true, label: { zh: '访问令牌（Bearer / PRIVATE-TOKEN）', en: 'Access token (Bearer / PRIVATE-TOKEN)' } },
      { key: 'labels', type: 'text', label: { zh: '标签（可选，逗号分隔）', en: 'Labels (optional, comma-separated)' }, placeholder: 'alert,ops' },
      { key: 'api_base', type: 'url', label: { zh: 'API 地址（可选，默认官方；自建 Gitea 等可覆盖）', en: 'API base (optional; override for self-hosted)' } },
      { key: 'proxy', type: 'url', label: { zh: '出站代理（可选）', en: 'Outbound proxy (optional)' } },
    ],
  },};

export function schemaFor(typeName) {
  return channelSchemas[typeName] || null;
}

// fieldLabel returns the field label, appending an unambiguous mode suffix
// for recipient fields (subLabel): broadcast channels require them, template
// channels leave them to each subscriber.
export function fieldLabel(f, lang = 'zh-CN', mode = 'broadcast') {
  const base = lang === 'en-US' ? f.label.en : f.label.zh;
  if (!f.subLabel) return base;
  const suffix = lang === 'en-US'
    ? { broadcast: ' (required for broadcast channel)', template: ' (optional in subscription template — each subscriber fills their own)' }
    : { broadcast: '（广播渠道必填）', template: '（订阅模板可留空，由订阅者各自填写）' };
  return base + suffix[mode === 'template' ? 'template' : 'broadcast'];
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
