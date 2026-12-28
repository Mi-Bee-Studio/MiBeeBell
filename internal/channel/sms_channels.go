package channel

// sms_channels.go: cloud-provider SMS extension channels (#73). The first
// plugin built on the plugin framework (internal/plugin) — it is the living
// sample for docs/plugin-dev.md: manifest with api_version, credentials
// declared as secret fields, one adapter file, conformance-tested.
//
// Aliyun SMS (Dysmsapi SendSms, RPC style): a signed GET per phone number.
// The operator's SMS template must expose a content variable (default
// `content`) — Bell fills it with the rendered title + body.

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- mandated by the Aliyun RPC signature spec
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "sms_aliyun",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"access_key_id", "access_key_secret"},
		Docs:         "docs/plugin-dev.md",
		Summary:      "阿里云短信：SendSms 模板短信送达手机号",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err) // init-time contract violation — fail loudly, not silently
	}
	Register("sms_aliyun", buildAliyunSMS) // factory: manifest + factory = one plugin
	RegisterRecipientKeys("sms_aliyun", "to")
}

// aliyunSMS is the Dysmsapi SendSms adapter.
type aliyunSMS struct {
	akID         string
	akSecret     string
	signName     string
	templateCode string
	contentVar   string // template variable filled with the rendered text
	region       string
	apiBase      string
	phones       []string
	client       *http.Client
	send         func(ctx context.Context, url string) ([]byte, error) // test seam
}

func buildAliyunSMS(cfg map[string]string) (bellapi.Channel, error) {
	akID, err := mustCfg(cfg, "access_key_id", "sms_aliyun")
	if err != nil {
		return nil, err
	}
	akSecret, err := mustCfg(cfg, "access_key_secret", "sms_aliyun")
	if err != nil {
		return nil, err
	}
	signName, err := mustCfg(cfg, "sign_name", "sms_aliyun")
	if err != nil {
		return nil, err
	}
	tpl, err := mustCfg(cfg, "template_code", "sms_aliyun")
	if err != nil {
		return nil, err
	}
	// `to` is recipient-optional (see mustRecipient) — per-person
	// subscriptions lay the subscriber's phone over it.
	to := strings.FieldsFunc(cfg["to"], func(r rune) bool { return r == ',' || r == '|' || r == ' ' })
	apiBase := strings.TrimRight(cfg["api_base"], "/")
	if apiBase == "" {
		apiBase = "https://dysmsapi.aliyuncs.com"
	}
	region := cfg["region"]
	if region == "" {
		region = "cn-hangzhou"
	}
	contentVar := cfg["content_var"]
	if contentVar == "" {
		contentVar = "content"
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel sms_aliyun: proxy: %w", err)
	}
	a := &aliyunSMS{
		akID: akID, akSecret: akSecret, signName: signName, templateCode: tpl,
		contentVar: contentVar, region: region, apiBase: apiBase, phones: to, client: client,
	}
	a.send = func(ctx context.Context, reqURL string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := a.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		return io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	}
	return a, nil
}

func (a *aliyunSMS) Name() string { return "sms_aliyun" }

func (a *aliyunSMS) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (a *aliyunSMS) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(strings.Join(a.phones, ","), "to", "sms_aliyun"); err != nil {
		return err
	}
	content := strings.TrimSpace(msg.Title + " " + msg.Body)
	if msg.Resolved {
		content = "【已恢复】" + msg.Title
	}
	if len([]rune(content)) > 500 {
		content = runeTruncate(content, 499) + "…" // rune-safe: never split a UTF-8 sequence
	}
	tplParam, err := json.Marshal(map[string]string{a.contentVar: content})
	if err != nil {
		return fmt.Errorf("sms_aliyun: template param: %w", err)
	}
	var firstErr error
	for _, phone := range a.phones {
		if err := a.sendOne(ctx, phone, string(tplParam)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue // try the remaining numbers; report the first failure
		}
	}
	return firstErr
}

// sendOne performs one signed SendSms RPC for one phone number.
func (a *aliyunSMS) sendOne(ctx context.Context, phone, tplParam string) error {
	params := map[string]string{
		"AccessKeyId":      a.akID,
		"Action":           "SendSms",
		"Format":           "JSON",
		"PhoneNumbers":     phone,
		"RegionId":         a.region,
		"SignName":         a.signName,
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   uuid.NewString(),
		"SignatureVersion": "1.0",
		"TemplateCode":     a.templateCode,
		"TemplateParam":    tplParam,
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"Version":          "2017-05-25",
	}
	canonical := canonicalQuery(params)
	stringToSign := "GET&" + pct("/") + "&" + pct(canonical)
	mac := hmac.New(sha1.New, []byte(a.akSecret+"&")) // #nosec G505 -- the Aliyun RPC signature mandates HMAC-SHA1; protocol requirement, not a cipher choice
	mac.Write([]byte(stringToSign))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	reqURL := a.apiBase + "/?" + canonical + "&Signature=" + pct(signature)
	body, err := a.send(ctx, reqURL)
	if err != nil {
		return fmt.Errorf("sms_aliyun: request: %w", err)
	}
	var out struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
		BizID   string `json:"BizId"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fmt.Errorf("sms_aliyun: response not JSON (%d bytes)", len(body))
	}
	if out.Code != "OK" {
		// error carries only the API's own code/message — never credentials
		return fmt.Errorf("sms_aliyun: %s: %s", out.Code, out.Message)
	}
	return nil
}

// canonicalQuery renders the sorted, percent-encoded query string the
// Aliyun RPC signature is computed over.
func canonicalQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+pct(params[k]))
	}
	return strings.Join(parts, "&")
}

// pct percent-encodes per RFC 3986 (unreserved = A-Z a-z 0-9 - _ . ~),
// which is what the Aliyun RPC signature requires — url.QueryEscape's
// `+`-for-space and `*`-passthrough are the differences that break it.
func pct(s string) string {
	s = url.QueryEscape(s)
	s = strings.ReplaceAll(s, "+", "%20")
	s = strings.ReplaceAll(s, "%7E", "~")
	s = strings.ReplaceAll(s, "*", "%2A")
	return s
}
