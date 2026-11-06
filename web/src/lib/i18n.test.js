import { describe, it, expect } from 'vitest';
import { t, tf, normalizeLang, availableLangs, keyDiff } from './i18n.js';

describe('i18n', () => {
  it('normalizes unknown langs to zh-CN', () => {
    expect(normalizeLang('fr')).toBe('zh-CN');
    expect(normalizeLang('en-US')).toBe('en-US');
  });
  it('translates keys and falls back to the key', () => {
    expect(t('zh-CN', 'login')).toBe('登录');
    expect(t('en-US', 'login')).toBe('Login');
    expect(t('zh-CN', '__missing__')).toBe('__missing__');
  });
  it('exposes both locales', () => {
    expect(availableLangs().sort()).toEqual(['en-US', 'zh-CN']);
  });
  it('keeps zh/en key parity (no orphan keys)', () => {
    const diff = keyDiff();
    expect(diff.onlyZh, `zh-only: ${diff.onlyZh}`).toEqual([]);
    expect(diff.onlyEn, `en-only: ${diff.onlyEn}`).toEqual([]);
  });
});

describe('tf', () => {
  it('fills {name} placeholders and keeps unknown ones visible', () => {
    expect(tf('zh-CN', 'previewSilence', { n: 500, m: 3 })).toBe('近期 500 条事件中有 3 条会被这条静默拦下');
    expect(tf('en-US', 'previewSilence', { n: 500 })).toBe('{m} of the last 500 events would be silenced');
    expect(tf('en-US', '__missing__', { n: 1 })).toBe('__missing__');
  });
});
