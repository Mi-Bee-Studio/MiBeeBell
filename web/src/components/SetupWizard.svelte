<script>
  // First-run setup wizard: channel → rule → ingest token → live
  // end-to-end self-test alert. Idempotent on re-entry (#108): an existing
  // setup-default rule is updated instead of duplicated, existing broadcast
  // channels are preselected, and the seeded default token can drive the
  // self-test through /reveal without creating another token.
  import { onDestroy } from 'svelte';
  import { api, ingestWebhook, appBase, friendlyMessage, sevLabel } from '../lib/api.js';
  import { t } from '../lib/i18n.js';
  import { toast } from '../lib/toast.js';
  import { live } from '../lib/live.js';
  import { channelSchemas, schemaFor, fieldLabel } from '../lib/channelSchema.js';
  import {
    checklistFrom, ingestUrl, curlFor, testEvent, testEventRef, isTestNotification,
    wizardRuleBody, wizardChannelBody, missingChannelFields, wizardTokenBody,
    pickTestToken, findSetupRule, diagnoseText, TEST_POLL_DELAYS,
  } from '../lib/setupGuide.js';
  import Modal from './Modal.svelte';
  import Icon from './Icon.svelte';

  let { lang = 'zh-CN', onclose } = $props();

  const TYPES = Object.keys(channelSchemas);
  const STEP_KEYS = ['wizWelcome', 'wizStepChannel', 'wizStepRule', 'wizStepToken', 'wizFinish'];
  const SEVS = ['', 'info', 'warning', 'error', 'critical'];

  let step = $state(0);
  let channels = $state([]);
  let rules = $state([]);
  let tokens = $state([]);
  let stateLoaded = false;

  // channel step
  let chPicked = $state('');
  let chName = $state('');
  let chFields = $state({});
  let chSaving = $state(false);
  let chTesting = $state(false);
  let chTest = $state('');        // '' | 'ok' | 'fail:<msg>'
  let chJustSaved = $state('');   // channel name created/used this session

  // rule step
  let ruleSev = $state('');
  let rulePicks = $state([]);     // selected channel names
  let ruleSaving = $state(false);
  let ruleJustSaved = $state(false);
  let existingRule = $state(null);
  let ruleSnap = $state('');

  // token step
  let tokSource = $state('');
  let tokMulti = $state(['webhook']); // collision-free protocols (lit tags)
  let tokRobot = $state('');          // wecom ⊕ dingtalk radio, '' = none
  let tokSaving = $state(false);
  let tokCreated = $state('');    // full token — shown exactly once
  let tokRevealed = $state(null); // {token, protocols} resolved for an existing token
  let tokSnap = $state('');
  const MULTI_PROTOCOLS = ['webhook', 'alertmanager', 'grafana', 'pagerduty', 'simple', 'bark', 'feishu'];
  const ROBOT_PROTOCOLS = ['wecom', 'dingtalk'];

  function snapRule() { return JSON.stringify([ruleSev, [...rulePicks].sort()]); }
  function snapTok() { return JSON.stringify([tokSource.trim(), [...tokMulti].sort(), tokRobot]); }
  function broadcastChannels() {
    return channels.filter((c) => (c.Mode ?? 'broadcast') !== 'template');
  }

  function toggleWizProto(p) {
    tokMulti = tokMulti.includes(p)
      ? tokMulti.filter((x) => x !== p)
      : [...tokMulti, p];
  }

  // The seeded default token has no create moment, so its full URL comes
  // from the JWT-gated reveal endpoint.
  async function wizShowUrls(tk) {
    try {
      const r = await api.revealIngestToken(tk.id ?? tk.ID);
      tokRevealed = { token: r.token, protocols: tk.protocols?.length ? tk.protocols : [...MULTI_PROTOCOLS, ...ROBOT_PROTOCOLS] };
    } catch (e) { toast.bad(e.friendly || e.message); }
  }

  // finish step: the end-to-end test alert rides the real ingest →
  // pipeline → SSE loop; source_ref joins the event to the returning
  // notification (SSE preferred, notifications poll as fallback). On a
  // timeout the diagnosis endpoint names the gate that dropped it (#108).
  let testSeq = 0;
  let testState = $state('');     // '' | sending | waiting | ok | timeout | error
  let testErr = $state('');
  let testDiag = $state(null);
  let pollTimers = [];

  async function loadState() {
    try {
      const [c, r, tk] = await Promise.all([api.listChannels(), api.listRules(), api.listIngestTokens()]);
      channels = c.channels ?? [];
      rules = r.rules ?? [];
      tokens = tk.tokens ?? [];
      if (!stateLoaded) {
        stateLoaded = true;
        const sr = findSetupRule(rules);
        existingRule = sr;
        if (sr) {
          ruleSev = sr.Match?.severity_gte ?? '';
          rulePicks = [...(sr.Channels ?? [])];
        } else if (rulePicks.length === 0) {
          const names = broadcastChannels().map((x) => x.Name);
          if (names.length) rulePicks = names;
        }
        ruleSnap = snapRule();
        tokSnap = snapTok();
      }
    } catch (e) { toast.bad(e.friendly || e.message); }
  }
  loadState();

  function pickType(ty) {
    chPicked = ty;
    chName = ty; // default name = the type; untouched form stays "clean"
    chFields = Object.fromEntries((schemaFor(ty)?.fields ?? []).map((f) => [f.key, '']));
    chTest = '';
    chJustSaved = '';
  }

  // Re-entry: reuse an existing broadcast channel instead of creating a
  // duplicate (step 1 becomes a no-op that keeps the channel preselected).
  function useExistingChannel(name) {
    chPicked = '';
    chName = name;
    chJustSaved = name;
    chTest = '';
    if (!rulePicks.includes(name)) rulePicks = [...rulePicks, name];
  }

  let chMissing = $derived(missingChannelFields(schemaFor(chPicked), chFields));

  async function saveChannel() {
    if (chSaving || chMissing.length || !chName.trim()) return;
    chSaving = true;
    try {
      const name = chName.trim();
      await api.createChannel(wizardChannelBody({ name, type: chPicked, fields: chFields }));
      chJustSaved = name;
      if (!rulePicks.includes(name)) rulePicks = [...rulePicks, name];
      ruleSnap = snapRule();
      toast.ok(t(lang, 'channelSaved'));
      await loadState();
      await testChannel(name);
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { chSaving = false; }
  }

  async function testChannel(name) {
    chTesting = true;
    try {
      await api.testChannel(name);
      chTest = 'ok';
    } catch (e) {
      chTest = `fail:${e.friendly || friendlyMessage(e, lang)}`;
    } finally { chTesting = false; }
  }

  function togglePick(name) {
    rulePicks = rulePicks.includes(name) ? rulePicks.filter((n) => n !== name) : [...rulePicks, name];
  }

  async function saveRule() {
    if (ruleSaving || !rulePicks.length) return;
    ruleSaving = true;
    try {
      const body = wizardRuleBody({ channels: rulePicks, severity: ruleSev });
      const rid = existingRule?.ID ?? existingRule?.id;
      if (rid) {
        const upd = await api.updateRule(rid, body);
        existingRule = { ...body, ID: rid, ...(upd && typeof upd === 'object' ? upd : {}) };
        toast.ok(t(lang, 'wizRuleUpdated'));
      } else {
        const created = await api.createRule(body);
        existingRule = created ?? body;
        toast.ok(t(lang, 'ruleSaved'));
      }
      ruleJustSaved = true;
      ruleSnap = snapRule();
      await loadState();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { ruleSaving = false; }
  }

  async function saveToken() {
    if (tokSaving) return;
    tokSaving = true;
    try {
      const protocols = tokRobot ? [...tokMulti, tokRobot] : [...tokMulti];
      const r = await api.createIngestToken({ ...wizardTokenBody({ source: tokSource }), protocols });
      tokCreated = r.token ?? '';
      tokRevealed = null;
      tokSnap = snapTok();
      toast.ok(t(lang, 'saved'));
      await loadState();
    } catch (e) { toast.bad(e.friendly || e.message); }
    finally { tokSaving = false; }
  }

  // navigator.clipboard exists only in secure contexts; the self-hosted
  // deployment is plain http, where the optional chain threw on `.then` of
  // undefined. Fall back to the legacy execCommand path (synchronous — it
  // needs the click's user gesture) and report honestly.
  function copy(text) {
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(
        () => toast.ok(t(lang, 'copied')),
        () => toast.bad(t(lang, 'copyFail')),
      );
      return;
    }
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* deprecated but the only insecure-context path */ }
    ta.remove();
    if (ok) toast.ok(t(lang, 'copied'));
    else toast.bad(t(lang, 'copyFail'));
  }

  // Self-test needs any token + a broadcast channel + a rule. An existing
  // token (the seeded default in a fresh install) is revealed on demand —
  // no forced re-creation (#108).
  function testTokenCandidate() { return tokCreated ? null : pickTestToken(tokens); }
  function canTest() {
    return !!(tokCreated || testTokenCandidate()) && broadcastChannels().length > 0 && rules.length > 0;
  }
  async function resolveTestToken() {
    if (tokCreated) return tokCreated;
    const tk = testTokenCandidate();
    if (!tk) throw new Error(t(lang, 'wizNoToken'));
    const r = await api.revealIngestToken(tk.id ?? tk.ID);
    tokRevealed = { token: r.token, protocols: tk.protocols ?? [] };
    return r.token;
  }
  async function diagnoseTest() {
    try { testDiag = await api.setupDiagnose(testEventRef(testSeq)); } catch { testDiag = null; }
  }
  function markTestOk() {
    if (testState === 'ok') return;
    testState = 'ok';
    testDiag = null;
    api.putSetupStatus({ completed: true }).catch(() => {});
  }

  async function sendTest() {
    if (testState === 'sending' || testState === 'waiting') return;
    testSeq = 1000 + Math.floor(Math.random() * 9000);
    testState = 'sending';
    testErr = '';
    testDiag = null;
    try {
      const token = await resolveTestToken();
      await ingestWebhook(token, testEvent(testSeq, lang));
    } catch (e) {
      testState = 'error';
      testErr = e.friendly || friendlyMessage(e, lang);
      diagnoseTest();
      return;
    }
    testState = 'waiting';
    schedulePoll(0);
  }

  // SSE may be down (fresh tab, gateway hiccup): poll the notifications
  // list a few times (25s total) before declaring a timeout.
  function schedulePoll(i) {
    const delays = TEST_POLL_DELAYS;
    if (i >= delays.length) {
      if (testState === 'waiting') { testState = 'timeout'; diagnoseTest(); }
      return;
    }
    pollTimers.push(setTimeout(async () => {
      if (testState !== 'waiting') return;
      try {
        const r = await api.notifications('?limit=20');
        if ((r.notifications ?? []).some((n) => isTestNotification(n, testSeq))) { markTestOk(); return; }
      } catch { /* try the next round */ }
      schedulePoll(i + 1);
    }, delays[i]));
  }

  const offLive = live.subscribe((ev) => {
    if (ev.kind === 'notification' && testState === 'waiting' && isTestNotification(ev.data, testSeq)) {
      markTestOk();
    }
  });
  onDestroy(() => { offLive(); pollTimers.forEach(clearTimeout); });

  function next() { if (step < STEP_KEYS.length - 1) step += 1; }
  function back() { if (step > 0) step -= 1; }

  // Every step guards unsaved input (channel form, rule selector/channels,
  // token form) — closing the wizard asks before discarding anything.
  function dirty() {
    if (step === 1) {
      if (!chPicked) return false;
      if (chJustSaved) return false;
      return chName.trim() !== chPicked || Object.values(chFields).some((v) => v !== '');
    }
    if (step === 2) return snapRule() !== ruleSnap;
    if (step === 3) return snapTok() !== tokSnap;
    return false;
  }

  let finishItems = $derived([
    ...checklistFrom({
      channels, rules, tokens,
      notifications: testState === 'ok' ? [1] : [],
    }).slice(0, 3),
    { key: 'alert', done: testState === 'ok' },
  ]);
  let curlCmd = $derived(tokCreated ? curlFor(ingestUrl(tokCreated), testEvent(1, lang)) : '');

  // the universal hook URL for the wizard's reveal/copy rows
  function hookUrlOf(token) { return `${appBase()}hook/${encodeURIComponent(token)}`; }
