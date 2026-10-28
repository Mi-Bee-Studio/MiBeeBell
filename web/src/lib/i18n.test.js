import { describe, it, expect } from 'vitest';
import { t, normalizeLang, availableLangs, keyDiff } from './i18n.js';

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
