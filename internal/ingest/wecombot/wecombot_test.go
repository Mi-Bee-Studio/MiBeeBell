package wecombot

import (
	"testing"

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
		`{"msgtype":"text","text":{"content":"CPU 92%\nnode-3 持续 5 分钟高于阈值","mentioned_list":["@all"]}}`)
	assert.Equal(t, "CPU 92%", title, "first line is the title")
	assert.Equal(t, "node-3 持续 5 分钟高于阈值", text)
	assert.Equal(t, "text", tags["wecom.msgtype"])
	assert.Equal(t, "@all", tags["wecom.mentioned"])
}

func TestMarkdownMessage(t *testing.T) {
	title, text, _ := decode(t, `{"msgtype":"markdown","markdown":{"content":"**磁盘告警**\n/data 使用率 95%"}}`)
	assert.Equal(t, "**磁盘告警**", title, "markdown markers are kept raw — rendering strips them later")
	assert.Contains(t, text, "95%")
}

func TestNewsAndTemplateCard(t *testing.T) {
	title, _, tags := decode(t,
		`{"msgtype":"news","news":{"articles":[{"title":"巡检完成","description":"0 异常","url":"https://example.com/r"}]}}`)
	assert.Equal(t, "巡检完成 — 0 异常", title)
	assert.Equal(t, "https://example.com/r", tags["wecom.news_url"])

	title, _, _ = decode(t, `{"msgtype":"template_card","template_card":{"title":"值班交接","description":"今晚 20:00 起"}}`)
	assert.Equal(t, "值班交接", title)
}

func TestUnsupportedMsgtypeAndEmptyContent(t *testing.T) {
	payloadErr(t, `{"msgtype":"image","image":{"base64":"x"}}`, 40008)
	payloadErr(t, `{"msgtype":"text","text":{"content":""}}`, 40008)
	assert.Equal(t, 40008, CodeBadMsgType, "exported platform code")
}

func TestBadJSON(t *testing.T) {
	payloadErr(t, `not json`, 40001)
}
