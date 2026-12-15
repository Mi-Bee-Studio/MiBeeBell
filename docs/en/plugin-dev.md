# Plugin development spec (#73)

[中文](../plugin-dev.md) | **English**

> Status: v1 (2026-12-15). Pilot plugin: `sms_aliyun` (Aliyun SMS) — the
> living sample built end-to-end on this spec.

## 0. Design stance

- **In-process, compile-time plugins**: a plugin is a Go package inside the
  repository that follows the contract and registers into the type
  registry. This preserves the two release iron rules: single binary +
  `CGO_ENABLED=0`. Out-of-process plugins / .so loading are explicitly
  **not supported**; long-tail HTTP APIs are covered by the generic webhook
  channel.
- **One channel, one file**: channels.md iron rule 3 — a platform policy
  change kills one adapter only.
- **Versioned contract**: a plugin declares `api_version`; a mismatch with
  `bellapi.APIVersion` refuses registration (a clear failure at
  registration, not silently changed behavior after a dependency bump).

## 1. Layout and registration

```
internal/channel/<family>.go     // one plugin family per file (sms_channels.go)
internal/plugin/plugin.go        // manifest registration (validates api_version/kind)
internal/plugintest/             // conformance kit (see §4)
```

Register the pair in init() (manifest + factory = one plugin; either alone
fails the build path):

```go
func init() {
	manifest := plugin.Manifest{
		Name:         "sms_aliyun",                  // type identifier (the channel config's type)
		Kind:         "channel",
		Version:      "1.0.0",                       // the plugin's own semver
		APIVersion:   bellapi.APIVersion,            // contract version
		SecretFields: []string{"access_key_id", "access_key_secret"},
		Docs:         "docs/en/plugin-dev.md",
		Summary:      "Aliyun SMS: SendSms template messages to phone numbers",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("sms_aliyun", buildAliyunSMS)          // channel.Register
	RegisterRecipientKeys("sms_aliyun", "to")       // only for channels with a per-person field (recipients.go semantics)
}
```

## 2. Interface contract (bellapi.APIVersion = 1)

```go
type Channel interface {
	Name() string
	Send(ctx context.Context, msg bellapi.RenderedMessage) error
	RateLimit() (burst int, window time.Duration)
}
```

Iron rules (violating any = conformance failure):

1. **No retries**: return an error on failure; exponential backoff is the
   dispatcher's uniform job. 4xx config-class errors are returned too
   (audit-visible, never silently dropped).
2. **No goroutines, no database**: the adapter only turns a rendered
   message into a platform API call; state needs go through injected
   interfaces (e.g. `bellapi.QuotaLimiter`), never the store directly.
3. **No credentials in error strings**: delivery records and audit logs are
   readable by everyone — access keys/tokens/passwords never appear in
   errors.
4. **Recovery semantics**: `msg.Resolved=true` is a recovery — never
   deliver it as a fresh fault (no urgent priority; incident channels
   close by DedupKey instead of triggering).
5. **Honest rate-limit declaration**: `RateLimit()` reports the platform's
   official limit with a safety margin (official 20/min → declare 18/60s).

## 3. Config surface

- The factory receives `map[string]string` (flat); lists are pipe/comma
  separated (`to`); structured arrays use a JSON field (like smtp
  `accounts_json`).
- Credential fields: declared in the manifest's `SecretFields` + encrypted
  at rest via `internal/secret.SensitiveKeys` + UI card `type: 'secret'` —
  all three stay consistent.
- `api_base` override (self-hosted / proxy gateway / test injection) and
  `proxy` outbound proxy (`newHTTPClient`) are mandatory support.

## 4. Acceptance bar (plugintest)

**A plugin without a conformance test does not merge.**

```go
func TestMyPluginConformance(t *testing.T) {
	plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "sms_aliyun",
		Config:      myConfig(),            // realistic config shape
		APIBaseKey:  "api_base",            // the kit injects the httptest URL
		Credentials: []string{akID, secret}, // asserted absent from error strings
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Code":"OK"}`))
		},
		Message: testMessage(),
	})
}
```

The kit asserts: build succeeds; `RateLimit()` is positive; a healthy API
delivers; 5xx/4xx both surface as errors (with no credential leak).
Signed-request plugins **must additionally** add a server-side signature
recomputation test (see `sms_channels_test.go TestAliyunSMSSignature` —
recompute the signature from the received parameters with an independent
implementation on the test side).

## 5. Documentation requirements

- a row in the `docs/channels.md` table (rate limit + credential fields);
- a UI card in `web/src/lib/channelSchema.js`;
- the channel list count updated in the user guide;
- new patterns backfilled into this file's pilot section.

## 6. Pilot: Aliyun SMS (sms_aliyun)

- API: Dysmsapi SendSms (RPC-style signed GET, HMAC-SHA1, pure Go, no SDK);
- config: `access_key_id` / `access_key_secret` (encrypted) / `sign_name` /
  `template_code` / `to` (phone numbers, pipe or comma separated, E.164
  supported) / `content_var` (template variable, default `content`) /
  `region` / `api_base` / `proxy`;
- template convention: put a `${content}` variable in your template — Bell
  fills it with the rendered title + body (500-char truncation; recoveries
  get a 【已恢复】prefix automatically);
- rate-limit declaration 30/min; errors pass through only the API's own
  Code/Message (e.g. `isv.BUSINESS_LIMIT_CONTROL` throttling);
- tests: full conformance + server-side signature recomputation + business
  code errors + E.164 + missing-config failures.

Further providers (Tencent Cloud / Huawei SMS) extend the same way: their
own file, their own manifest, the same conformance kit.
