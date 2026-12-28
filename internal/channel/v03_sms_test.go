package channel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #115: Aliyun SMS truncation must cut on rune boundaries — a 500+ Chinese
// character body must stay valid UTF-8 and within the 500-rune limit.
func TestAliyunSMSRuneTruncate(t *testing.T) {
	var gotTplParam string
	ch, err := channel.Build("sms_aliyun", withTestBase(t, aliyunConfig(), func(w http.ResponseWriter, r *http.Request) {
		gotTplParam = r.URL.Query().Get("TemplateParam")
		_, _ = w.Write([]byte(`{"Code":"OK"}`))
	}))
	require.NoError(t, err)
	longBody := strings.Repeat("中文告警内容", 130) // 780 runes
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "【错误】磁盘满", Body: longBody, Severity: bellapi.SeverityError,
	}))
	var tpl map[string]string
	require.NoError(t, json.Unmarshal([]byte(gotTplParam), &tpl))
	content := tpl["content"]
	assert.True(t, utf8.ValidString(content), "truncated SMS content must stay valid UTF-8")
	assert.LessOrEqual(t, utf8.RuneCountInString(content), 500)
	assert.True(t, strings.HasSuffix(content, "…"))
}
