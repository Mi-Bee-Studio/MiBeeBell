package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tvoiceCapture struct {
	mu     sync.Mutex
	forms  []url.Values
	users  []string
	passes []string
}

func tvoiceSrv(t *testing.T, code int) (*httptest.Server, *tvoiceCapture) {
	t.Helper()
	cap := &tvoiceCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		u, p, _ := r.BasicAuth()
		cap.mu.Lock()
		cap.forms = append(cap.forms, r.PostForm)
		cap.users = append(cap.users, u)
		cap.passes = append(cap.passes, p)
		cap.mu.Unlock()
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"sid":"CA1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestTwilioVoiceCall(t *testing.T) {
	srv, cap := tvoiceSrv(t, http.StatusCreated)
	ch, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC123", "auth_token": "t0k3n",
		"from": "+15000000000", "to": "+8613800000000", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "CRITICAL: 机柜温度过高", Body: "温度超过阈值 & 需要处理 <立即>",
		Severity: bellapi.SeverityCritical, Lang: "zh-CN"}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	require.Len(t, cap.forms, 1)
	assert.Equal(t, "AC123", cap.users[0])
	assert.Equal(t, "t0k3n", cap.passes[0])
	assert.Equal(t, "+8613800000000", cap.forms[0].Get("To"))
	assert.Equal(t, "+15000000000", cap.forms[0].Get("From"))
	twiml := cap.forms[0].Get("Twiml")
	assert.Contains(t, twiml, "<Response><Say language=\"zh-CN\">")
	assert.Contains(t, twiml, "&")
	assert.Contains(t, twiml, "&lt;立即&gt;", "XML special characters are escaped")
}

func TestTwilioVoiceEnglishDefault(t *testing.T) {
	srv, cap := tvoiceSrv(t, http.StatusCreated)
	ch, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC123", "auth_token": "t0k3n",
		"from": "+15000000000", "to": "+1500000001", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "Server down", Body: "check now", Severity: bellapi.SeverityCritical}))
	cap.mu.Lock()
	defer cap.mu.Unlock()
	assert.Contains(t, cap.forms[0].Get("Twiml"), "language=\"en-US\"")
}

func TestTwilioVoiceEmptyTo(t *testing.T) {
	srv, _ := tvoiceSrv(t, http.StatusCreated)
	ch, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC123", "auth_token": "t0k3n",
		"from": "+15000000000", "api_base": srv.URL})
	require.NoError(t, err, "to is recipient-optional at build")
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestTwilioVoiceBuildErrors(t *testing.T) {
	_, err := Build("twilio_voice", map[string]string{"auth_token": "t", "from": "+1"})
	assert.ErrorContains(t, err, `"account_sid"`)
	_, err = Build("twilio_voice", map[string]string{"account_sid": "AC", "from": "+1"})
	assert.ErrorContains(t, err, `"auth_token"`)
	_, err = Build("twilio_voice", map[string]string{"account_sid": "AC", "auth_token": "t"})
	assert.ErrorContains(t, err, `"from"`)
}

func TestTwilioVoiceErrorPasses(t *testing.T) {
	srv, _ := tvoiceSrv(t, http.StatusBadRequest)
	ch, err := Build("twilio_voice", map[string]string{
		"account_sid": "AC123", "auth_token": "t0k3n",
		"from": "+15000000000", "to": "+1500000001", "api_base": srv.URL})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "http 400")
	assert.NotContains(t, err.Error(), "t0k3n")
}
