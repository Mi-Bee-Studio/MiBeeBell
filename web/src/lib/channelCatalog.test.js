import { describe, it, expect } from 'vitest';
import { channelSchemas } from './channelSchema.js';
import { channelCategories, groupChannels } from './channelCatalog.js';

const CATEGORY_IDS = ['im', 'enterprise', 'push', 'phone', 'email', 'incident', 'integration'];

function matches(it, q) {
  const hay = [
    it.type,
    it.schema.label.zh,
    it.schema.label.en,
    it.schema.desc.zh,
    it.schema.desc.en,
  ].join(' ').toLowerCase();
  return hay.includes(q.toLowerCase());
}

describe('channelCatalog categories', () => {
  it('keeps the fixed category order', () => {
    expect(channelCategories.map((c) => c.id)).toEqual(CATEGORY_IDS);
  });

  it('covers every channel schema type exactly once with no unknown types', () => {
    const declared = channelCategories.flatMap((c) => c.types);
    expect(new Set(declared).size).toBe(declared.length);
    expect(declared.slice().sort()).toEqual(Object.keys(channelSchemas).sort());
  });

  it('every category has non-empty bilingual labels', () => {
    for (const cat of channelCategories) {
      expect(cat.label.zh.length).toBeGreaterThan(0);
      expect(cat.label.en.length).toBeGreaterThan(0);
    }
  });
});

describe('groupChannels', () => {
  it('returns all categories in fixed order for an empty query', () => {
    for (const q of ['', '   ', undefined, null]) {
      const groups = groupChannels(channelSchemas, q);
      expect(groups.map((g) => g.id)).toEqual(CATEGORY_IDS);
      const total = groups.reduce((n, g) => n + g.items.length, 0);
      expect(total).toBe(Object.keys(channelSchemas).length);
      expect(groups.every((g) => g.items.length > 0)).toBe(true);
    }
  });

  it('items carry type and schema', () => {
    const groups = groupChannels(channelSchemas, '');
    const items = groups.flatMap((g) => g.items);
    const smtp = items.find((it) => it.type === 'smtp');
    expect(smtp.schema).toBe(channelSchemas.smtp);
    expect(groups.find((g) => g.id === 'email').items.map((i) => i.type)).toEqual(['smtp']);
  });

  it('matches type case-insensitively', () => {
    const groups = groupChannels(channelSchemas, 'CLAW');
    expect(groups.map((g) => g.id)).toEqual(['im']);
    expect(groups[0].items.map((i) => i.type)).toEqual(['clawbot']);
  });

  it('matches zh and en labels/descriptions', () => {
    const zh = groupChannels(channelSchemas, '微信').flatMap((g) => g.items.map((i) => i.type));
    expect(zh).toContain('clawbot');
    expect(zh).toContain('wechat_mp');
    const en = groupChannels(channelSchemas, 'WeChat').flatMap((g) => g.items.map((i) => i.type));
    expect(en).toContain('clawbot');
    expect(en).toContain('wechat_mp');
    const zhDesc = groupChannels(channelSchemas, '腾讯云短信').flatMap((g) => g.items.map((i) => i.type));
    expect(zhDesc).toEqual(['sms_tencent']);
  });

  it('filters across categories while preserving fixed order and dropping empty groups', () => {
    const q = 'push';
    const groups = groupChannels(channelSchemas, q);
    expect(groups.length).toBeGreaterThan(0);
    const order = groups.map((g) => CATEGORY_IDS.indexOf(g.id));
    expect(order).toEqual(order.slice().sort((a, b) => a - b));
    expect(groups.every((g) => g.items.length > 0)).toBe(true);
    expect(groups.some((g) => g.id === 'push' && g.items.some((i) => i.type === 'pushover'))).toBe(true);
    for (const g of groups) {
      for (const it of g.items) expect(matches(it, q), it.type).toBe(true);
    }
  });

  it('returns [] when nothing matches', () => {
    expect(groupChannels(channelSchemas, 'zzz-no-such-channel')).toEqual([]);
  });
});
