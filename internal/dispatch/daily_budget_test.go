package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyBudgetParse(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	for name, cfg := range map[string]string{
		"paid1": `{"daily_budget_events":"1"}`,
		"paid0": `{"daily_budget_events":"0"}`,
		"bad":   `{"daily_budget_events":"abc"}`,
		"plain": `{}`,
	} {
		require.NoError(t, db.InsertChannel(ctx, &store.Channel{
			Name: name, Type: "test_ok", ConfigJSON: cfg, Enabled: true}))
	}
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(ctx))
	defer d.Close()
	assert.Equal(t, 1, d.dailyBudget("paid1"))
	assert.Equal(t, 0, d.dailyBudget("paid0"))
	assert.Equal(t, 0, d.dailyBudget("bad"))
	assert.Equal(t, 0, d.dailyBudget("plain"))
	assert.Equal(t, 0, d.dailyBudget("ghost"))
}

func TestDailyBudgetSkipsWhenReached(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.InsertChannel(ctx, &store.Channel{
		Name: "paid", Type: "test_ok", ConfigJSON: `{"daily_budget_events":"1"}`, Enabled: true}))
	fixed := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	d := New(Config{Store: db, RetryBase: time.Millisecond, Clock: func() time.Time { return fixed }})
	require.NoError(t, d.Reload(ctx))
	defer d.Close()

	n1, n2 := notif(), notif()
	persistNotif(t, db, n1)
	persistNotif(t, db, n2)
	d.Notify(n1, []string{"paid"}, nil)
	d.Notify(n2, []string{"paid"}, nil)

	waitDelivery := func(nid string) store.Delivery {
		var row store.Delivery
		require.Eventually(t, func() bool {
			rows, err := db.ListDeliveries(ctx, nid, 10)
			if err != nil || len(rows) != 1 {
				return false
			}
			row = rows[0]
			return true
		}, 3*time.Second, 10*time.Millisecond)
		return row
	}
	first := waitDelivery(n1.ID)
	assert.Equal(t, "sent", first.Status, "budget 1: the first event of the day delivers")
	second := waitDelivery(n2.ID)
	assert.Equal(t, "skipped:daily_budget", second.Status, "budget 1: the second event trips")
}

func TestDailyBudgetAbsentOrUnparsableDelivers(t *testing.T) {
	for _, cfg := range []string{`{}`, `{"daily_budget_events":"abc"}`, `{"daily_budget_events":"-3"}`} {
		db := newTestDB(t)
		ctx := context.Background()
		require.NoError(t, db.InsertChannel(ctx, &store.Channel{
			Name: "ch", Type: "test_ok", ConfigJSON: cfg, Enabled: true}))
		d := New(Config{Store: db, RetryBase: time.Millisecond})
		require.NoError(t, d.Reload(ctx))
		n := notif()
		persistNotif(t, db, n)
		d.Notify(n, []string{"ch"}, nil)
		require.Eventually(t, func() bool {
			rows, err := db.ListDeliveries(ctx, n.ID, 10)
			return err == nil && len(rows) == 1 && rows[0].Status == "sent"
		}, 3*time.Second, 10*time.Millisecond, "cfg %s must not gate", cfg)
		d.Close()
	}
}
