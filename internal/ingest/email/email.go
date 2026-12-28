// Package email polls an IMAP mailbox and turns designated alert emails
// into events (#72): from_allowlist / to_match select which mails count,
// subject → title, body → text (plain preferred, HTML stripped), and the
// Message-ID doubles as the dedup key so a re-poll never doubles an alert.
// Already-handled mails are marked \Seen; mail loss is never the failure
// mode — a bad tick degrades to "no events", the next poll retries.
package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	gcharset "github.com/emersion/go-message/charset"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Publisher is satisfied by *eventbus.Bus (mqtt ingest same contract).
type Publisher interface {
	Publish(*bellapi.Event)
}

// Poller owns the IMAP poll loop for one mailbox.
type Poller struct {
	cfg    config.EmailIngest
	bus    Publisher
	logger *slog.Logger
	source string
}

// New builds a Poller; enc:-prefixed passwords are resolved with the
// channel cipher (same convention as ingest.mqtt.password).
func New(cfg config.EmailIngest, cipher *secret.Cipher, bus Publisher, logger *slog.Logger) (*Poller, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.Host == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("ingest.email: host, username and password are required")
	}
	if cfg.Mailbox == "" {
		cfg.Mailbox = "INBOX"
	}
	pw, err := secret.ResolveEnc(cfg.Password, "ingest.email.password", cipher)
	if err != nil {
		return nil, err
	}
	cfg.Password = pw
	source := cfg.Source
	if source == "" {
		source = "email"
	}
	return &Poller{cfg: cfg, bus: bus, logger: logger, source: source}, nil
}

// Port returns the effective IMAP port (0 in config = 993 TLS).
func (p *Poller) Port() int {
	if p.cfg.Port == 0 {
		return 993
	}
	return p.cfg.Port
}

// PollSeconds returns the effective poll interval (default 60, floor 30 —
// mailbox servers rate-limit chatty clients).
func (p *Poller) PollSeconds() int {
	switch {
	case p.cfg.PollSeconds <= 0:
		return 60
	case p.cfg.PollSeconds < 30:
		return 30
	default:
		return p.cfg.PollSeconds
	}
}

// MarkSeen reports whether handled mails get the \Seen flag (default true).
func (p *Poller) MarkSeen() bool {
	return p.cfg.MarkSeen == nil || *p.cfg.MarkSeen
}

// Run blocks running the poll loop until ctx is cancelled. A failed poll
// (server down, TLS hiccup) logs a warning and retries next tick.
func (p *Poller) Run(ctx context.Context) {
	interval := time.Duration(p.PollSeconds()) * time.Second
	t := time.NewTicker(interval)
	defer t.Stop()
	p.logger.Info("email ingest polling", "host", p.cfg.Host, "mailbox", p.cfg.Mailbox, "interval", interval)
	p.pollOnce(ctx) // first pass immediately so a backlog is picked up at startup
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.pollOnce(ctx)
		}
	}
}

// mailSource abstracts the IMAP verbs the poll needs (test seam: the full
// post-select flow is unit-tested against a fake; go-imap v2's in-memory
// server has a SEARCH regression on fresh sessions in beta.10, so a real
// in-process server is not usable for tests). Sequence numbers are stable
// within one selected session, which is exactly the pollOnce lifetime.
type mailSource interface {
	// searchUnseen returns the sequence-number set of unseen mails (empty
	// set = nothing to do).
	searchUnseen() (imap.SeqSet, error)
	// fetch retrieves envelope + HEADER + TEXT sections for the set.
	fetch(set imap.SeqSet) ([]*imapclient.FetchMessageBuffer, error)
	// markSeen adds the \Seen flag to the set (best-effort).
	markSeen(set imap.SeqSet) error
}

// liveMailSource adapts a connected imapclient.
type liveMailSource struct{ c *imapclient.Client }

func (s liveMailSource) searchUnseen() (imap.SeqSet, error) {
	sd, err := s.c.Search(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}}, nil).Wait()
	if err != nil {
		return nil, err
	}
	if sd.Count == 0 {
		return nil, nil
	}
	set, ok := sd.All.(imap.SeqSet)
	if !ok {
		return nil, errors.New("email ingest: search returned a non-seq set")
	}
	return set, nil
}

func (s liveMailSource) fetch(set imap.SeqSet) ([]*imapclient.FetchMessageBuffer, error) {
	return s.c.Fetch(set, &imap.FetchOptions{
		Envelope: true,
		BodySection: []*imap.FetchItemBodySection{
			{Specifier: imap.PartSpecifierHeader},
			{Specifier: imap.PartSpecifierText},
		},
	}).Collect()
}

func (s liveMailSource) markSeen(set imap.SeqSet) error {
	return s.c.Store(set, &imap.StoreFlags{
		Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagSeen}, Silent: true,
	}, nil).Close()
}

