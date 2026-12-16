package channel

import (
	"context"
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// #72 follow-up, applied across every channel with a recipient key: the
// per-person field is optional at build time (subscriptions lay the
// subscriber's value over it) and required at send time (explicit,
// audit-visible error — never a silent no-op).
func TestRecipientOptionalAtBuildRequiredAtSend(t *testing.T) {
	cases := []struct {
		typeName string
		key      string
		extra    map[string]string // service credentials that stay required
	}{
		{"webhook", "url", nil},
		{"bark", "key", nil},
		{"ntfy", "topic", nil},
		{"pushover", "user", map[string]string{"token": "t"}},
		{"telegram", "chat_id", map[string]string{"token": "t"}},
		{"twilio", "to", map[string]string{"account_sid": "ACxxxx", "auth_token": "t", "from": "+15000000000"}},
		{"line", "to", map[string]string{"token": "t"}},
		{"sms_aliyun", "to", map[string]string{"access_key_id": "id", "access_key_secret": "sec", "sign_name": "MiBee", "template_code": "SMS_1"}},
	}
	for _, tc := range cases {
		ch, err := Build(tc.typeName, tc.extra)
		if err != nil {
			t.Fatalf("%s: build with empty recipient: %v", tc.typeName, err)
		}
		err = ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		if err == nil {
			t.Fatalf("%s: send with empty recipient: want explicit error, got nil", tc.typeName)
		}
		if !strings.Contains(err.Error(), "recipient") || !strings.Contains(err.Error(), `"`+tc.key+`"`) {
			t.Fatalf("%s: send error must name the recipient key (audit-visible), got: %v", tc.typeName, err)
		}
	}
}

// A filled recipient still builds AND the same config with the recipient
// present must not trip the send-time guard (guards the guard against
// over-matching, e.g. whitespace-trimmed values).
func TestRecipientPresentSendsPastGuard(t *testing.T) {
	// bark with a key: Send proceeds past the guard (fails later at the
	// network layer — not exercised here; we only assert the guard itself
	// via mustRecipient, the shared seam).
	for _, v := range []string{"x", " a ", "a,b"} {
		if err := mustRecipient(v, "to", "smtp"); err != nil {
			t.Fatalf("mustRecipient(%q): unexpected error: %v", v, err)
		}
	}
	for _, v := range []string{"", "   "} {
		if err := mustRecipient(v, "to", "smtp"); err == nil {
			t.Fatalf("mustRecipient(%q): want error, got nil", v)
		}
	}
}
