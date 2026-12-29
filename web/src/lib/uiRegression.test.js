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

  it('trace view localizes outcomes, gates, severities and delivery states', () => {
    const text = src('pages/History.svelte');
    expect(text).toContain('outcomeLabel');
    expect(text).toContain('gateLabel');
    expect(text).toContain('recipientLabel');
    expect(text).not.toContain("? 'pending'");
  });
});