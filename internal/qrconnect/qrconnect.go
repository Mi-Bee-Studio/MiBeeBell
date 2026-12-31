// Package qrconnect drives the server-side QR-code onboarding flows for
// channels that support scan-to-bind (WeChat ClawBot / iLink and QQ official
// bot). Each flow is an in-memory session: Start fetches the first QR code
// and returns a PNG data URL, a background goroutine long-polls the platform
// for status updates, and on confirmation the credentials are handed to the
// injected Save callback while the API only ever exposes masked channel
// state. Credentials never appear in snapshots or messages.
package qrconnect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	qrcode "github.com/skip2/go-qrcode"
)

const (
	typeClawbot = "clawbot"
	typeQQBot   = "qqbot"
)

// Status is the externally visible QR session state.
type Status string

// Session status values exposed by the API and consumed by the web UI.
const (
	StatusWait           Status = "wait"
	StatusScaned         Status = "scaned"
	StatusNeedVerifyCode Status = "need_verifycode"
	StatusConfirmed      Status = "confirmed"
	StatusExpired        Status = "expired"
	StatusBlocked        Status = "blocked"
	StatusError          Status = "error"
	StatusCancelled      Status = "cancelled"
)

// Sentinel errors mapped to HTTP responses by the API layer.
var (
	ErrNotFound        = errors.New("qrconnect: session not found")
	ErrBadRequest      = errors.New("qrconnect: bad request")
	ErrNotAwaitingCode = errors.New("qrconnect: session is not waiting for a verification code")
)

// errFlowEnded signals that a flow emitted a terminal status itself.
var errFlowEnded = errors.New("qrconnect: flow ended")

// Snapshot is the JSON-safe view of a QR session. It never carries
// credentials.
type Snapshot struct {
	SessionID   string `json:"session_id"`
	Type        string `json:"type"`
	Status      Status `json:"status"`
	Message     string `json:"message,omitempty"`
	QRImage     string `json:"qr_image,omitempty"`
	QRText      string `json:"qr_text,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	ChannelID   int64  `json:"channel_id,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
}

// StartRequest asks for a new QR session. ChannelID > 0 targets an existing
// channel (credentials are merged into its config); otherwise Name names the
// new channel to create on confirmation.
type StartRequest struct {
	Type      string `json:"type"`
	ChannelID int64  `json:"channel_id,omitempty"`
	Name      string `json:"name,omitempty"`
}

// SaveContext identifies the channel a confirmed QR flow should update or
// create.
type SaveContext struct {
	Type      string
	ChannelID int64
	Name      string
}

// SaveFunc persists confirmed credentials (already encrypted at rest by the
// store layer) and returns the resulting channel id and name.
type SaveFunc func(ctx context.Context, meta SaveContext, creds map[string]string) (channelID int64, channelName string, err error)

// Options tunes the manager; zero values pick production defaults (override
// hooks exist for tests and local gateways).
type Options struct {
	ClawBaseURL     string
	QQBaseURL       string
	Client          *http.Client
	Now             func() time.Time
	QQPollInterval  time.Duration
	ClawPollTimeout time.Duration
	ClawRetryDelay  time.Duration
	SessionTTL      time.Duration
	FlowTimeout     time.Duration
}

// Update is a flow-reported state change.
type Update struct {
	Status    Status
	Message   string
	QRText    string
	ExpiresAt time.Time
}

// flow is one provider's QR login state machine.
type flow interface {
	QR() string
	ExpiresAt() time.Time
	Run(ctx context.Context, emit func(Update), verify <-chan string) (creds map[string]string, err error)
}

// Manager owns the in-memory QR sessions.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
	opts     Options
	client   *http.Client
	now      func() time.Time
	save     SaveFunc
}

type session struct {
	id          string
	typ         string
	channelID   int64
	name        string
	status      Status
	message     string
	qrImage     string
	qrText      string
	expiresAt   time.Time
	channelName string
	verify      chan string
	cancel      context.CancelFunc
	done        bool
	cleanup     *time.Timer
}

// NewManager builds the QR session manager with production defaults.
func NewManager(opts Options) *Manager {
	if opts.ClawBaseURL == "" {
		opts.ClawBaseURL = clawQRDefaultBase
	}
	opts.ClawBaseURL = strings.TrimRight(opts.ClawBaseURL, "/")
	if opts.QQBaseURL == "" {
		opts.QQBaseURL = qqQRDefaultBase
	}
	opts.QQBaseURL = strings.TrimRight(opts.QQBaseURL, "/")
	if opts.QQPollInterval <= 0 {
		opts.QQPollInterval = 2 * time.Second
	}
	if opts.ClawPollTimeout <= 0 {
		opts.ClawPollTimeout = 35 * time.Second
	}
	if opts.ClawRetryDelay <= 0 {
		opts.ClawRetryDelay = 500 * time.Millisecond
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 10 * time.Minute
	}
	if opts.FlowTimeout <= 0 {
		opts.FlowTimeout = 5 * time.Minute
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Manager{
		sessions: map[string]*session{},
		opts:     opts,
		client:   client,
		now:      now,
	}
}

// SetSave wires the persistence callback called on confirmation.
func (m *Manager) SetSave(fn SaveFunc) {
	m.mu.Lock()
	m.save = fn
	m.mu.Unlock()
}

// Start begins a QR session: it synchronously fetches the first QR code and
// returns a snapshot ready to display, then polls in the background.
func (m *Manager) Start(ctx context.Context, req StartRequest) (Snapshot, error) {
	req.Type = strings.TrimSpace(req.Type)
	req.Name = strings.TrimSpace(req.Name)
	var fl flow
	var err error
	switch req.Type {
	case typeClawbot:
		fl, err = m.beginClaw(ctx)
	case typeQQBot:
		fl, err = m.beginQQ(ctx)
	default:
		return Snapshot{}, fmt.Errorf("%w: unsupported channel type %q", ErrBadRequest, req.Type)
	}
	if err != nil {
		return Snapshot{}, err
	}
	qrText := fl.QR()
	img, err := renderQRDataURL(qrText)
	if err != nil {
		return Snapshot{}, err
	}
	s := &session{
		id:        uuid.NewString(),
		typ:       req.Type,
		channelID: req.ChannelID,
		name:      req.Name,
		status:    StatusWait,
		qrText:    qrText,
		qrImage:   img,
		expiresAt: fl.ExpiresAt(),
		verify:    make(chan string, 1),
	}
	// The QR flow outlives the HTTP request but keeps its values; detach
	// cancellation explicitly and bound it with the session timeout.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.opts.FlowTimeout)
	s.cancel = cancel
	m.mu.Lock()
	m.sessions[s.id] = s
	snap := m.snapshotLocked(s)
	m.mu.Unlock()
	go m.run(fctx, s, fl)
	return snap, nil
}

// Get returns the current snapshot of a session.
func (m *Manager) Get(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Snapshot{}, ErrNotFound
	}
	return m.snapshotLocked(s), nil
}

