package simple

// 覆盖率补齐：优先级字符串/未知词、对象形态 tags、header 模式回退分支。

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func liftRaw(s string) json.RawMessage { return json.RawMessage(s) }

// 数字字符串与未知词的优先级分支。
func TestLiftSeverityFromPriorityStrings(t *testing.T) {
	assert.Equal(t, bellapi.SeverityWarning, SeverityFromPriority(liftRaw(`"4"`)), "数字字符串 4 → warning")
	assert.Equal(t, bellapi.SeverityCritical, SeverityFromPriority(liftRaw(`"9"`)), "数字字符串 9 → critical")
	assert.Equal(t, bellapi.SeverityInfo, SeverityFromPriority(liftRaw(`" 1 "`)), "带空白的数字字符串 → info")
	assert.Empty(t, SeverityFromPriority(liftRaw(`"bogus"`)), "未知词返回空串")
	assert.Empty(t, SeverityFromPriority(liftRaw(`true`)), "布尔不匹配任何形状返回空串")
}

// gotify extras 的对象形态 tags：字符串直取、数值/布尔字符串化、null 跳过。
func TestLiftTagsFromRawObject(t *testing.T) {
	tags := TagsFromRaw(liftRaw(`{"client::display":"sound","retries":3,"enabled":true,"nothing":null}`))
	assert.Equal(t, "sound", tags["client::display"])
	assert.Equal(t, "3", tags["retries"], "数值对象字段字符串化")
	assert.Equal(t, "true", tags["enabled"], "布尔对象字段字符串化")
	_, ok := tags["nothing"]
	assert.False(t, ok, "null 字段跳过")

	assert.Empty(t, TagsFromRaw(nil), "空 raw 返回空表")
	assert.Empty(t, TagsFromRaw(liftRaw(`123`)), "非数组非对象返回空表")
}

// jsonNumberToString 的序列化失败兜底。
func TestLiftJsonNumberToStringError(t *testing.T) {
	assert.Empty(t, jsonNumberToString(make(chan int)), "不可序列化值返回空串")
	assert.Equal(t, "42", jsonNumberToString(42))
}

// errSimple.Error() 文案。
func TestLiftErrSimpleMessage(t *testing.T) {
	assert.Contains(t, errEmpty.Error(), "title")
}

// header 模式回退：无优先级 → info；空标题 → 占位标题。
func TestLiftHeaderModeFallbacks(t *testing.T) {
	ev, err := ParseHeaderMode("", "only message", "", "", "topic-x", "n", zeroTime())
	require.NoError(t, err)
	assert.Equal(t, "notification", ev.Title, "空标题回退占位")
	assert.Equal(t, bellapi.SeverityInfo, ev.Severity, "无优先级回退 info")
	assert.Equal(t, "topic-x", ev.SourceRef)
	assert.Equal(t, "simple/notification/topic-x", ev.DedupKey)

	// 空白优先级词不炸：未知词 → info
	ev2, err := ParseHeaderMode("t", "m", "bogus", "", "topic-y", "n", zeroTime())
	require.NoError(t, err)
	assert.Equal(t, bellapi.SeverityInfo, ev2.Severity, "未知优先级词回退 info")

	// 大写标签统一小写
	ev3, err := ParseHeaderMode("t", "m", "", " Warning , disk ", "topic-z", "n", time.Unix(0, 0).UTC())
	require.NoError(t, err)
	assert.Equal(t, bellapi.SeverityWarning, ev3.Severity, "X-Tags 严重词参与判定")
	assert.Equal(t, "", ev3.Tags["tag_disk"], "普通标签保持空值形态")
}
