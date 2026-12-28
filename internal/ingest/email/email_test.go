package email

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/eventbus"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func testCfg() config.EmailIngest {
	return config.EmailIngest{
		Host: "imap.example.com", Username: "bell@example.com", Password: "pw",
	}
}

func TestNewValidation(t *testing.T) {
	bus := &fakeBus{}
	_, err := New(config.EmailIngest{Host: "h"}, nil, bus, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "required")

	_, err = New(testCfg(), nil, bus, nil)
	require.NoError(t, err)
}

func TestDefaults(t *testing.T) {
	p, err := New(testCfg(), nil, &fakeBus{}, nil)
	require.NoError(t, err)
	assert.Equal(t, 993, p.Port(), "port 0 = implicit TLS 993")
	assert.Equal(t, 60, p.PollSeconds(), "default poll 60s")
	assert.True(t, p.MarkSeen(), "mark seen defaults true")
	assert.Equal(t, "email", p.source, "default source label")
	assert.Equal(t, "INBOX", p.cfg.Mailbox)

	p, err = New(config.EmailIngest{Host: "h", Username: "u", Password: "p",
		Port: 143, PollSeconds: 10, Source: "mail-ingest"}, nil, &fakeBus{}, nil)
	require.NoError(t, err)
	assert.Equal(t, 143, p.Port())
	assert.Equal(t, 30, p.PollSeconds(), "floor 30s")
	assert.Equal(t, "mail-ingest", p.source)
}

func TestNewEncPassword(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := secret.FromBase64(base64.StdEncoding.EncodeToString(key))
	require.NoError(t, err)

	enc := cipher.Encrypt("imap-pass")
	p, err := New(config.EmailIngest{Host: "h", Username: "u", Password: enc}, cipher, &fakeBus{}, nil)
	require.NoError(t, err)
	assert.Equal(t, "imap-pass", p.cfg.Password, "enc: password resolved at construction")

	_, err = New(config.EmailIngest{Host: "h", Username: "u", Password: "enc:zzzz"}, nil, &fakeBus{}, nil)
	require.Error(t, err, "ciphertext without a cipher is an error")
}

func TestMatches(t *testing.T) {
	env := &imap.Envelope{
		From: []imap.Address{{Mailbox: "ALERT", Host: "Source.com"}},
		To:   []imap.Address{{Mailbox: "bell", Host: "example.com"}, {Mailbox: "other", Host: "example.com"}},
	}

	// no allowlists → everything matches
	p := mustPoller(t, config.EmailIngest{})
	assert.True(t, p.matches(env))

	// from_allowlist hit (case-insensitive)
	p = mustPoller(t, config.EmailIngest{FromAllowlist: []string{"alert@source.com"}})
	assert.True(t, p.matches(env))

	// from_allowlist miss
	p = mustPoller(t, config.EmailIngest{FromAllowlist: []string{"nope@source.com"}})
	assert.False(t, p.matches(env))

	// to_match hit (any envelope recipient)
	p = mustPoller(t, config.EmailIngest{ToMatch: []string{"other@example.com"}})
	assert.True(t, p.matches(env))

	// to_match miss
	p = mustPoller(t, config.EmailIngest{ToMatch: []string{"nobody@example.com"}})
	assert.False(t, p.matches(env))

	// both: from must hit AND to must hit
	p = mustPoller(t, config.EmailIngest{
		FromAllowlist: []string{"alert@source.com"},
		ToMatch:       []string{"bell@example.com"},
	})
	assert.True(t, p.matches(env))
	p = mustPoller(t, config.EmailIngest{
		FromAllowlist: []string{"alert@source.com"},
		ToMatch:       []string{"nobody@example.com"},
	})
	assert.False(t, p.matches(env))
}

