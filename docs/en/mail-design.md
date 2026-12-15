# Mail, both directions: multi-mailbox outbound + email ingest (#72)

[中文](../mail-design.md) | **English**

> Status: implemented (2026-12-15). Ask: outbound with multiple sender
> mailboxes (batch interval / per-recipient frequency / per-mailbox
> hour·day·month quotas); inbound triggered by designated senders/recipients.

## 1. Outbound — the SMTP account pool (smtp channel upgrade)

One `smtp` channel instance carries N sender mailboxes; **the legacy
single-mailbox config is fully compatible** (it parses to a one-account
pool).

```yaml
# UI: the smtp channel card's "Mailbox pool (JSON array)" field; the blob is
# encrypted at rest as one credential field
accounts_json: |
  [
    {"host":"smtp.a.com","port":"465","username":"u","password":"p","from":"bell@a.com",
     "limits":{"hour":10,"day":100,"month":1000},"min_interval_seconds":60},
    {"host":"smtp.b.com","from":"bell@b.com"}
  ]
per_recipient_per_hour: 3   # per-recipient hourly cap (pool-wide, 0 = off)
```

| mechanism | behavior |
|---|---|
| selection | round-robin, skipping mailboxes that are quota-capped or inside their batch interval |
| per-mailbox quotas | `limits.hour/day/month`: **calendar-bucket** counters (top of hour / local midnight / the 1st), store-backed — restarts do NOT reset them (the provider counts real sends) |
| batch interval | `min_interval_seconds`: minimum seconds between two sends from one mailbox (ESP throttling protection) |
| per-recipient frequency | `per_recipient_per_hour`: pool-wide; a capped recipient is dropped from the current send (the rest go out); all capped → explicit error (audit-visible) |
| quota cap | skip that mailbox, try the next; all capped → delivery fails with an explicit quota-capped error |
| failure refund | a failed send refunds its reserve — quota never burns on errors |

**Architecture constraint**: counter state lives outside the adapter
(channels.md iron rule: adapters don't touch the database). New interface
`bellapi.QuotaLimiter` (Allow/Refund/LastStamp/Stamp), store implementation
(`mail_quota` / `mail_stamp` tables, migration 012), wired in main via
`channel.SetMailQuota(db)`; unwired = unlimited (tests / existing deployments
unchanged). The same machinery generalizes to generic limits for paid
channels (twilio etc.) later.

## 2. Inbound — email as an ingest source (IMAP poll)

```yaml
ingest:
  email:                        # omit the whole section = email ingest off
    host: imap.example.com      # implicit TLS 993 (port overrides, e.g. 143)
    username: bell@example.com
    password: plain-or-enc:...  # enc: supported (same AES-GCM credential cipher)
    mailbox: INBOX
    poll_seconds: 60            # floor 30
    from_allowlist:             # designated senders (case-insensitive exact; empty = any)
      - alert@nvr.example.com
    to_match:                   # designated recipient addresses (catch-all inbox case; empty = any)
      - bell@example.com
    severity_prefix: true       # parse [CRIT]/【严重】 subject prefixes into severity (stripped from title)
    mark_seen: true             # handled mails get \Seen (default true)
    source: email               # event source label (default email)
```

- flow: UNSEEN search → FETCH (HEADER + TEXT + ENVELOPE) → filter → parse →
  event bus → the normal pipeline (rules / silences / channels / per-person
  subscriptions all apply)
- subject → title (RFC 2047 decoded, GBK/UTF-8); body prefers text/plain,
  falls back to tag-stripped HTML; 256KB body cap; attachments counted but ignored
- **dedup**: `Message-ID → dedup_key("email:<mid>")` — re-polls and
  server-side redeliveries never double an alert; mark_seen is the second line
- dependencies: `emersion/go-imap/v2` + `go-message/charset` (pure Go, no CGO)

## 3. Decision record

- **A pool inside the channel, not multiple channel instances**: quotas,
  rotation and per-recipient frequency are pool-level state invisible across
  instances; the single-mailbox path needs zero migration.
- **Calendar buckets, not rolling windows**: matches how mailbox/SMS
  providers report quota windows; operators can do the math in their head.
- **Store-backed, not in-memory**: reset-on-restart makes quotas meaningless
  (the ESP does not care that we restarted).
- **IMAP poll, not an SMTP receiver**: Bell must not (and can not, behind
  NAT) expose port 25 to public mail; IMAP is the zero-exposure-surface
  standard posture. IDLE can come later as an increment.
- **No token binding on the inbound side**: the mailbox itself is the
  credential (password in config); a fixed event source keeps audit simple.

## 4. Acceptance map

- [x] pool: quota counters survive restarts (store tests); a capped mailbox is skipped and the next one delivers (mailpool tests)
- [x] failure refund: failed sends don't burn quota (test)
- [x] per-recipient: capped recipient dropped, rest delivered; all capped → error (test)
- [x] inbound: allowlisted sender → event on the bus (unit test); non-allowlisted ignored; Message-ID dedup (implemented — real-mailbox acceptance is an operator item)
