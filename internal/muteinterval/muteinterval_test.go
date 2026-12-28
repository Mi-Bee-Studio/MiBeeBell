package muteinterval

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateAndActive(t *testing.T) {
	require.NoError(t, Validate("23:00-06:00", "Asia/Shanghai", []string{"2026-12-31"}))
	assert.Error(t, Validate("25:00-06:00", "", nil))
	assert.Error(t, Validate("23:00-06:00", "Bad/Zone", nil))
	assert.Error(t, Validate("23:00-06:00", "", []string{"2026/12/31"}))
	loc, _ := time.LoadLocation("Asia/Shanghai")
	at := func(h, m int, day int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, loc) }
	assert.True(t, Active("23:00-06:00", "Asia/Shanghai", nil, at(23, 30, 30)))
	assert.True(t, Active("23:00-06:00", "Asia/Shanghai", nil, at(5, 59, 30)))
	assert.False(t, Active("23:00-06:00", "Asia/Shanghai", nil, at(6, 0, 30)))
	assert.False(t, Active("23:00-06:00", "Asia/Shanghai", []string{"2026-12-30"}, at(23, 30, 30)))
	assert.True(t, Active("09:00-17:00", "UTC", nil, time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)))
	assert.False(t, Active("bogus", "", nil, time.Now()))
}