func TestParseSeverityPrefix(t *testing.T) {
	sev, rest, ok := parseSeverityPrefix("[CRIT] disk full on /data")
	assert.True(t, ok)
	assert.Equal(t, bellapi.SeverityCritical, sev)
	assert.Equal(t, "disk full on /data", rest)

	sev, rest, ok = parseSeverityPrefix("【错误】NVR-01 离线")
	assert.True(t, ok)
	assert.Equal(t, bellapi.SeverityError, sev)
	assert.Equal(t, "NVR-01 离线", rest)

	_, _, ok = parseSeverityPrefix("weekly report")
	assert.False(t, ok)
}

func TestDecodeSubject(t *testing.T) {
	// RFC 2047 base64 of 客厅摄像头离线
	enc := base64.StdEncoding.EncodeToString([]byte("客厅摄像头离线"))
	got := decodeSubject("=?utf-8?B?" + enc + "?=")
	assert.Equal(t, "客厅摄像头离线", got)
	assert.Equal(t, "plain subject", decodeSubject("plain subject"))
}

func TestExtractText(t *testing.T) {
	// simple non-MIME body
	got := extractText(nil, []byte("plain body"))
	assert.Equal(t, "plain body", got)

	// multipart with text/plain preferred over text/html
	header := []byte("Content-Type: multipart/alternative; boundary=XX\r\n\r\n")
	body := []byte("--XX\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nplain wins\r\n" +
		"--XX\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>html fallback</p>\r\n--XX--\r\n")
	assert.Equal(t, "plain wins", extractText(header, body))

	// html-only multipart → tag-stripped fallback
	body = []byte("--XX\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<h1>alert</h1> <b>body</b>\r\n--XX--\r\n")
	assert.Equal(t, "alert body", extractText(header, body))

	// gbk charset body decodes (日 through gbk = 0xC8 0xD5)
	gbkHeader := []byte("Content-Type: text/plain; charset=gbk\r\n\r\n")
	assert.Equal(t, "日", extractText(gbkHeader, []byte{0xC8, 0xD5}))
}

// ── helpers ─────────────────────────────────────────────────────────────

type fakeBus struct {
	events int
	last   *bellapi.Event
}

func (b *fakeBus) Publish(e *bellapi.Event) { b.events++; b.last = e }

// handleMail end-to-end: filters, decodes, dedups and publishes.
func TestHandleMail(t *testing.T) {
	bus := &fakeBus{}
	p, err := New(config.EmailIngest{
		Host: "h", Username: "u", Password: "p",
		SeverityPrefix: true, Source: "mail",
		FromAllowlist: []string{"alert@src.com"},
	}, nil, bus, nil)
	require.NoError(t, err)

	enc := base64.StdEncoding.EncodeToString([]byte("【错误】磁盘满了"))
	m := &imapclient.FetchMessageBuffer{
		UID: 7,
		Envelope: &imap.Envelope{
			Subject:   "=?utf-8?B?" + enc + "?=",
			From:      []imap.Address{{Mailbox: "alert", Host: "src.com"}},
			To:        []imap.Address{{Mailbox: "bell", Host: "example.com"}},
			MessageID: "<abc@src.com>",
		},
		BodySection: []imapclient.FetchBodySectionBuffer{
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader},
				Bytes: []byte("Content-Type: text/plain; charset=utf-8\r\n\r\n")},
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierText},
				Bytes: []byte("disk usage 97%")},
		},
	}
	p.handleMail(m)
	require.Equal(t, 1, bus.events)
	ev := bus.last
	require.NotNil(t, ev)
	assert.Equal(t, "mail", ev.Source)
	assert.Equal(t, "alert@src.com", ev.SourceRef)
	assert.Equal(t, bellapi.SeverityError, ev.Severity, "subject prefix parsed into severity")
	assert.Equal(t, "磁盘满了", ev.Title, "prefix stripped, RFC 2047 decoded")
	assert.Contains(t, ev.Body, "disk usage 97%")
	assert.Equal(t, "email:<abc@src.com>", ev.DedupKey, "Message-ID doubles as dedup key")

	// non-allowlisted sender is filtered before publishing
	m2 := &imapclient.FetchMessageBuffer{
		UID: 8,
		Envelope: &imap.Envelope{
			Subject: "spam",
			From:    []imap.Address{{Mailbox: "other", Host: "src.com"}},
		},
	}
	p.handleMail(m2)
	assert.Equal(t, 1, bus.events, "filtered mail publishes nothing")
}

