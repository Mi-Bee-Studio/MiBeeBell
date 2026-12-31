// Channel type catalog: fixed category order + search for the type picker.
// Covers every entry in channelSchemas exactly once (guarded by
// channelCatalog.test.js).

export const channelCategories = [
  {
    id: 'im',
    label: { zh: '即时通讯', en: 'Messaging' },
    types: [
      'wecom_robot', 'dingtalk_robot', 'feishu_robot', 'qqbot', 'clawbot',
      'telegram', 'slack_webhook', 'discord_webhook', 'line', 'matrix', 'wechat_mp',
    ],
  },
  {
    id: 'enterprise',
    label: { zh: '企业应用', en: 'Enterprise apps' },
    types: ['wecom_app', 'dingtalk_app', 'feishu_app'],
  },
  {
    id: 'push',
    label: { zh: '移动推送', en: 'Push notifications' },
    types: ['bark', 'ntfy', 'pushover', 'gotify', 'home_assistant', 'apprise_api'],
  },
  {
    id: 'phone',
    label: { zh: '短信与语音', en: 'SMS & voice' },
    types: ['sms_aliyun', 'sms_tencent', 'twilio', 'twilio_voice'],
  },
  {
    id: 'email',
    label: { zh: '邮件', en: 'Email' },
    types: ['smtp'],
  },
  {
    id: 'incident',
    label: { zh: '值班与工单', en: 'On-call & issues' },
    types: ['pagerduty', 'opsgenie', 'issue'],
  },
  {
    id: 'integration',
    label: { zh: '通用集成', en: 'Integrations' },
    types: ['webhook', 'mqtt_out', 'bell-forward'],
  },
];

function matchesQuery(type, schema, q) {
  const haystack = [
    type,
    schema?.label?.zh,
    schema?.label?.en,
    schema?.desc?.zh,
    schema?.desc?.en,
  ];
  return haystack.some((v) => typeof v === 'string' && v.toLowerCase().includes(q));
}

// groupChannels returns categories in the fixed order with only matching
// items. Empty/missing query returns every category. Empty categories are
// dropped.
export function groupChannels(schemas, query) {
  const q = typeof query === 'string' ? query.trim().toLowerCase() : '';
  const out = [];
  for (const cat of channelCategories) {
    const items = [];
    for (const type of cat.types) {
      const schema = schemas?.[type];
      if (!schema) continue;
      if (q && !matchesQuery(type, schema, q)) continue;
      items.push({ type, schema });
    }
    if (items.length) out.push({ ...cat, items });
  }
  return out;
}
