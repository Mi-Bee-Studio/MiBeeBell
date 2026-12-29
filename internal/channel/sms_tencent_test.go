package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTencentSMSSignature(t *testing.T) {
	secretID, secretKey := "AKIDtest", "ksecret"
	payload := `{"PhoneNumberSet":["13800000000"]}`
	ts := int64(1767000000)
	hdr := tc3Headers(secretID, secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendSms", payload, ts)

	auth := hdr["Authorization"]
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	// shape anchors (TC3 spec): credential scope, signed headers, hex signature
	assert.Contains(t, auth, "TC3-HMAC-SHA256 Credential=AKIDtest/"+date+"/sms/tc3_request, ")
	assert.Contains(t, auth, "SignedHeaders=content-type;host;x-tc-action, Signature=")
	sig := strings.TrimPrefix(auth, "TC3-HMAC-SHA256 Credential=AKIDtest/"+date+
		"/sms/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=")
	assert.Regexp(t, "^[0-9a-f]{64}$", sig, "the signature is a lowercase hex sha256")
	assert.Equal(t, "SendSms", hdr["X-TC-Action"])
	assert.Equal(t, strconv.FormatInt(ts, 10), hdr["X-TC-Timestamp"])
	assert.Equal(t, "2021-01-11", hdr["X-TC-Version"])
	assert.Equal(t, "ap-guangzhou", hdr["X-TC-Region"])
	assert.Equal(t, "sms.tencentcloudapi.com", hdr["Host"])

	// determinism and sensitivity: identical inputs re-sign identically;
	// timestamp, action, payload and credential each move the signature.
	again := tc3Headers(secretID, secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendSms", payload, ts)
	assert.Equal(t, auth, again["Authorization"], "signing is deterministic")
	for name, other := range map[string]map[string]string{
		"timestamp":  tc3Headers(secretID, secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendSms", payload, ts+1),
		"action":     tc3Headers(secretID, secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendStatus", payload, ts),
		"payload":    tc3Headers(secretID, secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendSms", `{"PhoneNumberSet":["13900000000"]}`, ts),
		"credential": tc3Headers("AKIDother", secretKey, "sms.tencentcloudapi.com", "ap-guangzhou", "sms", "SendSms", payload, ts),
	} {
		assert.NotEqual(t, auth, other["Authorization"], "%s participates in the signature", name)
	}
}

type tencentCapture struct {
	mu      sync.Mutex
	auths   []string
	bodies  []map[string]any
	calls   int
	respond func(call int) (int, string)
}

func tencentSrv(t *testing.T, respond func(call int) (int, string)) (*httptest.Server, *tencentCapture) {
	t.Helper()
	cap := &tencentCapture{respond: respond}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cap.mu.Lock()
		defer cap.mu.Unlock()
		cap.calls++
		cap.auths = append(cap.auths, r.Header.Get("Authorization"))
		cap.bodies = append(cap.bodies, body)
		code, resp := cap.respond(cap.calls)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestTencentSMSSend(t *testing.T) {
	srv, cap := tencentSrv(t, func(int) (int, string) {
		return 200, `{"Response":{"SendStatusSet":[{"Code":"Ok","Message":"send status ok"}],"RequestId":"r1"}}`
	})
	ch, err := Build("sms_tencent", map[string]string{
		"secret_id": "SID", "secret_key": "ksecret", "sdk_app_id": "app1",
		"sign_name": "MiBee", "template_id": "T1", "to": "13800000000", "api_base": srv.URL})
	require.NoError(t, err)
	m := msg()
	require.NoError(t, ch.Send(context.Background(), m))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.bodies, 1)
	assert.Contains(t, cap.auths[0], "TC3-HMAC-SHA256 Credential=SID/")
	assert.Equal(t, []any{"13800000000"}, cap.bodies[0]["PhoneNumberSet"])
	assert.Equal(t, "app1", cap.bodies[0]["SmsSdkAppId"])
	params, _ := cap.bodies[0]["TemplateParamSet"].([]any)
	require.Len(t, params, 1)
	assert.Contains(t, params[0], "cam-1", "the template param carries the rendered title")
}

func TestTencentSMSErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		code string
		want string
	}{
		{"FailedOperation.ContainSensitiveWords", "http 400"},
		{"LimitExceeded.PhoneNumberDailyLimit", "http 503"},
	} {
		srv, _ := tencentSrv(t, func(int) (int, string) {
			return 200, `{"Response":{"SendStatusSet":[{"Code":"` + tc.code + `","Message":"boom"}]}}`
		})
		ch, err := Build("sms_tencent", map[string]string{
			"secret_id": "SID", "secret_key": "ksecret", "sdk_app_id": "a",
			"sign_name": "MiBee", "template_id": "T", "to": "138", "api_base": srv.URL})
		require.NoError(t, err)
		err = ch.Send(context.Background(), msg())
		require.Error(t, err)
		assert.Contains(t, err.Error(), tc.want)
		assert.Contains(t, err.Error(), tc.code)
		assert.NotContains(t, err.Error(), "ksecret")
	}
}

func TestTencentSMSHTTPErrors(t *testing.T) {
	srv, _ := tencentSrv(t, func(int) (int, string) { return 403, `denied` })
	ch, err := Build("sms_tencent", map[string]string{
		"secret_id": "SID", "secret_key": "ksecret", "sdk_app_id": "a",
		"sign_name": "MiBee", "template_id": "T", "to": "138", "api_base": srv.URL})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 403")
}

func TestTencentSMSMultiplePhones(t *testing.T) {
	srv, cap := tencentSrv(t, func(int) (int, string) {
		return 200, `{"Response":{"SendStatusSet":[{"Code":"Ok"}]}}`
	})
	ch, err := Build("sms_tencent", map[string]string{
		"secret_id": "SID", "secret_key": "ksecret", "sdk_app_id": "a",
		"sign_name": "MiBee", "template_id": "T", "to": "138,139", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Equal(t, 2, cap.calls, "one signed request per phone")
}

func TestTencentSMSEmptyTo(t *testing.T) {
	srv, _ := tencentSrv(t, func(int) (int, string) {
		return 200, `{"Response":{"SendStatusSet":[{"Code":"Ok"}]}}`
	})
	ch, err := Build("sms_tencent", map[string]string{
		"secret_id": "SID", "secret_key": "ksecret", "sdk_app_id": "a",
		"sign_name": "MiBee", "template_id": "T", "api_base": srv.URL})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestTencentSMSBuildErrors(t *testing.T) {
	_, err := Build("sms_tencent", map[string]string{"secret_key": "k"})
	assert.ErrorContains(t, err, `"secret_id"`)
	_, err = Build("sms_tencent", map[string]string{"secret_id": "SID"})
	assert.ErrorContains(t, err, `"secret_key"`)
}
