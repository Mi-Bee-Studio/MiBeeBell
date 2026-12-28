package feishubot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decode is a helper asserting the happy path shape.
func decode(t *testing.T, body string) (string, string, map[string]string) {
	t.Helper()
	title, text, tags, err := Decode([]byte(body))
	require.NoError(t, err)
	return title, text, tags
}

// payloadErr asserts a payload-level rejection with the platform code.
func payloadErr(t *testing.T, body string, wantCode int) {
	t.Helper()
	_, _, _, err := Decode([]byte(body))
	var pe *botcompat.PayloadError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, wantCode, pe.Code)
}

func TestTextMessage(t *testing.T) {
	title, text, tags := decode(t, `{"msg_type":"text","content":{"text":"OOM kill\npod api-7d9 重启 3 次"}}`)
	assert.Equal(t, "OOM kill", title, "first line becomes the title")
	assert.Equal(t, "pod api-7d9 重启 3 次", text)
	assert.Equal(t, "text", tags["feishu.msg_type"])
}

func TestPostRichTextExtraction(t *testing.T) {
	body := `{"msg_type":"post","content":{"post":{"zh_cn":{"title":"发布窗口","content":[` +
		`[{"tag":"text","text":"v0.3.0 上线"},{"tag":"a","text":"变更单","href":"https://example.com/change"},` +
		`{"tag":"at","user_name":"值班"}]` +
		`]}}}}`
	title, text, _ := decode(t, body)
	assert.Equal(t, "发布窗口", title)
	assert.Contains(t, text, "v0.3.0 上线")
	assert.Contains(t, text, "变更单")
	assert.Contains(t, text, "@值班")
}

func TestInteractiveCardExtraction(t *testing.T) {
	body := `{"msg_type":"interactive","card":{"header":{"title":{"content":"审批提醒"}},"elements":[` +
		`{"tag":"div","text":{"content":"订单 A-102 待审批"}}]}}`
	title, text, _ := decode(t, body)
	assert.Equal(t, "审批提醒", title)
	assert.Contains(t, text, "订单 A-102 待审批")
}

func TestEnUsFallback(t *testing.T) {
	// post falls back to en_us when zh_cn is empty; a-node text rides along
	body := `{"msg_type":"post","content":{"post":{"en_us":{"title":"Deploy window","content":[` +
		`[{"tag":"text","text":"v0.3.0 shipped"},{"tag":"a","text":"changelog","href":"https://example.com/c"},` +
		`{"tag":"at","user_name":"on-call"}]]}}}}`
	title, text, _ := decode(t, body)
	assert.Equal(t, "Deploy window", title, "en_us fallback when zh_cn is empty")
	assert.Contains(t, text, "changelog")
	assert.Contains(t, text, "@on-call")
}

func TestDecodeRejections(t *testing.T) {
	// bad JSON → platform envelope code
	payloadErr(t, `not json`, 900001)
	// unsupported msg_type
	payloadErr(t, `{"msg_type":"image","content":{"image_key":"img_v2"}}`, 900002)
	// empty text
	payloadErr(t, `{"msg_type":"text","content":{"text":"  "}}`, 900002)

	// the invalid-JSON code is distinguishable from bad msg_type
	_, _, _, err := Decode([]byte(`not json`))
	var pe *botcompat.PayloadError
	require.ErrorAs(t, err, &pe)
	assert.NotEqual(t, CodeBadSign, pe.Code)
	assert.True(t, errors.Is(err, err))
}

// signBody is the fixed payload every sign test signs over.
const signBody = `{"msg_type":"text","content":{"text":"signed hello"}}`

// larkSign computes the platform's X-Lark-Signature the way a sender does:
// base64(HMAC-SHA256(timestamp+"\n"+nonce+"\n"+body, secret)).
func larkSign(secret, ts, nonce string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + nonce + "\n" + signBody))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func signHeaders(ts, nonce, sig string) map[string]string {
	return map[string]string{
		"X-Lark-Request-Timestamp": ts,
		"X-Lark-Request-Nonce":     nonce,
		"X-Lark-Signature":         sig,
	}
}

func requestWith(headers map[string]string) *http.Request {
	req, _ := http.NewRequest(http.MethodPost, "/hook/tok", strings.NewReader(signBody))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func TestVerifySignHeaders(t *testing.T) {
	secret := "SECfeishu1"
	now := time.Now()
	ts := now.UnixMilli()
	nonce := "n-1"
	good := signHeaders(strconv.FormatInt(ts, 10), nonce, larkSign(secret, strconv.FormatInt(ts, 10), nonce))

	assert.True(t, VerifySignHeaders(secret, requestWith(good), []byte(signBody), now),
		"correct sign accepted")

	// wrong secret → rejected
	bad := signHeaders(strconv.FormatInt(ts, 10), nonce, larkSign("other-secret", strconv.FormatInt(ts, 10), nonce))
	assert.False(t, VerifySignHeaders(secret, requestWith(bad), []byte(signBody), now))

	// missing headers with a secret configured → rejected (loose mode is
	// decided by the caller: no secret = no check)
	assert.False(t, VerifySignHeaders(secret, requestWith(nil), []byte(signBody), now))

	// unparseable timestamp → rejected
	assert.False(t, VerifySignHeaders(secret, requestWith(signHeaders("abc", nonce, "sig")), []byte(signBody), now))

	// seconds-epoch timestamp (Feishu's historical format) accepted
	secs := now.Unix()
	secSign := larkSign(secret, strconv.FormatInt(secs, 10), "n-9")
	assert.True(t, VerifySignHeaders(secret,
		requestWith(signHeaders(strconv.FormatInt(secs, 10), "n-9", secSign)),
		[]byte(signBody), now), "seconds-epoch timestamp accepted")

	// replay window: a 6-minute-old timestamp is rejected even with a valid sign
	old := now.Add(-6 * time.Minute)
	oldMs := old.UnixMilli()
	oldSign := larkSign(secret, strconv.FormatInt(oldMs, 10), "n-2")
	assert.False(t, VerifySignHeaders(secret,
		requestWith(signHeaders(strconv.FormatInt(oldMs, 10), "n-2", oldSign)),
		[]byte(signBody), now), "stale timestamp rejected")
}

func TestWriteEnvelope(t *testing.T) {
	// The envelope writer is exercised through the hook entry's feishu
	// protocol; here just pin the exported code surface.
	assert.Equal(t, 9498, CodeBadSign)
}
