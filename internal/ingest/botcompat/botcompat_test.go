package botcompat

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestPayloadErrorMessage(t *testing.T) {
	err := &PayloadError{Code: 9498, Message: "invalid sign"}
	assert.Equal(t, "invalid sign", err.Error())
}

func TestLimiterBurstAndRefill(t *testing.T) {
	l := NewLimiter()
	now := time.Now()
	var allowed int
	for i := 0; i < 125; i++ {
		if l.Allow("tok", now) {
			allowed++
		}
	}
	assert.Equal(t, 120, allowed, "burst 120 allowed before exhaustion")

	// advancing the clock by a second refills 5 tokens
	later := now.Add(time.Second)
	assert.True(t, l.Allow("tok", later), "refill grants new budget")
	assert.True(t, l.Allow("other", later), "a fresh key starts with a full burst")
}

func TestSplitTitleBody(t *testing.T) {
	title, body := SplitTitleBody("第一行\n第二行\n第三行")
	assert.Equal(t, "第一行", title)
	assert.Equal(t, "第二行\n第三行", body)

	title, body = SplitTitleBody("只有一行")
	assert.Equal(t, "只有一行", title)
	assert.Equal(t, "只有一行", body, "single line keeps whole text in both")

	title, body = SplitTitleBody("\n\n跳过空行取首个非空\n其余")
	assert.Equal(t, "跳过空行取首个非空", title)
	assert.Equal(t, "其余", body)

	long := strings.Repeat("长", 130)
	title, _ = SplitTitleBody(long)
	assert.Len(t, []rune(title), 121, "120 runes + ellipsis")
	assert.True(t, strings.HasSuffix(title, "…"))
}
