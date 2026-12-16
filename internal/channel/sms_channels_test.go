package channel_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugintest"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

const (
	testAKID     = "LTAItestAKID"
	testAKSecret = "testSecret456&"
)

func aliyunConfig() map[string]string {
	return map[string]string{
		"access_key_id":     testAKID,
		"access_key_secret": testAKSecret,
		"sign_name":         "MiBee",
		"template_code":     "SMS_123456",
		"to":                "13800000001, +8613800000002",
	}
}

func testMessage() bellapi.RenderedMessage {
	return bellapi.RenderedMessage{
		Title:    "cam-1 离线",
		Body:     "NVR-01 已失联 10 分钟",
		Severity: "error",
		EventID:  "ev1",
		DedupKey: "dk1",
	}
}

// The full plugin conformance bar (build / rate-limit sanity / success /
// 5xx / 4xx / credential-leak).
func TestAliyunSMSConformance(t *testing.T) {
	plugintest.RunChannelConformance(t, plugintest.ChannelFixture{
		Name:        "sms_aliyun",
		Config:      aliyunConfig(),
		APIBaseKey:  "api_base",
		Credentials: []string{testAKID, testAKSecret},
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Code":"OK","BizId":"1001"}`))
		},
		Message: testMessage(),
	})
}

// The signature the plugin computes must be exactly what the Aliyun RPC
// recipe prescribes — verified server-side by recomputing it from the
// received (decoded) query parameters.
func TestAliyunSMSSignature(t *testing.T) {
	var gotSig, gotTplParam, gotTimestamp, gotSignatureMethod string
	var gotPhones []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		gotSig = q.Get("Signature")
		gotPhones = append(gotPhones, q.Get("PhoneNumbers"))
		gotTplParam = q.Get("TemplateParam")
		gotTimestamp = q.Get("Timestamp")
		gotSignatureMethod = q.Get("SignatureMethod")

		// recompute: params minus Signature, canonical + pct, HMAC-SHA1
		params := map[string]string{}
		for k, v := range q {
			if k == "Signature" {
				continue
			}
			params[k] = v[0]
		}
		canonical := testCanonicalQuery(params)
		sts := "GET&" + testPct("/") + "&" + testPct(canonical)
		mac := hmac.New(sha1.New, []byte(testAKSecret+"&"))
		mac.Write([]byte(sts))
		want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if gotSig != want {
			t.Errorf("signature mismatch: got %q want %q", gotSig, want)
		}
		_, _ = w.Write([]byte(`{"Code":"OK"}`))
	}
	ch, err := channel.Build("sms_aliyun", withTestBase(t, aliyunConfig(), handler))
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), testMessage()))

	assert.Equal(t, []string{"13800000001", "+8613800000002"}, gotPhones, "phones go out in order, E.164 intact")
	assert.Equal(t, "HMAC-SHA1", gotSignatureMethod)
	assert.True(t, isUTCTimestamp(gotTimestamp), "Timestamp must be UTC ISO 8601, got %q", gotTimestamp)
	var tpl map[string]string
	require.NoError(t, json.Unmarshal([]byte(gotTplParam), &tpl))
	assert.Equal(t, "cam-1 离线 NVR-01 已失联 10 分钟", tpl["content"], "template content = title + body")
}

// a non-OK business code surfaces as an error carrying only the API's own
// code/message (never credentials).
func TestAliyunSMSErrorCode(t *testing.T) {
	ch, err := channel.Build("sms_aliyun", withTestBase(t, aliyunConfig(), func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Code":"isv.BUSINESS_LIMIT_CONTROL","Message":"触发分钟级流控"}`))
	}))
	require.NoError(t, err)
	err = ch.Send(context.Background(), testMessage())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isv.BUSINESS_LIMIT_CONTROL")
	assert.NotContains(t, err.Error(), testAKID)
	assert.NotContains(t, err.Error(), testAKSecret)
}

// a resolved notification is prefixed so the recipient reads it as a
// recovery, and the E.164 phone survives percent-encoding.
func TestAliyunSMSResolvedAndE164(t *testing.T) {
	var gotPhone string
	ch, err := channel.Build("sms_aliyun", withTestBase(t, aliyunConfig(), func(w http.ResponseWriter, r *http.Request) {
		gotPhone = r.URL.Query().Get("PhoneNumbers")
		_, _ = w.Write([]byte(`{"Code":"OK"}`))
	}))
	require.NoError(t, err)
	msg := testMessage()
	msg.Resolved = true
	require.NoError(t, ch.Send(context.Background(), msg))
	assert.Contains(t, gotPhone, "+8613800000002", "E.164 + survives signing/encoding")
}

// missing required config fails at build time (concrete, actionable).
// `to` is the exception: recipient-optional since the #72 follow-up —
// it fails at Send instead (per-person subscriptions overlay it).
func TestAliyunSMSMissingConfig(t *testing.T) {
	for _, tc := range []struct{ key string }{{"access_key_id"}, {"access_key_secret"}, {"sign_name"}, {"template_code"}} {
		cfg := aliyunConfig()
		delete(cfg, tc.key)
		_, err := channel.Build("sms_aliyun", cfg)
		require.Error(t, err, "missing %s must fail the build", tc.key)
		assert.True(t, strings.Contains(err.Error(), tc.key), "error names the missing key: %v", err)
	}

	noTo := aliyunConfig()
	delete(noTo, "to")
	ch, err := channel.Build("sms_aliyun", noTo)
	require.NoError(t, err)
	require.ErrorContains(t, ch.Send(context.Background(), testMessage()), `recipient "to"`)
}

// testPct is an independent RFC 3986 percent-encoding (mirrors the
// adapter; a divergence here fails the signature test, which is the point).
func testPct(s string) string {
	s = url.QueryEscape(s)
	s = strings.ReplaceAll(s, "+", "%20")
	s = strings.ReplaceAll(s, "%7E", "~")
	s = strings.ReplaceAll(s, "*", "%2A")
	return s
}

func testCanonicalQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+testPct(params[k]))
	}
	return strings.Join(parts, "&")
}

// ── helpers ─────────────────────────────────────────────────────────────

// withTestBase clones cfg with api_base pointed at a fresh httptest server.
func withTestBase(t *testing.T, cfg map[string]string, h http.HandlerFunc) map[string]string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	out := make(map[string]string, len(cfg)+1)
	for k, v := range cfg {
		out[k] = v
	}
	out["api_base"] = srv.URL
	return out
}

func isUTCTimestamp(s string) bool {
	return len(s) == 20 && s[10] == 'T' && s[19] == 'Z'
}
