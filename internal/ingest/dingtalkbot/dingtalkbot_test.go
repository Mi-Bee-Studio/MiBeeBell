package dingtalkbot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/botcompat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decode(t *testing.T, body string) (string, string, map[string]string) {
	t.Helper()
	title, text, tags, err := Decode([]byte(body))
	require.NoError(t, err)
	return title, text, tags
}

func payloadErr(t *testing.T, body string, wantCode int) {
	t.Helper()
	_, _, _, err := Decode([]byte(body))
	var pe *botcompat.PayloadError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, wantCode, pe.Code)
}

func TestTextMessage(t *testing.T) {
	title, text, tags := decode(t,
		`{"msgtype":"text","text":{"content":"负载过高\nload average 8.2"},"at":{"atMobiles":["13800000000"]}}`)
	assert.Equal(t, "负载过高", title)
	assert.Equal(t, "load average 8.2", text)
	assert.Equal(t, "13800000000", tags["dingtalk.at"])
}

func TestMarkdownCarriesExplicitTitle(t *testing.T) {
	title, text, _ := decode(t,
		`{"msgtype":"markdown","markdown":{"title":"发布通知","text":"**v0.3.0** 已发布\n含新摄取入口"}}`)
	assert.Equal(t, "发布通知", title, "markdown.title is the explicit title")
	assert.Contains(t, text, "已发布")
}

func TestLinkAndActionCard(t *testing.T) {
	title, _, tags := decode(t,
		`{"msgtype":"link","link":{"title":"发布页","text":"v0.3.0 上线","messageUrl":"https://example.com"}}`)
	assert.Equal(t, "发布页", title)
	assert.Equal(t, "https://example.com", tags["dingtalk.link_url"])

	title, _, tags = decode(t,
		`{"msgtype":"actionCard","actionCard":{"title":"一键升级","text":"确认后执行"},"at":{"isAtAll":true}}`)
	assert.Equal(t, "一键升级", title)
	assert.Equal(t, "true", tags["dingtalk.at_all"])
}

func TestDecodeRejections(t *testing.T) {
	payloadErr(t, `not json`, 400004)
	payloadErr(t, `{"msgtype":"feedCard","feedCard":{"items":[]}}`, 400010)
	payloadErr(t, `{"msgtype":"text","text":{"content":"  "}}`, 400010)
	assert.Equal(t, 400010, CodeBadMsgType)
	assert.Equal(t, 310000, ErrSign)
}

// dingSign computes the platform's sign the way a sender does: HMAC-SHA256
// over timestamp+"\n"+secret, base64. The sender URL-escapes it for
// transport; by the time VerifySign sees it (parsed query), it is raw
// base64 again — so this helper returns the unescaped value.
func dingSign(secret string, ts int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d\n%s", ts, secret)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestVerifySign(t *testing.T) {
	secret := "SEC9a8b7c6d"
	now := time.Now()

	q := url.Values{}
	ts := now.UnixMilli()
	q.Set("timestamp", fmt.Sprintf("%d", ts))
	q.Set("sign", dingSign(secret, ts))
	assert.True(t, VerifySign(secret, q, now), "correct sign accepted")

	// wrong sign → rejected
	q.Set("sign", "bogus")
	assert.False(t, VerifySign(secret, q, now))

	// stale timestamp (>60s) → rejected even with a correct signature
	stale := now.Add(-2 * time.Minute).UnixMilli()
	q2 := url.Values{}
	q2.Set("timestamp", fmt.Sprintf("%d", stale))
	q2.Set("sign", dingSign(secret, stale))
	assert.False(t, VerifySign(secret, q2, now), "replayed timestamp rejected")

	// non-numeric timestamp → rejected
	q3 := url.Values{"timestamp": {"abc"}, "sign": {"x"}}
	assert.False(t, VerifySign(secret, q3, now))

	// missing params → rejected
	assert.False(t, VerifySign(secret, url.Values{}, now))
}
