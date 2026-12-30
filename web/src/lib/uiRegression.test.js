// Static regression guards for bugs found only in real-browser acceptance:
// - ToastHost shadowed the imported i18n `t` with the toast loop variable,
//   throwing "t is not a function" the moment any toast rendered (#146 follow-up).
// - History must use the shared per-notification AI truth helpers so a
//   notification without AI output can never claim "AI applied".
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';
import { describe, it, expect } from 'vitest';
import { channelSchemas } from './channelSchema.js';
import { friendlyMessage } from './api.js';
import { t } from './i18n.js';

const here = dirname(fileURLToPath(import.meta.url));
const src = (p) => readFileSync(resolve(here, '..', p), 'utf8');

describe('UI regression guards', () => {
  it('ToastHost does not shadow the i18n t() helper in its #each block', () => {
    const text = src('components/ToastHost.svelte');
    expect(text).not.toMatch(/\{#each\s+list\s+as\s+t\s*\(/);
    expect(text).toMatch(/\{#each\s+list\s+as\s+item\s*\(/);
    expect(text).toContain("aria-label={t(lang, 'close')}");
  });

  it('History uses shared aiStateOf/aiSummaryOf per-notification truth', () => {
    const text = src('pages/History.svelte');
    expect(text).toContain('aiStateOf');
    expect(text).toContain('aiSummaryOf');
    expect(text).not.toContain("aiStatusLine() ||");
  });

  it('Settings enables embedded L1 by default when turning the model on', () => {
    const text = src('pages/Settings.svelte');
    expect(text).toContain('ai.decision.embedded = true');
  });

  it('breaker knobs explain the 0 = default semantics', () => {
    const text = src('lib/i18n.js');
    expect(text).toContain('0 = 使用默认 3 次');
    expect(text).toContain('0 = 使用默认 60 秒');
    expect(text).not.toContain('熔断冷却（秒）');
    expect(text).not.toContain('今日 tier-2 用量');
  });

  it('copy never claims a restart is required (all settings apply hot)', () => {
    const text = src('lib/i18n.js');
    expect(text).not.toContain('保存后重启生效');
    expect(text).not.toContain('restart after save');
  });

  it('wizard exposes no internal rule name and has no duplicate skip/next actions', () => {
    const text = src('components/SetupWizard.svelte');
    expect(text).not.toContain("wizSkip");
    const i18nText = src('lib/i18n.js');
    expect(i18nText).not.toContain('已存在 setup-default');
    expect(i18nText).not.toContain('setup-default already exists');
  });

  it('severity values are shown as localized labels, never raw codes', () => {
    const hist = src('pages/History.svelte');
    expect(hist).not.toContain('>{sv}</button>');
    expect(hist).not.toContain("{pascal(ev, 'Severity') || '—'}");
    const rules = src('pages/Rules.svelte');
    expect(rules).not.toMatch(/<option value=\{sv\}>\{sv \|\|/);
    const subs = src('pages/Subscriptions.svelte');
    expect(subs).not.toMatch(/<option value=\{sv\}>\{sv \|\|/);
  });

  it('comparison headers do not claim AI enrichment when none was applied', () => {
    const text = src('lib/i18n.js');
    expect(text).not.toContain('处理后通知（含 AI 增强）');
    expect(text).not.toContain('compareTitle: \'原始输入 → 处理后输出（含 AI 增强）\'');
  });

  it('trace view localizes outcomes, gates, severities and delivery states', () => {
    const text = src('pages/History.svelte');
    expect(text).toContain('outcomeLabel');
    expect(text).toContain('gateLabel');
    expect(text).toContain('recipientLabel');
    expect(text).not.toContain("? 'pending'");
  });

  it('item cards wrap long descriptions instead of clipping under button nowrap', () => {
    // Real-browser acceptance caught the channel type picker cards carrying
    // the global button white-space: nowrap into their description text, so
    // long descriptions (ClawBot / QQBot / ...) spilled outside the card.
    const css = src('app.css');
    const card = css.match(/\.item-card\s*\{[^}]*\}/)?.[0] || '';
    expect(card).toContain('white-space: normal');
    const muted = css.match(/\.item-card\s+\.muted\s*\{[^}]*\}/)?.[0] || '';
    expect(muted).toContain('overflow-wrap: anywhere');
  });

  it('channel type picker groups by category with search', () => {
    const text = src('pages/Channels.svelte');
    expect(text).toContain('groupChannels');
    expect(text).toContain('pickTypeSearch');
    expect(text).toContain('pickTypeNoMatch');
    expect(text).toContain('pickQuery');
  });

  it('channel type picker categories fold/unfold, and search auto-expands matches', () => {
    const text = src('pages/Channels.svelte');
    expect(text).toContain('expandedCats');
    expect(text).toContain('toggleCat');
    expect(text).toContain('toggleAllCats');
    expect(text).toContain('aria-expanded={open}');
    expect(text).toContain('pickTypeExpandAll');
    expect(text).toContain('pickTypeCollapseAll');
    expect(text).toMatch(/searching\s*\|\|\s*!!expandedCats\[/);
    const css = src('app.css');
    expect(css).toContain('.cat-toggle');
  });

  it('ClawBot no-session send errors tell the user to message the bot first', () => {
    const raw = 'http 400: clawbot: no reply session for this openid -- the user must message the bot first (24h window)';
    const zh = friendlyMessage({ status: 502, message: raw }, 'zh-CN');
    expect(zh).toContain('发一条消息');
    expect(zh).not.toContain('稍后重试');
    const en = friendlyMessage({ status: 502, message: raw }, 'en-US');
    expect(en.toLowerCase()).toContain('message the bot');
    const expired = friendlyMessage({ status: 502, message: 'http 400: clawbot: reply window expired at 2026-12-29T00:00:00Z -- the user must message the bot again' }, 'zh-CN');
    expect(expired).toContain('发一条消息');
    const quota = friendlyMessage({ status: 502, message: 'http 400: clawbot: reply quota exhausted -- each inbound message grants about 10 replies' }, 'zh-CN');
    expect(quota).toContain('发一条消息');
  });

  it('ClawBot QR success tells the user to message the bot first', () => {
    const text = src('pages/Channels.svelte');
    expect(text).toContain('qrConfirmedClawHint');
    expect(t('zh-CN', 'qrConfirmedClawHint')).toContain('发一条消息');
    expect(t('en-US', 'qrConfirmedClawHint').toLowerCase()).toContain('message');
    expect(t('zh-CN', 'qrHintWechat')).toContain('发一条消息');
    expect(t('en-US', 'qrHintWechat').toLowerCase()).toContain('message');
  });

  it('clawbot/qqbot forms wire QR connect to the QR API contract', () => {
    const text = src('pages/Channels.svelte');
    expect(text).toContain('api.startChannelQR');
    expect(text).toContain('api.getChannelQR');
    expect(text).toContain('api.verifyChannelQR');
    expect(text).toContain('api.cancelChannelQR');
    expect(text).toContain('qr_image');
    expect(text).toContain('qrConnectWechat');
    expect(text).toContain('qrConnectQQ');
    expect(text).toContain('need_verifycode');
    const apiText = src('lib/api.js');
    expect(apiText).toContain("'/channels/qr/start'");
    expect(apiText).toContain('/channels/qr/${encodeURIComponent(id)}');
    expect(apiText).toContain('/verify');
  });

  it('ClawBot schema uses iLink fields with only bot_token required', () => {
    const req = channelSchemas.clawbot.fields.filter((f) => f.required).map((f) => f.key);
    expect(req).toEqual(['bot_token']);
    const keys = channelSchemas.clawbot.fields.map((f) => f.key);
    for (const k of ['bot_token', 'openid', 'baseurl', 'ilink_bot_id', 'ilink_user_id', 'session_ttl_hours', 'proxy']) {
      expect(keys, k).toContain(k);
    }
    expect(keys).not.toContain('app_id');
    expect(keys).not.toContain('secret');
  });

  it('QR connect and picker copy exists in both locales', () => {
    for (const key of [
      'pickTypeSearch', 'pickTypeNoMatch', 'chCatIm', 'chCatEnterprise', 'chCatPush', 'chCatPhone',
      'chCatEmail', 'chCatIncident', 'chCatIntegration', 'qrConnectWechat', 'qrConnectQQ', 'qrFlowHint',
      'qrTitleWechat', 'qrTitleQQ', 'qrHintWechat', 'qrHintQQ', 'qrStatusWait', 'qrStatusScaned',
      'qrStatusNeedCode', 'qrStatusConfirmed', 'qrStatusExpired', 'qrStatusBlocked', 'qrStatusError',
      'qrStatusCancelled', 'qrCodePlaceholder', 'qrSubmitCode', 'qrRefresh', 'qrNeedName', 'qrConfirmed',
      'qrConfirmedClawHint', 'qrStartFailed', 'qrLoading', 'pickTypeExpandAll', 'pickTypeCollapseAll',
    ]) {
      expect(t('zh-CN', key), `zh ${key}`).not.toBe(key);
      expect(t('en-US', key), `en ${key}`).not.toBe(key);
    }
  });
});