func mustPoller(t *testing.T, extra config.EmailIngest) *Poller {
	t.Helper()
	cfg := testCfg()
	cfg.FromAllowlist = extra.FromAllowlist
	cfg.ToMatch = extra.ToMatch
	p, err := New(cfg, nil, &fakeBus{}, nil)
	require.NoError(t, err)
	return p
}

// fakeSource is an in-memory mailSource for the pollFrom tests.
type fakeSource struct {
	set      imap.SeqSet
	msgs     []*imapclient.FetchMessageBuffer
	fetchN   int
	seenSets []imap.SeqSet
	err      error
}

func (f *fakeSource) searchUnseen() (imap.SeqSet, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.set, nil
}

func (f *fakeSource) fetch(set imap.SeqSet) ([]*imapclient.FetchMessageBuffer, error) {
	f.fetchN++
	return f.msgs, nil
}

func (f *fakeSource) markSeen(set imap.SeqSet) error {
	f.seenSets = append(f.seenSets, set)
	return nil
}

func testMail(seq uint32, from, subject, messageID string) *imapclient.FetchMessageBuffer {
	enc := base64.StdEncoding.EncodeToString([]byte(subject))
	parts := strings.SplitN(from, "@", 2)
	return &imapclient.FetchMessageBuffer{
		SeqNum: seq,
		Envelope: &imap.Envelope{
			Subject:   "=?utf-8?B?" + enc + "?=", // the poller decodes RFC 2047
			From:      []imap.Address{{Mailbox: parts[0], Host: parts[1]}},
			MessageID: messageID,
		},
		BodySection: []imapclient.FetchBodySectionBuffer{
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader},
				Bytes: []byte("Content-Type: text/plain; charset=utf-8\r\n\r\n")},
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierText},
				Bytes: []byte("body text")},
		},
	}
}

// pollFrom: allowlisted mail publishes, filtered mail does not, both are
// marked \Seen.
func TestPollFromFiltersAndMarks(t *testing.T) {
	bus := &fakeBus{}
	p, err := New(config.EmailIngest{
		Host: "h", Username: "u", Password: "p",
		SeverityPrefix: true,
		FromAllowlist:  []string{"alert@src.com"},
	}, nil, bus, nil)
	require.NoError(t, err)

	src := &fakeSource{
		set: testSeqSet(t, 1, 2),
		msgs: []*imapclient.FetchMessageBuffer{
			testMail(1, "alert@src.com", "[CRIT] disk full", "<m1@src.com>"),
			testMail(2, "nope@src.com", "spam", "<m2@src.com>"),
		},
	}
	require.NoError(t, p.pollFrom(src))
	require.Equal(t, 1, bus.events, "only the allowlisted mail publishes")
	assert.Equal(t, bellapi.SeverityCritical, bus.last.Severity, "severity prefix parsed")
	assert.Equal(t, "email:<m1@src.com>", bus.last.DedupKey)
	require.Len(t, src.seenSets, 1, "handled mails marked Seen (filtered ones too)")
}

// mark_seen: false → no \Seen is written.
func TestPollFromNoMarkSeen(t *testing.T) {
	bus := &fakeBus{}
	p, err := New(config.EmailIngest{Host: "h", Username: "u", Password: "p", MarkSeen: ptr(false)}, nil, bus, nil)
	require.NoError(t, err)
	src := &fakeSource{
		set:  testSeqSet(t, 1, 1),
		msgs: []*imapclient.FetchMessageBuffer{testMail(1, "alert@src.com", "s", "<m1>")},
	}
	require.NoError(t, p.pollFrom(src))
	assert.Equal(t, 1, bus.events)
	assert.Empty(t, src.seenSets, "MarkSeen=false writes no Seen flag")
}