// Verify queues a numeric verification code for a session waiting on one.
func (m *Manager) Verify(id, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("%w: verification code is empty", ErrBadRequest)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return ErrNotFound
	}
	if s.status != StatusNeedVerifyCode {
		return ErrNotAwaitingCode
	}
	// Keep only the newest pending code.
	select {
	case <-s.verify:
	default:
	}
	s.verify <- code
	return nil
}

// Cancel stops an active session. Terminal sessions are left unchanged.
func (m *Manager) Cancel(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Snapshot{}, ErrNotFound
	}
	if !s.done && s.status != StatusConfirmed {
		s.status = StatusCancelled
		s.message = ""
		s.done = true
		if s.cancel != nil {
			s.cancel()
		}
		m.scheduleCleanupLocked(s)
	}
	return m.snapshotLocked(s), nil
}

func (m *Manager) snapshotLocked(s *session) Snapshot {
	snap := Snapshot{
		SessionID: s.id,
		Type:      s.typ,
		Status:    s.status,
		Message:   s.message,
		QRImage:   s.qrImage,
		QRText:    s.qrText,
	}
	if !s.expiresAt.IsZero() {
		snap.ExpiresAt = s.expiresAt.UnixMilli()
	}
	if s.status == StatusConfirmed {
		snap.ChannelID = s.channelID
		snap.ChannelName = s.channelName
	}
	return snap
}

func (m *Manager) scheduleCleanupLocked(s *session) {
	if s.cleanup != nil {
		s.cleanup.Stop()
	}
	id := s.id
	s.cleanup = time.AfterFunc(m.opts.SessionTTL, func() {
		m.mu.Lock()
		if cur, ok := m.sessions[id]; ok && cur == s {
			delete(m.sessions, id)
		}
		m.mu.Unlock()
	})
}

func (m *Manager) run(ctx context.Context, s *session, fl flow) {
	emit := func(u Update) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if s.done || s.status == StatusCancelled {
			return
		}
		if u.Status != "" {
			s.status = u.Status
			s.message = u.Message
		} else if u.Message != "" {
			s.message = u.Message
		}
		if u.QRText != "" {
			s.qrText = u.QRText
			img, err := renderQRDataURL(u.QRText)
			if err != nil {
				s.status = StatusError
				s.message = "failed to render QR code"
				return
			}
			s.qrImage = img
		}
		if !u.ExpiresAt.IsZero() {
			s.expiresAt = u.ExpiresAt
		}
	}
	creds, err := fl.Run(ctx, emit, s.verify)
	m.mu.Lock()
	if s.status == StatusCancelled || s.done {
		m.mu.Unlock()
		return
	}
	if err != nil {
		if !errors.Is(err, errFlowEnded) {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				s.status = StatusExpired
				s.message = "QR session timed out"
			} else {
				s.status = StatusError
				s.message = err.Error()
			}
		}
		s.done = true
		m.scheduleCleanupLocked(s)
		m.mu.Unlock()
		return
	}
	meta := SaveContext{Type: s.typ, ChannelID: s.channelID, Name: s.name}
	save := m.save
	m.mu.Unlock()

	var channelID int64
	var channelName string
	if save == nil {
		err = errors.New("channel storage is not configured")
	} else {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		channelID, channelName, err = save(saveCtx, meta, creds)
		cancel()
	}
	m.mu.Lock()
	if s.status == StatusCancelled || s.done {
		m.mu.Unlock()
		return
	}
	s.done = true
	if err != nil {
		s.status = StatusError
		s.message = err.Error()
	} else {
		s.status = StatusConfirmed
		s.message = ""
		s.channelID = channelID
		s.channelName = channelName
		s.qrImage = ""
		s.qrText = ""
	}
	m.scheduleCleanupLocked(s)
	m.mu.Unlock()
}

func renderQRDataURL(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("qrconnect: empty QR content")
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 320)
	if err != nil {
		return "", fmt.Errorf("qrconnect: render QR: %w", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}

// doJSON performs one JSON request against a provider endpoint. Network
// errors are wrapped without the full URL so query parameters (qrcode opaque
// id, numeric verify_code) never leak into session messages.
func (m *Manager) doJSON(ctx context.Context, method, endpoint string, payload any, hdr map[string]string) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("qrconnect: marshal: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("qrconnect: build request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("qrconnect: %s %s: %w", method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("qrconnect: http %d: %.200s", resp.StatusCode, raw)
	}
	return raw, nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
