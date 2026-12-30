package qrconnect

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// QQ official bot QR onboarding protocol constants (q.qq.com lite portal).
const (
	qqQRDefaultBase   = "https://q.qq.com"
	qqQRCreatePath    = "/lite/create_bind_task"
	qqQRPollPath      = "/lite/poll_bind_result"
	qqQRConnectURL    = "https://q.qq.com/qqbot/openclaw/connect.html"
	qqQRSource        = "mibeebell"
	qqQRMaxRefreshes  = 5
	qqQRPollNONE      = 0
	qqQRPollPENDING   = 1
	qqQRPollCOMPLETED = 2
	qqQRPollEXPIRED   = 3
)

type qqQRFlow struct {
	m         *Manager
	taskID    string
	key       string // base64 of the 32-byte AES key generated per task
	qrText    string
	refreshes int
}

func (f *qqQRFlow) QR() string           { return f.qrText }
func (f *qqQRFlow) ExpiresAt() time.Time { return time.Time{} }

func qqQRHeaders() map[string]string {
	return map[string]string{
		"Accept":     "application/json",
		"User-Agent": "Mozilla/5.0 (QQBot/1.0)",
	}
}

func buildQQConnectURL(taskID string) string {
	return qqQRConnectURL + "?task_id=" + url.QueryEscape(taskID) + "&source=" + qqQRSource + "&_wv=2"
}

func (m *Manager) beginQQ(ctx context.Context) (flow, error) {
	f := &qqQRFlow{m: m}
	if err := f.createTask(ctx); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *qqQRFlow) createTask(ctx context.Context) error {
	rawKey := make([]byte, 32)
	if _, err := crand.Read(rawKey); err != nil {
		return fmt.Errorf("qqbot qr: random key: %w", err)
	}
	key := base64.StdEncoding.EncodeToString(rawKey)
	raw, err := f.m.doJSON(ctx, http.MethodPost, f.m.opts.QQBaseURL+qqQRCreatePath,
		map[string]string{"key": key}, qqQRHeaders())
	if err != nil {
		return fmt.Errorf("qqbot qr: %w", err)
	}
	var out struct {
		RetCode int    `json:"retcode"`
		Msg     string `json:"msg"`
		Data    struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("qqbot qr create decode: %w", err)
	}
	if out.RetCode != 0 {
		return fmt.Errorf("qqbot qr: create_bind_task retcode=%d: %.120s", out.RetCode, out.Msg)
	}
	if out.Data.TaskID == "" {
		return errors.New("qqbot qr: create_bind_task missing task_id")
	}
	f.taskID = out.Data.TaskID
	f.key = key
	f.qrText = buildQQConnectURL(out.Data.TaskID)
	return nil
}

// decryptQQSecret opens the AES-256-GCM payload from poll_bind_result:
// base64(IV[12] || ciphertext || tag[16]) with the per-task 32-byte key.
func decryptQQSecret(encryptedB64, keyB64 string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil || len(key) != 32 {
		return "", errors.New("invalid bind key")
	}
	raw, err := base64.StdEncoding.DecodeString(encryptedB64)
	if err != nil {
		return "", errors.New("invalid encrypted secret encoding")
	}
	if len(raw) <= 12+16 {
		return "", errors.New("encrypted secret too short")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("bind cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("bind gcm: %w", err)
	}
	plain, err := gcm.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		return "", errors.New("decrypt failed: wrong key or tampered payload")
	}
	if len(plain) == 0 {
		return "", errors.New("decrypted secret is empty")
	}
	return string(plain), nil
}

// Run polls poll_bind_result every QQPollInterval; an expired task is
// recreated up to five times. Completed payloads decrypt to app_id/secret.
func (f *qqQRFlow) Run(ctx context.Context, emit func(Update), _ <-chan string) (map[string]string, error) {
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raw, err := f.m.doJSON(ctx, http.MethodPost, f.m.opts.QQBaseURL+qqQRPollPath,
			map[string]string{"task_id": f.taskID}, qqQRHeaders())
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Transient poll failure: keep polling on the next tick.
			emit(Update{Status: StatusWait})
			if !sleepCtx(ctx, f.m.opts.QQPollInterval) {
				return nil, ctx.Err()
			}
			continue
		}
		var out struct {
			RetCode int    `json:"retcode"`
			Msg     string `json:"msg"`
			Data    struct {
				Status           int    `json:"status"`
				BotAppID         string `json:"bot_appid"`
				BotEncryptSecret string `json:"bot_encrypt_secret"`
				UserOpenID       string `json:"user_openid"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("qqbot qr poll decode: %w", err)
		}
		if out.RetCode != 0 {
			// Non-zero poll retcodes are transient: keep waiting on the next
			// tick instead of aborting the binding session.
			emit(Update{Status: StatusWait})
			if !sleepCtx(ctx, f.m.opts.QQPollInterval) {
				return nil, ctx.Err()
			}
			continue
		}
		switch out.Data.Status {
		case qqQRPollCOMPLETED:
			if out.Data.BotAppID == "" || out.Data.BotEncryptSecret == "" {
				return nil, errors.New("qqbot qr: completed without credentials")
			}
			secret, err := decryptQQSecret(out.Data.BotEncryptSecret, f.key)
			if err != nil {
				return nil, fmt.Errorf("qqbot qr: %w", err)
			}
			creds := map[string]string{
				"app_id": out.Data.BotAppID,
				"secret": secret,
			}
			if out.Data.UserOpenID != "" {
				creds["user_openid"] = out.Data.UserOpenID
				creds["openid"] = out.Data.UserOpenID
			}
			return creds, nil
		case qqQRPollEXPIRED:
			f.refreshes++
			if f.refreshes > qqQRMaxRefreshes {
				emit(Update{Status: StatusExpired, Message: "QR code expired too many times"})
				return nil, errFlowEnded
			}
			if err := f.createTask(ctx); err != nil {
				return nil, err
			}
			emit(Update{Status: StatusWait, QRText: f.qrText})
		case qqQRPollPENDING:
			emit(Update{Status: StatusScaned})
		case qqQRPollNONE:
			emit(Update{Status: StatusWait})
		default:
			emit(Update{Status: StatusWait})
		}
		if !sleepCtx(ctx, f.m.opts.QQPollInterval) {
			return nil, ctx.Err()
		}
	}
}