</script>

<Modal title={t(lang, 'setupWizardTitle')} onclose={onclose} {dirty} {lang} wide={true}>
  <div class="wiz-steps" aria-hidden="true">
    {#each STEP_KEYS as k, i}
      {#if i > 0}<span class="wbar" class:done={i <= step}></span>{/if}
      <span class="wst" class:on={i === step} class:done={i < step}>
        {#if i === 0}<Icon name="bell" size={11} />{:else if i < step}<Icon name="check" size={11} />{:else}<span class="n">{i}</span>{/if}
        {t(lang, k)}
      </span>
    {/each}
  </div>

  {#if step === 0}
    <div class="wiz-hero">
      <div class="t">{t(lang, 'wizWelcomeTitle')}</div>
      <p class="d">{t(lang, 'wizWelcomeDesc')}</p>
    </div>
    <div class="wiz-cards">
      {#each [['antenna', 'wizStepChannel', 'wizCardChannelDesc'], ['route', 'wizStepRule', 'wizCardRuleDesc'], ['key', 'wizStepToken', 'wizCardTokenDesc']] as [ico, k, dk]}
        <div class="wiz-card">
          <Icon name={ico} size={18} />
          <div>
            <div class="nm">{t(lang, k)}</div>
            <div class="ds">{t(lang, dk)}</div>
          </div>
        </div>
      {/each}
    </div>

  {:else if step === 1}
    <p class="hint">{t(lang, 'wizChannelIntro')}</p>
    {#if channels.length > 0}
      <p class="hint" style="color:var(--ok)">
        <Icon name="check" size={12} /> {t(lang, 'wizChannelExists').replace('{n}', channels.length)}
      </p>
      {#if !chPicked && !chJustSaved}
        <div class="row" style="gap:6px;flex-wrap:wrap;margin:4px 0 10px">
          {#each broadcastChannels() as ch (ch.ID)}
            <button class="chip clickable" onclick={() => useExistingChannel(ch.Name)}>{ch.Name}</button>
          {/each}
        </div>
      {/if}
    {/if}
    {#if !chPicked}
      <div class="grid2" style="margin-top:6px">
        {#each TYPES as ty}
          {@const meta = channelSchemas[ty]}
          <button class="item-card wiz-type" style="text-align:left;cursor:pointer" onclick={() => pickType(ty)}>
            <div class="head">
              <div class="ico"><Icon name={meta.icon} size={18} /></div>
              <div class="ttl">
                <div class="nm">{lang === 'en-US' ? meta.label.en : meta.label.zh}</div>
                <div class="ty mono">{ty}</div>
              </div>
            </div>
            <div class="muted" style="font-size:12px">{lang === 'en-US' ? meta.desc.en : meta.desc.zh}</div>
          </button>
        {/each}
      </div>
    {:else if chJustSaved}
      <div class="wiz-card done" style="margin-top:10px">
        <span class="ok"><Icon name="check" size={16} /></span>
        <div>
          <div class="nm">{chJustSaved}</div>
          {#if !chTesting && chTest === ''}
            <div class="ds">{t(lang, 'wizUseExisting')}</div>
          {:else if chTesting}
            <div class="ds"><span class="spin"></span> {t(lang, 'loading')}</div>
          {:else if chTest === 'ok'}
            <div class="ds" style="color:var(--ok)">{t(lang, 'wizTestOk')}</div>
          {:else if chTest.startsWith('fail:')}
            <div class="ds" style="color:var(--warn)">{t(lang, 'wizTestFail')} — {chTest.slice(5)}</div>
            <button class="sm" style="margin-top:6px" onclick={() => testChannel(chJustSaved)} disabled={chTesting}>
              {t(lang, 'wizRetryTest')}
            </button>
          {/if}
        </div>
      </div>
      <button class="sm ghost" style="margin-top:10px" onclick={() => { chPicked = ''; chName = ''; chFields = {}; chTest = ''; chJustSaved = ''; }}>
        + {t(lang, 'wizBuildAnother')}
      </button>
    {:else}
      <button class="sm ghost" style="margin:4px 0 10px" onclick={() => { chPicked = ''; chTest = ''; }}>
        ← {t(lang, 'wizRepickType')}
      </button>
      <label class="lbl" for="wz-ch-name">{t(lang, 'wizChannelName')}<span class="req">*</span></label>
      <input id="wz-ch-name" bind:value={chName} placeholder="ops-ntfy" />
      {#each schemaFor(chPicked)?.fields ?? [] as f}
        <label class="lbl" for="wz-fld-{f.key}">{fieldLabel(f, lang, 'broadcast')}{#if f.required || f.subLabel}<span class="req">*</span>{/if}</label>
        {#if f.type === 'textarea'}
          <textarea id="wz-fld-{f.key}" class="code" rows="5" bind:value={chFields[f.key]}
            placeholder={f.placeholder ?? ''}></textarea>
        {:else}
          <input id="wz-fld-{f.key}"
            type={f.type === 'secret' ? 'password' : 'text'}
            bind:value={chFields[f.key]}
            placeholder={f.placeholder ?? ''}
            autocomplete="off"
          />
        {/if}
        {#if f.type === 'secret' && chFields[f.key] === '***'}<p class="hint">{t(lang, 'maskHint')}</p>{/if}
      {/each}
      <div class="row" style="margin-top:12px;gap:8px">
        <button class="primary" onclick={saveChannel} disabled={chSaving || chTesting || !!chMissing.length || !chName.trim()}>
          {chSaving || chTesting ? t(lang, 'loading') : t(lang, 'wizSaveTest')}
        </button>
        {#if chTesting}<span class="spin"></span>{/if}
      </div>
    {/if}

  {:else if step === 2}
    <p class="hint">{t(lang, 'wizRuleIntro')}</p>
    {#if rules.length > 0}
      <p class="hint" style="color:var(--ok)"><Icon name="check" size={12} /> {t(lang, 'wizRuleExists').replace('{n}', rules.length)}</p>
    {/if}
    {#if channels.length === 0}
      <p class="hint">{t(lang, 'noChannelsYet')}</p>
    {:else}
      <p class="lbl" id="lbl-wz-rule-ch" style="margin-top:10px">{t(lang, 'targetChannels')}</p>
      <div class="pick" role="group" aria-labelledby="lbl-wz-rule-ch">
        {#each broadcastChannels() as c (c.ID)}
          <label class="pk" class:on={rulePicks.includes(c.Name)}>
            <input type="checkbox" checked={rulePicks.includes(c.Name)} onchange={() => togglePick(c.Name)} />
            {c.Name}
          </label>
        {/each}
      </div>
      <label class="lbl" for="wz-sev" style="margin-top:12px">{t(lang, 'wizRuleSev')}</label>
      <select id="wz-sev" bind:value={ruleSev} style="max-width:200px">
        {#each SEVS as sv}
          <option value={sv}>{sv ? sevLabel(lang, sv) : `— (${t(lang, 'all')})`}</option>
        {/each}
      </select>
      <div class="row" style="margin-top:12px">
        {#if existingRule}<span class="hint" style="align-self:center">{t(lang, 'wizRuleUpdateHint')}</span>{/if}
        <button class="primary" onclick={saveRule} disabled={ruleSaving || !rulePicks.length}>
          {ruleSaving ? t(lang, 'loading') : existingRule ? t(lang, 'wizRuleUpdate') : t(lang, 'wizRuleCreate')}
        </button>
        {#if ruleJustSaved}<span class="hint" style="color:var(--ok);align-self:center"><Icon name="check" size={13} /> {existingRule ? t(lang, 'wizRuleUpdated') : t(lang, 'wizRuleCreated')}</span>{/if}
      </div>
    {/if}

  {:else if step === 3}
    <p class="hint">{t(lang, 'wizTokenIntro')}</p>
    {#if tokens.length > 0}
      <p class="hint" style="color:var(--ok)"><Icon name="check" size={12} /> {t(lang, 'wizTokenExists').replace('{n}', tokens.length)}</p>
      <div class="row" style="gap:6px;flex-wrap:wrap;align-items:center">
        {#each tokens as tk (tk.id)}
          <span class="chip mono">{tk.name} · {tk.token}</span>
          <button class="sm" onclick={() => wizShowUrls(tk)}><Icon name="link" size={11} /> {t(lang, 'showUrls')}</button>
        {/each}
      </div>
      {#if tokRevealed}
        <p class="hint" style="margin-top:10px"><Icon name="inbox" size={12} /> {t(lang, 'hookUrl')}</p>
        <div class="token-reveal">
          <code>{hookUrlOf(tokRevealed.token)}</code>
          <button class="sm" onclick={() => copy(hookUrlOf(tokRevealed.token))} aria-label={t(lang, 'wizCopy')}><Icon name="copy" size={13} /> {t(lang, 'wizCopy')}</button>
        </div>
      {/if}
    {/if}
    {#if !tokCreated}
      <label class="lbl" for="wz-src" style="margin-top:10px">{t(lang, 'wizTokenSource')}</label>
      <input id="wz-src" bind:value={tokSource} placeholder={t(lang, 'tokenSourcePh')} />
      {#if tokens.length}
        <div class="suggest-row">
          {#each [...new Set(tokens.map((x) => x.default_source || 'custom'))].slice(0, 6) as val (val)}
            <button type="button" class="chip pick-val mono" onclick={() => (tokSource = val)}>{val}</button>
          {/each}
        </div>
      {/if}
      <span class="lbl" style="display:block;margin-top:10px">{t(lang, 'protocols')}</span>
      <div class="pick" role="group" aria-label={t(lang, 'protocols')}>
        {#each MULTI_PROTOCOLS as p (p)}
          <label class="pk" class:on={tokMulti.includes(p)}>
            <input type="checkbox" checked={tokMulti.includes(p)} onchange={() => toggleWizProto(p)} />
            {p}
          </label>
        {/each}
      </div>
      <span class="lbl" style="display:block;margin-top:8px">{t(lang, 'robotProtocols')}</span>
      <div class="row" role="radiogroup" aria-label={t(lang, 'robotProtocols')} style="gap:14px;margin:4px 0 0">
        {#each ['', ...ROBOT_PROTOCOLS] as p (p)}
          <label class="lbl" style="margin:0;display:inline-flex;align-items:center;gap:6px;cursor:pointer">
            <input type="radio" name="wiz-robot-proto" checked={tokRobot === p} onchange={() => (tokRobot = p)} />
            <span class="mono">{p === '' ? t(lang, 'robotNone') : p}</span>
          </label>
        {/each}
      </div>
      <div class="row" style="margin-top:12px">
        <button class="primary" onclick={saveToken} disabled={tokSaving}>{tokSaving ? t(lang, 'loading') : t(lang, 'wizTokenCreate')}</button>
      </div>
    {:else}
      <p class="hint" style="color:var(--warn);margin-top:12px"><Icon name="alert" size={13} /> {t(lang, 'wizTokenOnce')}</p>
      <div class="token-reveal">
        <code>{tokCreated}</code>
        <button class="sm" onclick={() => copy(tokCreated)} aria-label={t(lang, 'wizCopy')}><Icon name="copy" size={13} /> {t(lang, 'wizCopy')}</button>
      </div>
      <p class="hint" style="margin-top:12px"><Icon name="inbox" size={12} /> {t(lang, 'hookUrl')}</p>
      <div class="token-reveal">
        <code>{hookUrlOf(tokCreated)}</code>
        <button class="sm" onclick={() => copy(hookUrlOf(tokCreated))} aria-label={t(lang, 'wizCopy')}><Icon name="copy" size={13} /> {t(lang, 'wizCopy')}</button>
      </div>
      <p class="hint" style="margin-top:12px">{t(lang, 'wizCurlHint')}</p>
      <div class="token-reveal">
        <code>{curlCmd}</code>
        <button class="sm" onclick={() => copy(curlCmd)} aria-label={t(lang, 'wizCopy')}><Icon name="copy" size={13} /> {t(lang, 'wizCopy')}</button>
      </div>
      <p class="hint">{t(lang, 'wizTokenMore')}</p>
    {/if}

  {:else}
    <div class="t" style="font-weight:600;margin-bottom:8px">{t(lang, 'wizFinishTitle')}</div>
    <div class="wiz-cards">
      {#each finishItems as it}
        <div class="wiz-card" class:done={it.done}>
          {#if it.done}<span class="ok"><Icon name="check" size={15} /></span>{:else}<span class="pend"><Icon name={it.key === 'channel' ? 'antenna' : it.key === 'rule' ? 'route' : it.key === 'token' ? 'key' : 'bell'} size={15} /></span>{/if}
          <div>
            <div class="nm">{t(lang, `setupItem${it.key[0].toUpperCase()}${it.key.slice(1)}`)}</div>
            <div class="ds">{t(lang, it.done ? 'wizItemDone' : 'wizItemPending')}</div>
          </div>
        </div>
      {/each}
    </div>

    {#if canTest()}
      <div class="row" style="margin-top:14px;gap:10px;align-items:center">
        {#if testState === ''}
          <button class="primary" onclick={sendTest}><Icon name="send" size={13} /> {t(lang, 'wizSendTest')}</button>
        {:else if testState === 'sending' || testState === 'waiting'}
          <span class="spin"></span>
          <span class="hint">{testState === 'sending' ? t(lang, 'wizTestSending') : t(lang, 'wizTestWaiting')}</span>
        {:else if testState === 'ok'}
          <span class="hint" style="color:var(--ok)"><Icon name="check" size={14} /> {t(lang, 'wizTestArrived')}</span>
          <button class="primary" onclick={onclose}>{t(lang, 'wizEnter')}</button>
        {:else if testState === 'timeout'}
          <span class="hint" style="color:var(--warn)"><Icon name="alert" size={14} /> {t(lang, 'wizTestTimeout')}</span>
          <button class="sm" onclick={sendTest}>{t(lang, 'wizRetryTest')}</button>
        {:else}
          <span class="hint" style="color:var(--bad)">{testErr}</span>
          <button class="sm" onclick={sendTest}>{t(lang, 'wizRetryTest')}</button>
        {/if}
      </div>
      {#if testDiag && (testState === 'timeout' || testState === 'error')}
        <p class="hint" role="status" style="color:var(--warn);margin-top:6px">{diagnoseText(testDiag, lang)}</p>
      {/if}
    {:else}
      <p class="hint" style="margin-top:12px">{t(lang, 'wizTestNeedAll')}</p>
    {/if}
  {/if}

  {#snippet footer()}
    <button onclick={back} disabled={step === 0}>← {t(lang, 'wizBack')}</button>
    {#if step === 0}
      <button onclick={onclose}>{t(lang, 'wizLater')}</button>
      <button class="primary" onclick={next}>{t(lang, 'wizStart')}</button>
    {:else if step < STEP_KEYS.length - 1}
      <button class="primary" onclick={next}>{t(lang, 'wizNext')} →</button>
    {:else}
      <button class="primary" onclick={onclose}>{t(lang, 'wizDone')}</button>
    {/if}
  {/snippet}
</Modal>