func (p *Poller) pollOnce(_ context.Context) {
	// note: go-imap v2 beta commands have no context parameter — a slow
	// server can hold one tick past its welcome; Run's ctx check bounds the
	// next tick and c.Close() unblocks on shutdown via the deferred call.
	defer func() {
		if r := recover(); r != nil {
			p.logger.Error("email ingest poll panic recovered", "panic", r)
		}
	}()
	addr := p.cfg.Host + ":" + strconv.Itoa(p.Port())
	c, err := imapclient.DialTLS(addr, &imapclient.Options{TLSConfig: &tls.Config{
		ServerName:         p.cfg.Host,
		InsecureSkipVerify: p.cfg.TLSSkipVerify, //nolint:gosec // operator opt-in for self-hosted mailboxes
	}})
	if err != nil {
		p.logger.Warn("email ingest: dial failed", "addr", addr, "err", err)
		return
	}
	defer func() { _ = c.Close() }()
	if err := c.Login(p.cfg.Username, p.cfg.Password).Wait(); err != nil {
		p.logger.Warn("email ingest: login failed", "user", p.cfg.Username, "err", err)
		return
	}
	if _, err := c.Select(p.cfg.Mailbox, nil).Wait(); err != nil {
		p.logger.Warn("email ingest: select failed", "mailbox", p.cfg.Mailbox, "err", err)
		return
	}
	if err := p.pollFrom(liveMailSource{c}); err != nil {
		p.logger.Warn("email ingest: poll failed", "err", err)
	}
}

// pollFrom runs one search→fetch→filter→publish→mark-seen pass against a
// mail source. Everything past the IMAP connect glue is exercised by tests
// through the fake source.
func (p *Poller) pollFrom(src mailSource) error {
	set, err := src.searchUnseen()
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if len(set) == 0 {
		return nil
	}
	msgs, err := src.fetch(set)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	var handled imap.SeqSet
	for _, m := range msgs {
		if m.Envelope == nil || len(m.BodySection) < 2 {
			continue
		}
		// handleMail filters (from_allowlist / to_match) internally; a
		// filtered mail is done and marked \Seen. A mail whose event could
		// not be accepted (bounded bus full) stays unseen and is retried on
		// the next poll — never silently lost (#115).
		if p.handleMail(m) {
			handled.AddNum(m.SeqNum)
		}
	}
	if p.MarkSeen() && len(handled) > 0 {
		if err := src.markSeen(handled); err != nil {
			p.logger.Warn("email ingest: mark seen failed", "err", err)
		}
	}
	return nil
}

// publish hands ev to the bus and reports whether it was accepted. A real
// bounded bus implements TryPublish and refuses instead of silently dropping;
// plain test publishers are treated as accepted.
func (p *Poller) publish(ev *bellapi.Event) bool {
	if tp, ok := p.bus.(interface{ TryPublish(*bellapi.Event) bool }); ok {
		return tp.TryPublish(ev)
	}
	p.bus.Publish(ev)
	return true
}

// handleMail filters and converts one fetched mail into an event on the
// bus. It reports whether the mail is settled (filtered or accepted) — false
// means the event was refused and the mail must stay unseen for a retry.
func (p *Poller) handleMail(m *imapclient.FetchMessageBuffer) bool {
	env := m.Envelope
	if !p.matches(env) {
		return true
	}
	from := firstAddress(env.From)
	title := decodeSubject(env.Subject)
	if title == "" {
		title = "(no subject)"
	}
	sev := bellapi.SeverityWarning
	if p.cfg.SeverityPrefix {
		if s, rest, ok := parseSeverityPrefix(title); ok {
			sev, title = s, rest
		}
	}
	ev := &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    p.source,
		SourceRef: from,
		Type:      "email.received",
		Severity:  sev,
		Title:     title,
		Body:      extractText(sectionBytes(m, imap.PartSpecifierHeader), sectionBytes(m, imap.PartSpecifierText)),
	}
	if env.MessageID != "" {
		ev.DedupKey = "email:" + env.MessageID // re-poll / server-side redelivery never doubles
	}
	if !p.publish(ev) {
		p.logger.Warn("email ingest: event bus full, leaving mail unseen for retry", "from", from, "subject", title)
		return false
	}
	p.logger.Info("email ingest: alert published", "from", from, "subject", title, "severity", sev)
	return true
}

// matches applies from_allowlist and to_match (both empty = accept all).
func (p *Poller) matches(env *imap.Envelope) bool {
	from := strings.ToLower(firstAddress(env.From))
	if len(p.cfg.FromAllowlist) > 0 && !containsAddr(p.cfg.FromAllowlist, from) {
		return false
	}
	if len(p.cfg.ToMatch) > 0 {
		tos := make([]string, 0, len(env.To))
		for _, a := range env.To {
			tos = append(tos, strings.ToLower(a.Mailbox+"@"+a.Host))
		}
		if !containsAddr(tos, p.cfg.ToMatch...) {
			return false
		}
	}
	return true
}

func containsAddr(list []string, want ...string) bool {
	set := map[string]bool{}
	for _, a := range list {
		set[strings.ToLower(strings.TrimSpace(a))] = true
	}
	for _, w := range want {
		if set[strings.ToLower(strings.TrimSpace(w))] {
			return true
		}
	}
	return false
}

