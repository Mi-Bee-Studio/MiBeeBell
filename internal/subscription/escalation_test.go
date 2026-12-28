package subscription

import (
	"context"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/dispatch"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// EscalationExpansion: when a rule escalates, its escalate_to entries may
// name a subscription with an @ prefix — that person gets paged too
// (critical bypasses quiet hours, because an escalation IS the loud path).
// Quiet-hours subscribers whose selector matches the notification are held
// like any other delivery; the @-paged one never is.
func TestEscalationExpansion(t *testing.T) {
	db, svc, _ := setup(t)
	paged := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.Match = "值班", "23:00-07:00", rule.Match{Source: "nothing-matches"}
		s.Overrides = map[string]string{"topic": "duty"}
	}))
	quiet := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours = "夜班", "11:00-13:00" // quiet at 12:00
	}))
	require.NoError(t, svc.Reload(context.Background()))

	ev := &bellapi.Event{Source: "nvr", Severity: "critical", Title: "宕机", DedupKey: "k"}
	n := notify(t, db, ev, at("12:00"))
	targets := svc.EscalationExpansion(context.Background(), n, ev, []string{"phone", "@值班", "@missing", "@夜班"})
	require.Len(t, targets, 3, "phone + both @persons (a missing @entry is skipped)")
	assert.Equal(t, dispatch.Target{Channel: "phone"}, targets[0], "plain channel entries pass through untouched")
	assert.Equal(t, dispatch.Target{Channel: "push", Overrides: map[string]string{"topic": "duty"},
		SubscriptionID: paged.ID}, targets[1], "@entry → the person's destination, quiet hours bypassed")
	assert.Contains(t, targets, dispatch.Target{Channel: "push", SubscriptionID: quiet.ID},
		"a @entry pages that person even while their quiet hours run (escalation is the loud path)")
	assert.Equal(t, map[int64]string{paged.ID: store.RecipientQueued, quiet.ID: store.RecipientQueued},
		ledger(t, db, n.ID), "both @-paged deliveries are recorded (queued until the dispatcher settles)")

	// an escalation with no @ entries and no matching subscribers
	n2 := notify(t, db, &bellapi.Event{Source: "nvr", Severity: "critical", Title: "x", DedupKey: "k2"}, at("12:01"))
	assert.Equal(t, []dispatch.Target{{Channel: "phone"}}, svc.EscalationExpansion(context.Background(), n2, ev, []string{"phone"}))
}

// #114: a pruned event leaves ev == nil at escalation time — the sweeper
// must not panic, and the @-person ledger row still records the delivery
// with an empty dedup key.
func TestEscalationExpansionNilEventDoesNotPanic(t *testing.T) {
	db, svc, _ := setup(t)
	paged := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours = "值班", "23:00-07:00"
	}))
	require.NoError(t, svc.Reload(context.Background()))
	ev := &bellapi.Event{Source: "nvr", Severity: "critical", Title: "宕机", DedupKey: "k"}
	n := notify(t, db, ev, at("12:00"))
	var targets []dispatch.Target
	require.NotPanics(t, func() {
		targets = svc.EscalationExpansion(context.Background(), n, nil, []string{"@值班"})
	})
	require.Len(t, targets, 1)
	assert.Equal(t, paged.ID, targets[0].SubscriptionID)
	assert.Equal(t, map[int64]string{paged.ID: store.RecipientQueued}, ledger(t, db, n.ID))
}

// EscalationExpansion ignores a @entry whose subscription no longer
// exists (deleted between rule edit and escalation fire).
func TestEscalationExpansionMissingPerson(t *testing.T) {
	db, svc, _ := setup(t)
	require.NoError(t, svc.Reload(context.Background()))
	ev := &bellapi.Event{Source: "nvr", Severity: "critical", Title: "x", DedupKey: "k"}
	n := notify(t, db, ev, at("12:00"))
	assert.Equal(t, []dispatch.Target{{Channel: "phone"}},
		svc.EscalationExpansion(context.Background(), n, ev, []string{"phone", "@gone"}))
}

// EscalationQuietTargets: a subscriber whose selector matches the
// escalated notification is held/dropped per their quiet hours — the
// escalation must not wake someone who chose not to be woken by this
// class of alert, but the ledger still records their share.
func TestEscalationQuietTargets(t *testing.T) {
	db, svc, _ := setup(t)
	// critical with CriticalBypass on would break through: turn the bypass
	// OFF so the escalation-time quiet behaviour is what is under test
	quiet := addSub(t, db, sub(func(s *store.Subscription) {
		s.Name, s.QuietHours, s.QuietDigest, s.CriticalBypass = "夜班", "11:00-13:00", true, false
	}))
	require.NoError(t, svc.Reload(context.Background()))

	ev := &bellapi.Event{Source: "nvr", Severity: "critical", Title: "宕机", DedupKey: "k"}
	n := notify(t, db, ev, at("12:00"))
	held := svc.Expand(context.Background(), n, ev)
	assert.Empty(t, held, "no critical bypass: even critical is held")
	assert.Equal(t, map[int64]string{quiet.ID: store.RecipientHeld}, ledger(t, db, n.ID))
}
