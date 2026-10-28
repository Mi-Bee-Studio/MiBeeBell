package bellapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSeverityRank(t *testing.T) {
	assert.Equal(t, 1, SeverityRank(SeverityInfo))
	assert.Equal(t, 2, SeverityRank(SeverityWarning))
	assert.Equal(t, 3, SeverityRank(SeverityError))
	assert.Equal(t, 4, SeverityRank(SeverityCritical))
	assert.Equal(t, 0, SeverityRank("bogus"))
}

func TestStageString(t *testing.T) {
	assert.Equal(t, "pre_route", StagePreRoute.String())
	assert.Equal(t, "post_route", StagePostRoute.String())
	assert.Equal(t, "pre_dispatch", StagePreDispatch.String())
	assert.Equal(t, "unknown", Stage(99).String())
}

func TestAutoDedupKey(t *testing.T) {
	assert.Equal(t, "mibee-nvr/health.lost/cam-1", AutoDedupKey("mibee-nvr", "health.lost", "cam-1"))
}

func TestEventIsResolved(t *testing.T) {
	assert.False(t, (&Event{}).IsResolved())
}

func TestNewEventIDUniqueAndShaped(t *testing.T) {
	a, b := NewEventID(), NewEventID()
	assert.NotEqual(t, a, b)
	assert.Len(t, a, 36, "uuid string form")
}