func firstAddress(addrs []imap.Address) string {
	for _, a := range addrs {
		if a.Mailbox != "" && a.Host != "" {
			return a.Mailbox + "@" + a.Host
		}
	}
	return ""
}

func sectionBytes(m *imapclient.FetchMessageBuffer, spec imap.PartSpecifier) []byte {
	for _, s := range m.BodySection {
		if s.Section != nil && s.Section.Specifier == spec {
			return s.Bytes
		}
	}
	return nil
}

// extractText parses headers+body into display text: first text/plain part
// wins; a text/html part is tag-stripped as fallback.
func extractText(headerBytes, textBytes []byte) string {
	if len(headerBytes) == 0 {
		return decodeCharset(textBytes, "")
	}
	// an IMAP HEADER section usually lacks the blank line that ends the
	// header block — only add one when it is not already there
	sep := []byte("\r\n")
	if bytes.HasSuffix(headerBytes, []byte("\r\n\r\n")) {
		sep = nil
	}
	msg, err := mail.ReadMessage(io.MultiReader(
		bytes.NewReader(headerBytes), bytes.NewReader(sep), bytes.NewReader(textBytes)))
	if err != nil {
		return decodeCharset(textBytes, "")
	}
	mt := msg.Header.Get("Content-Type")
	if mt == "" {
		return readBody(msg.Body, "")
	}
	media, params, err := mime.ParseMediaType(mt)
	if err != nil || !strings.HasPrefix(media, "multipart/") {
		return readBody(msg.Body, params["charset"])
	}
	var plain, html string
	collectParts(msg.Body, params["boundary"], 0, &plain, &html)
	if plain != "" {
		return plain
	}
	return html
}

func collectParts(r io.Reader, boundary string, depth int, plain, html *string) {
	if boundary == "" || depth > 5 {
		return
	}
	mr := multipart.NewReader(r, boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			return
		}
		media, params, perr := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if perr != nil {
			media = "text/plain"
		}
		switch {
		case strings.HasPrefix(media, "multipart/"):
			collectParts(part, params["boundary"], depth+1, plain, html)
		case media == "text/plain" && *plain == "":
			*plain = readBody(part, params["charset"])
		case media == "text/html" && *html == "":
			*html = stripTags(readBody(part, params["charset"]))
		}
		if *plain != "" {
			return
		}
	}
}

func readBody(r io.Reader, charsetName string) string {
	data, err := io.ReadAll(io.LimitReader(r, 256*1024)) // 256KB body cap: alerts are digests, not archives
	if err != nil {
		return ""
	}
	return decodeCharset(data, charsetName)
}

// decodeCharset converts a body to UTF-8 using go-message/charset (GBK,
// ISO-8859-x …); undecodable bytes pass through unchanged.
func decodeCharset(data []byte, charsetName string) string {
	charsetName = strings.ToLower(strings.TrimSpace(charsetName))
	if charsetName == "" || charsetName == "utf-8" || charsetName == "us-ascii" {
		return string(data)
	}
	r, err := gcharset.Reader(charsetName, bytes.NewReader(data))
	if err != nil {
		return string(data)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return string(data)
	}
	return string(out)
}

func stripTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, c := range s {
		switch {
		case c == '<':
			inTag = true
		case c == '>':
			inTag = false
		case !inTag:
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// severityPrefixes: subject prefixes like [CRIT] / 【严重】 select severity.
var severityPrefixes = []struct {
	prefix string
	sev    string
}{
	{"[crit]", bellapi.SeverityCritical}, {"【严重】", bellapi.SeverityCritical}, {"【紧急】", bellapi.SeverityCritical},
	{"[error]", bellapi.SeverityError}, {"[err]", bellapi.SeverityError}, {"【错误】", bellapi.SeverityError},
	{"[warn]", bellapi.SeverityWarning}, {"[warning]", bellapi.SeverityWarning}, {"【警告】", bellapi.SeverityWarning},
	{"[info]", bellapi.SeverityInfo}, {"【信息】", bellapi.SeverityInfo},
}

// parseSeverityPrefix reads a leading severity marker from a subject and
// returns (severity, rest-of-subject).
func parseSeverityPrefix(subject string) (string, string, bool) {
	lower := strings.ToLower(subject)
	for _, p := range severityPrefixes {
		if strings.HasPrefix(lower, p.prefix) || strings.HasPrefix(subject, p.prefix) {
			return p.sev, strings.TrimSpace(subject[len(p.prefix):]), true
		}
	}
	return "", subject, false
}

// decodeSubject decodes RFC 2047 words (=?utf-8?B?…?= chains, GBK subjects).
func decodeSubject(s string) string {
	if s == "" {
		return ""
	}
	dec := &mime.WordDecoder{CharsetReader: gcharset.Reader}
	out, err := dec.DecodeHeader(s)
	if err != nil {
		return s
	}
	return out
}
