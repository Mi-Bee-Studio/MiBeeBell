package qrconnect

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WeChat ClawBot (iLink) QR onboarding protocol constants.
const (
	clawQRDefaultBase   = "https://ilinkai.weixin.qq.com"
	clawQRClientVersion = 0x030000 // 3.0.0 encoded as 0x00MMNNPP
	clawQRMaxRefreshes  = 3
	clawQRFetchPath     = "/ilink/bot/get_bot_qrcode?bot_type=3"
	clawQRStatusPath    = "/ilink/bot/get_qrcode_status"
)

type clawQRFlow struct {
	m         *Manager
	qrCode    string // opaque code used for status polling
	qrText    string // qrcode_img_content (encoded into the displayed QR)
	pollBase  string // may switch after scaned_but_redirect
	refreshes int
}

func (f *clawQRFlow) QR() string           { return f.qrText }
func (f *clawQRFlow) ExpiresAt() time.Time { return time.Time{} }

func clawQRCommonHeaders() map[string]string {
	return map[string]string{
		"iLink-App-Id":            "bot",
		"iLink-App-ClientVersion": strconv.Itoa(clawQRClientVersion),
	}
}

func qrRandomUIN() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		n := binary.BigEndian.Uint32(b[:])
		return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(n), 10)))
	}
	// Practically unreachable fallback (crypto/rand failed): a 9-digit tail of
	// the nanosecond timestamp, which is still a valid decimal uint32.
	s := strconv.FormatInt(time.Now().UnixNano(), 10)
	if len(s) > 9 {
		s = s[len(s)-9:]
	}
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// clawQRPostHeaders are the JSON POST headers used to fetch a QR code:
// AuthorizationType + X-WECHAT-UIN, no Authorization and no base_info.
func clawQRPostHeaders() map[string]string {
	h := clawQRCommonHeaders()
	h["AuthorizationType"] = "ilink_bot_token"
	h["X-WECHAT-UIN"] = qrRandomUIN()
	return h
}

func (m *Manager) beginClaw(ctx context.Context) (flow, error) {
	f := &clawQRFlow{m: m, pollBase: m.opts.ClawBaseURL}
	if err := f.fetchQR(ctx); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *clawQRFlow) fetchQR(ctx context.Context) error {
	raw, err := f.m.doJSON(ctx, http.MethodPost, f.m.opts.ClawBaseURL+clawQRFetchPath,
		map[string]any{"local_token_list": []string{}}, clawQRPostHeaders())
	if err != nil {
		return fmt.Errorf("clawbot qr: %w", err)
	}
	var out struct {
		Ret          *int   `json:"ret"`
		ErrCode      *int   `json:"errcode"`
		ErrMsg       string `json:"errmsg"`
		QRCode       string `json:"qrcode"`
		QRImgContent string `json:"qrcode_img_content"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("clawbot qr decode: %w", err)
	}
	if out.Ret != nil && *out.Ret != 0 {
		return fmt.Errorf("clawbot qr: ret=%d: %.120s", *out.Ret, out.ErrMsg)
	}
	if out.ErrCode != nil && *out.ErrCode != 0 {
		return fmt.Errorf("clawbot qr: errcode=%d: %.120s", *out.ErrCode, out.ErrMsg)
	}
	if out.QRCode == "" || out.QRImgContent == "" {
		return errors.New("clawbot qr: response missing qrcode or qrcode_img_content")
	}
	f.qrCode = out.QRCode
	f.qrText = out.QRImgContent
	f.pollBase = f.m.opts.ClawBaseURL
	return nil
}

func clawRedirectBase(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return strings.TrimRight(host, "/")
	}
	return "https://" + strings.TrimRight(host, "/")
}

func waitVerifyCode(ctx context.Context, ch <-chan string) (string, bool) {
	select {
	case <-ctx.Done():
		return "", false
	case code := <-ch:
		return code, true
	}
}

// Run long-polls get_qrcode_status until confirmed, refreshing the QR on
// expiry/verify_code_blocked up to three times. Timeouts and network errors
// are treated as wait, matching the protocol.
func (f *clawQRFlow) Run(ctx context.Context, emit func(Update), verify <-chan string) (map[string]string, error) {
	var pendingCode string
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		endpoint := f.pollBase + clawQRStatusPath + "?qrcode=" + url.QueryEscape(f.qrCode)
		if pendingCode != "" {
			endpoint += "&verify_code=" + url.QueryEscape(pendingCode)
		}
		pctx, cancel := context.WithTimeout(ctx, f.m.opts.ClawPollTimeout)
		raw, err := f.m.doJSON(pctx, http.MethodGet, endpoint, nil, clawQRCommonHeaders())
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Long-poll timeout, HTTP error or network failure: keep waiting.
			emit(Update{Status: StatusWait})
			if !sleepCtx(ctx, f.m.opts.ClawRetryDelay) {
				return nil, ctx.Err()
			}
			continue
		}
		var st struct {
			Status       string `json:"status"`
			BotToken     string `json:"bot_token"`
			ILinkBotID   string `json:"ilink_bot_id"`
			BaseURL      string `json:"baseurl"`
			ILinkUserID  string `json:"ilink_user_id"`
			RedirectHost string `json:"redirect_host"`
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, fmt.Errorf("clawbot qr status decode: %w", err)
		}
		switch {
		case st.Status == "confirmed":
			if st.BotToken == "" {
				return nil, errors.New("clawbot qr: confirmed response has no bot_token")
			}
			creds := map[string]string{"bot_token": st.BotToken}
			if st.ILinkBotID != "" {
				creds["ilink_bot_id"] = st.ILinkBotID
			}
			if st.BaseURL != "" {
				creds["baseurl"] = strings.TrimRight(st.BaseURL, "/")
			}
			if st.ILinkUserID != "" {
				creds["ilink_user_id"] = st.ILinkUserID
				creds["openid"] = st.ILinkUserID
			}
			return creds, nil
		case strings.Contains(st.Status, "need_verifycode"):
			bad := pendingCode != ""
			msg := ""
			if bad {
				msg = "verification code incorrect, try again"
			}
			emit(Update{Status: StatusNeedVerifyCode, Message: msg})
			code, ok := waitVerifyCode(ctx, verify)
			if !ok {
				return nil, ctx.Err()
			}
			pendingCode = code
		case st.Status == "scaned":
			pendingCode = ""
			emit(Update{Status: StatusScaned})
		case st.Status == "scaned_but_redirect":
			emit(Update{Status: StatusScaned})
			if base := clawRedirectBase(st.RedirectHost); base != "" {
				f.pollBase = base
			}
		case st.Status == "wait" || st.Status == "":
			emit(Update{Status: StatusWait})
		case st.Status == "expired" || st.Status == "verify_code_blocked":
			pendingCode = ""
			f.refreshes++
			if f.refreshes > clawQRMaxRefreshes {
				if st.Status == "verify_code_blocked" {
					emit(Update{Status: StatusBlocked, Message: "verification code blocked too many times"})
				} else {
					emit(Update{Status: StatusExpired, Message: "QR code expired too many times"})
				}
				return nil, errFlowEnded
			}
			if err := f.fetchQR(ctx); err != nil {
				return nil, err
			}
			emit(Update{Status: StatusWait, QRText: f.qrText})
		case st.Status == "binded_redirect":
			emit(Update{Status: StatusBlocked, Message: "this bot is already bound"})
			return nil, errFlowEnded
		default:
			// Unknown status: keep the poll loop alive like wait.
			emit(Update{Status: StatusWait})
		}
	}
}
