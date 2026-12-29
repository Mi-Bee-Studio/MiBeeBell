// Static regression guards for bugs found only in real-browser acceptance:
// - ToastHost shadowed the imported i18n `t` with the toast loop variable,
//   throwing "t is not a function" the moment any toast rendered (#146 follow-up).
// - History must use the shared per-notification AI truth helpers so a
//   notification without AI output can never claim "AI applied".
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';
import { describe, it, expect } from 'vitest';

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
});