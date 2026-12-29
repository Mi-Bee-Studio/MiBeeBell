package channel

// sms_tencent.go: Tencent Cloud SMS (v2021-01-11 SendSms, TC3-HMAC-SHA256
// signed POST, no SDK -- the sms_aliyun sibling). The operator's template
// carries one content variable; TemplateParamSet[0] receives the rendered
// title + body (recovery notices send the recovery prefix instead). Error
// classification: platform codes carrying "Limit" or "TryAgain" stay
// retryable (http 503), everything else is a permanent rejection
// (http 400) -- same one-shot contract the dispatcher already enforces.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "sms_tencent",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"secret_key"},
		Docs:         "docs/channels.md",
		Summary:      "腾讯云短信（TC3 签名，SendSms 模板发送到手机号）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("sms_tencent", buildTencentSMS)
	RegisterRecipientKeys("sms_tencent", "to")
}

const smsTencentDefaultAPIBase = "https://sms.tencentcloudapi.com"

type smsTencent struct {
	secretID   string
	secretKey  string
	sdkAppID   string
	signName   string
	templateID string
	region     string
	apiBase    string
	host       string
	phones     []string
	client     *http.Client
}

func buildTencentSMS(cfg map[string]string) (bellapi.Channel, error) {
	secretID, err := mustCfg(cfg, "secret_id", "sms_tencent")
	if err != nil {
		return nil, err
	}
	secretKey, err := mustCfg(cfg, "secret_key", "sms_tencent")
	if err != nil {
		return nil, err
	}
	sdkAppID, err := mustCfg(cfg, "sdk_app_id", "sms_tencent")
	if err != nil {
		return nil, err
	}
	signName, err := mustCfg(cfg, "sign_name", "sms_tencent")
	if err != nil {
		return nil, err
	}
	templateID, err := mustCfg(cfg, "template_id", "sms_tencent")
	if err != nil {
		return nil, err
	}
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = smsTencentDefaultAPIBase
	}
	host := smsTencentDefaultAPIBase
	if u, perr := url.Parse(apiBase); perr == nil && u.Host != "" {
		host = u.Host
	}
	region := cfg["region"]
	if region == "" {
		region = "ap-guangzhou"
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel sms_tencent: proxy: %w", err)
	}
	to := strings.FieldsFunc(cfg["to"], func(r rune) bool { return r == ',' || r == '|' || r == ' ' })
	return &smsTencent{
		secretID: secretID, secretKey: secretKey, sdkAppID: sdkAppID,
		signName: signName, templateID: templateID, region: region,
		apiBase: apiBase, host: host, phones: to, client: client,
	}, nil
}

func (s *smsTencent) Name() string { return "sms_tencent" }

func (s *smsTencent) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (s *smsTencent) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(strings.Join(s.phones, ","), "to", "sms_tencent"); err != nil {
		return err
	}
	content := strings.TrimSpace(msg.Title + " " + msg.Body)
	if msg.Resolved {
		content = "✅已恢复：" + msg.Title
	}
	if len([]rune(content)) > 500 {
		content = runeTruncate(content, 499) + "…" // rune-safe: never split a UTF-8 sequence
	}
	var firstErr error
	for _, phone := range s.phones {
		if err := s.sendOne(ctx, phone, content); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue // try the remaining numbers; report the first failure
		}
	}
	return firstErr
}

func (s *smsTencent) sendOne(ctx context.Context, phone, content string) error {
	payload, err := json.Marshal(map[string]any{
		"PhoneNumberSet":   []string{phone},
		"SmsSdkAppId":      s.sdkAppID,
		"SignName":         s.signName,
		"TemplateId":       s.templateID,
		"TemplateParamSet": []string{content},
	})
	if err != nil {
		return fmt.Errorf("sms_tencent: payload: %w", err)
	}
	hdr := tc3Headers(s.secretID, s.secretKey, s.host, s.region, "sms", "SendSms", string(payload), time.Now().Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiBase+"/", strings.NewReader(string(payload)))
	if err != nil {
		return fmt.Errorf("sms_tencent: build request: %w", err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("sms_tencent: post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	var out struct {
		Response struct {
			SendStatusSet []struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"SendStatusSet"`
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("sms_tencent: response not JSON (%d bytes)", len(raw))
	}
	if out.Response.Error != nil {
		return tc3Classify(out.Response.Error.Code, out.Response.Error.Message)
	}
	if len(out.Response.SendStatusSet) == 0 {
		return fmt.Errorf("sms_tencent: response carries no send status")
	}
	if st := out.Response.SendStatusSet[0]; st.Code != "Ok" {
		return tc3Classify(st.Code, st.Message)
	}
	return nil
}

// tc3Classify maps a platform code to a dispatcher-decidable error: rate
// limits stay retryable, everything else is permanent.
func tc3Classify(code, message string) error {
	httpClass := "http 400"
	if strings.Contains(code, "Limit") || strings.Contains(code, "TryAgain") {
		httpClass = "http 503"
	}
	return fmt.Errorf("%s: sms_tencent: %s: %.120s", httpClass, code, message)
}

// tc3Headers builds the TC3-HMAC-SHA256 signing headers (canonical request
// over content-type/host/x-tc-action, three-step key derivation). Pure
// stdlib: no vendor SDK in a single-binary build.
func tc3Headers(secretID, secretKey, host, region, service, action, payload string, ts int64) map[string]string {
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	hx := func(b []byte) string { return hex.EncodeToString(b) }
	sum := func(s string) string { x := sha256.Sum256([]byte(s)); return hx(x[:]) }
	canonicalReq := "POST\n/\n\n" +
		"content-type:application/json\n" +
		"host:" + host + "\n" +
		"x-tc-action:" + strings.ToLower(action) + "\n" +
		"\n" +
		"content-type;host;x-tc-action\n" +
		sum(payload)
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(ts, 10) + "\n" +
		date + "/" + service + "\n" + sum(canonicalReq)
	hm := func(key []byte, s string) []byte {
		m := hmac.New(sha256.New, key) // #nosec G505 -- TC3 mandates HMAC-SHA256; protocol requirement, not a cipher choice
		m.Write([]byte(s))
		return m.Sum(nil)
	}
	kDate := hm([]byte("TC3"+secretKey), date)
	kService := hm(kDate, service)
	kRequest := hm(kService, "tc3_request")
	signature := hx(hm(kRequest, stringToSign))
	return map[string]string{
		"Content-Type":   "application/json",
		"Host":           host,
		"X-TC-Action":    action,
		"X-TC-Timestamp": strconv.FormatInt(ts, 10),
		"X-TC-Version":   "2021-01-11",
		"X-TC-Region":    region,
		"Authorization": "TC3-HMAC-SHA256 Credential=" + secretID + "/" + date + "/" + service + "/tc3_request, " +
			"SignedHeaders=content-type;host;x-tc-action, Signature=" + signature,
	}
}