// empty search → no fetch, clean no-op.
func TestPollFromEmptySearch(t *testing.T) {
	p, err := New(testCfg(), nil, &fakeBus{}, nil)
	require.NoError(t, err)
	src := &fakeSource{}
	require.NoError(t, p.pollFrom(src))
	assert.Equal(t, 0, src.fetchN, "nothing unseen → no fetch")
	assert.Equal(t, 0, len(src.seenSets))
}

// search errors surface wrapped (caller logs them).
func TestPollFromSearchError(t *testing.T) {
	p, err := New(testCfg(), nil, &fakeBus{}, nil)
	require.NoError(t, err)
	src := &fakeSource{err: errors.New("imap down")}
	err = p.pollFrom(src)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "search")
	assert.Contains(t, err.Error(), "imap down")
}

func testSeqSet(t *testing.T, from, to uint32) imap.SeqSet {
	t.Helper()
	var set imap.SeqSet
	set.AddRange(from, to)
	return set
}

func ptr(b bool) *bool { return &b }

// Run: first poll fires immediately (connection refused is a warn, not a
// crash), the loop exits when the context is cancelled.
func TestRunExitsOnContextCancel(t *testing.T) {
	p, err := New(config.EmailIngest{
		Host: "127.0.0.1", Port: 1, Username: "u", Password: "p", PollSeconds: 30,
	}, nil, &fakeBus{}, nil)
	require.NoError(t, err)
	require.Equal(t, 30, p.PollSeconds())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // let the first pollOnce hit the refused dial
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after context cancel")
	}
}

// edge branches: malformed RFC 2047 falls back to the raw string.
func TestDecodeSubjectMalformed(t *testing.T) {
	raw := "=?x-unknown?X?notvalid?="
	assert.Equal(t, raw, decodeSubject(raw), "undecodable subject passes through")
}

// a broken header block falls back to decoding the text bytes raw.
func TestExtractTextBrokenHeader(t *testing.T) {
	got := extractText([]byte("this is not: \x80 a valid header\r\n\x80"), []byte("body text"))
	assert.Equal(t, "body text", got)
}

// empty subject → "(no subject)" placeholder.
func TestHandleMailEmptySubject(t *testing.T) {
	bus := &fakeBus{}
	p, err := New(testCfg(), nil, bus, nil)
	require.NoError(t, err)
	m := &imapclient.FetchMessageBuffer{
		SeqNum:   1,
		Envelope: &imap.Envelope{From: []imap.Address{{Mailbox: "a", Host: "x.com"}}, MessageID: "<e@x>"},
		BodySection: []imapclient.FetchBodySectionBuffer{
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader}, Bytes: []byte("Content-Type: text/plain\r\n\r\n")},
			{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierText}, Bytes: []byte("x")},
		},
	}
	p.handleMail(m)
	require.Equal(t, 1, bus.events)
	assert.Equal(t, "(no subject)", bus.last.Title)
}

// #115: a bounded bus that refuses the event must leave the mail unseen so
// the next poll retries — mail loss is never the failure mode.
func TestPollFromFullBusLeavesMailUnseen(t *testing.T) {
	bus := eventbus.New(1)
	require.True(t, bus.TryPublish(&bellapi.Event{ID: "filler"}))
	p, err := New(config.EmailIngest{Host: "h", Username: "u", Password: "p"}, nil, bus, nil)
	require.NoError(t, err)
	src := &fakeSource{
		set:  testSeqSet(t, 1, 1),
		msgs: []*imapclient.FetchMessageBuffer{testMail(1, "alert@src.com", "disk full", "<m1@src.com>")},
	}
	require.NoError(t, p.pollFrom(src))
	assert.Empty(t, src.seenSets, "refused event → mail stays unseen, never marked Seen")
}
