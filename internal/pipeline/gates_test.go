package pipeline

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestStore opens a migrated file-backed sqlite database.
func newTestStore(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "gate.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func frozenClock(t time.Time) func() time.Time { return func() time.Time { return t } }

func evOf(key string, at time.Time) *bellapi.Event {
	return &bellapi.Event{
		ID: bellapi.NewEventID(), Source: "mibee-nvr", SourceRef: "cam-1",
		Type: "health.lost", Severity: bellapi.SeverityError,
		Title: "cam-1 down", DedupKey: key, FiredAt: at, CreatedAt: at,
	}
}

func TestSilenceGateWindows(t *testing.T) {
	now := time.Date(2026, 10, 23, 2, 30, 0, 0, time.Local)
	clock := frozenClock(now)
	list := []store.Silence{
		// absolute window covering now, matching source
		{ID: 1, Match: rule.Match{Source: "mibee-nvr"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		// absolute window covering now, NOT matching
		{ID: 2, Match: rule.Match{Source: "prometheus"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		// absolute window expired
		{ID: 3, Match: rule.Match{Source: "mibee-nvr"}, StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour)},
		// daily window NOT covering now (02:30 is outside)
		{ID: 5, Match: rule.Match{}, CronExpr: "05:00-06:00"},
	}
	g := newSilenceGate(func(context.Context) ([]store.Silence, error) { return list, nil }, nil, clock)

	ev := evOf("k", now)
	d, err := g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Drop, "matched active absolute window")
	assert.Contains(t, d.Reason, "#1")

	ev.Source = "mibee-steward"
	d, err = g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "silence #1 does not match other sources")

	// daily windows: 02:00-03:00 covers 02:30; 23:00-03:00 wraps midnight
	ev.Source = "mibee-nvr"
	list[0].EndsAt = now.Add(-time.Minute) // expire the absolute window
	list[3].CronExpr = "02:00-03:00"
	d, err = g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Drop, "daily window 02:00-03:00 covers 02:30")
	assert.Contains(t, d.Reason, "#5")

	list[3].CronExpr = "23:00-03:00"
	d, err = g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.True(t, d.Drop, "midnight-wrapping window covers 02:30")

	list[3].CronExpr = "03:00-05:00"
	d, err = g.Process(context.Background(), ev, nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "no active window at all")

	// resolved events are never silenced
	rt := now
	resolved := evOf("k", now)
	resolved.ResolvedAt = &rt
	list[3].CronExpr = "02:00-03:00"
	d, err = g.Process(context.Background(), resolved, nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "resolved bypasses silence")
}

func TestSilenceGateFailsOpen(t *testing.T) {
	now := time.Now()
	g := newSilenceGate(func(context.Context) ([]store.Silence, error) {
		return nil, assert.AnError
	}, nil, frozenClock(now))
	d, err := g.Process(context.Background(), evOf("k", now), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop, "lookup error must not eat alerts")
}

func TestDedupGateMergesWithinWindow(t *testing.T) {
	base := time.Now()
	now := base
	clock := func() time.Time { return now } // mutable: the window slides
	db := newTestStore(t)
	g := newDedupGate(db, time.Minute, clock)
	st := NewState(clock)
	rl := &rule.Rule{ID: 1, DedupSeconds: 60}
	st.SetRule(rl)

	ev := evOf("dk", base)
	d, err := g.Process(context.Background(), ev, st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "first in window passes")

	now = base.Add(10 * time.Second)
	d, err = g.Process(context.Background(), evOf("dk", now), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "repeat within window drops")
	assert.Contains(t, d.Reason, "×2")

	now = base.Add(70 * time.Second)
	d, err = g.Process(context.Background(), evOf("dk", now), st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "new window passes again")

	// other keys unaffected
	now = base.Add(20 * time.Second)
	d, err = g.Process(context.Background(), evOf("dk2", now), st)
	require.NoError(t, err)
	assert.False(t, d.Drop)

	// resolved bypasses
	rt := base
	resolved := evOf("dk", base.Add(20*time.Second))
	resolved.ResolvedAt = &rt
	d, err = g.Process(context.Background(), resolved, st)
	require.NoError(t, err)
	assert.False(t, d.Drop)
}

func TestCooldownGatePerRefAndRestart(t *testing.T) {
	base := time.Now()
	db := newTestStore(t)
	ctx := context.Background()

	// rule must exist in the DB: the restart path reads its persisted anchor
	rl := &rule.Rule{Name: "cooldown-test", Match: rule.Match{Source: "mibee-nvr"},
		Channels: []string{"c"}, CooldownSeconds: 300, NotifyResolved: true, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, rl))

	g := newCooldownGate(db, nil, frozenClock(base))
	st := NewState(frozenClock(base))
	rl2 := &rule.Rule{ID: rl.ID, CooldownSeconds: 300}
	st.SetRule(rl2)

	// no anchor yet → pass
	d, err := g.Process(ctx, evOf("k1", base), st)
	require.NoError(t, err)
	assert.False(t, d.Drop)

	// mark rule triggered 1 min ago → restart path throttles
	require.NoError(t, db.UpdateRuleLastTriggered(ctx, rl.ID, base.Add(-time.Minute)))
	d, err = g.Process(ctx, evOf("k1", base), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "restart anchor throttles")
	assert.Contains(t, d.Reason, "restart")

	// anchor expired → in-memory per-ref map applies
	require.NoError(t, db.UpdateRuleLastTriggered(ctx, rl.ID, base.Add(-10*time.Minute)))
	g.MarkPassed(rl.ID, evOf("k1", base), base.Add(-time.Minute)) // evOf = mibee-nvr / cam-1
	ev := evOf("k1", base)
	ev.SourceRef = "cam-1"
	d, err = g.Process(ctx, ev, st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "same rule×ref throttled")
	assert.Contains(t, d.Reason, "ref)")

	ev2 := evOf("k1", base)
	ev2.SourceRef = "cam-2"
	d, err = g.Process(ctx, ev2, st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "different ref never throttled by another ref")

	// resolved bypasses
	rt := base
	resolved := evOf("k1", base)
	resolved.SourceRef = "cam-1"
	resolved.ResolvedAt = &rt
	d, err = g.Process(ctx, resolved, st)
	require.NoError(t, err)
	assert.False(t, d.Drop)
}

// TestCooldownAnchorFromThisProcessDoesNotCrossRefs pins the in-process
// contract: a pass by one ref persists the rule anchor (runner behaviour),
// but that anchor must not throttle a different ref's first alert — only an
// anchor left by a previous run (restart) throttles the whole rule. Before
// the fix the second camera's (or, under a shared expression rule, the
// other team's) first alert was dropped as "restart anchor".
func TestCooldownAnchorFromThisProcessDoesNotCrossRefs(t *testing.T) {
	base := time.Now().Truncate(time.Millisecond)
	db := newTestStore(t)
	ctx := context.Background()
	rl := &rule.Rule{Name: "shared", Match: rule.Match{Expr: "zone = lab"},
		Channels: []string{"c"}, CooldownSeconds: 300, NotifyResolved: true, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, rl))

	now := base
	clock := func() time.Time { return now }
	g := newCooldownGate(db, nil, clock)
	st := NewState(clock)
	st.SetRule(&rule.Rule{ID: rl.ID, CooldownSeconds: 300})

	refEv := func(ref string) *bellapi.Event {
		ev := evOf("k-"+ref, now)
		ev.SourceRef = ref
		return ev
	}
	pass := func(ref string) { // what the runner does after the gates pass
		g.MarkPassed(rl.ID, refEv(ref), now)
		require.NoError(t, db.UpdateRuleLastTriggered(ctx, rl.ID, now))
	}

	now = base.Add(time.Second)
	d, err := g.Process(ctx, refEv("cam-a"), st)
	require.NoError(t, err)
	require.False(t, d.Drop)
	pass("cam-a")

	now = base.Add(4 * time.Second)
	d, err = g.Process(ctx, refEv("sw-team-b"), st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "another ref's first alert passes in-process: %s", d.Reason)

	d, err = g.Process(ctx, refEv("cam-a"), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "the same ref is still throttled")
	assert.Contains(t, d.Reason, "(ref)")

	// a restart (new gate, empty per-ref memory) honours the persisted anchor
	now = base.Add(10 * time.Second)
	g2 := newCooldownGate(db, nil, clock)
	d, err = g2.Process(ctx, refEv("cam-new"), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "anchor from the previous run throttles the whole rule")
	assert.Contains(t, d.Reason, "restart anchor")
}

// A resolve closes the occurrence: a firing right after it is a new
// occurrence, not a duplicate — before the fix a fault→recovery→fault flap
// inside the dedup window lost the second fault here, before it could even
// reach the cooldown's deferral.
func TestDedupGateForgetsKeyOnResolve(t *testing.T) {
	base := time.Now()
	now := base
	clock := func() time.Time { return now }
	g := newDedupGate(newTestStore(t), time.Minute, clock)
	st := NewState(clock)
	st.SetRule(&rule.Rule{ID: 1, DedupSeconds: 60})
	ctx := context.Background()

	d, err := g.Process(ctx, evOf("dk", now), st)
	require.NoError(t, err)
	require.False(t, d.Drop)

	now = base.Add(10 * time.Second)
	rt := now
	resolved := evOf("dk", now)
	resolved.ResolvedAt = &rt
	d, err = g.Process(ctx, resolved, st)
	require.NoError(t, err)
	require.False(t, d.Drop, "resolves always pass dedup")

	now = base.Add(20 * time.Second)
	d, err = g.Process(ctx, evOf("dk", now), st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "a fault after the recovery is a new occurrence: %s", d.Reason)

	now = base.Add(25 * time.Second)
	d, err = g.Process(ctx, evOf("dk", now), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "repeats of the new occurrence still merge")
}

// Cooldown accounting is per (rule × source × source_ref): ref-less events
// of two different sources under one catch-all rule never throttle each
// other (docs/pipeline.md §2.3 "不同设备/来源互不压制") — before the fix two
// heartbeat sources timing out together lost the second outage.
func TestCooldownKeyIncludesSource(t *testing.T) {
	base := time.Now()
	db := newTestStore(t)
	ctx := context.Background()
	rl := &rule.Rule{Name: "catch-all", Channels: []string{"c"}, CooldownSeconds: 300, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, rl))
	g := newCooldownGate(db, nil, frozenClock(base))
	st := NewState(frozenClock(base))
	st.SetRule(&rule.Rule{ID: rl.ID, CooldownSeconds: 300})

	refless := func(source string) *bellapi.Event {
		ev := evOf(source+"/heartbeat.timeout", base)
		ev.Source, ev.SourceRef = source, ""
		return ev
	}
	g.MarkPassed(rl.ID, refless("nvr"), base.Add(-time.Minute))

	d, err := g.Process(ctx, refless("backup"), st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "another source is never throttled by this one: %s", d.Reason)

	d, err = g.Process(ctx, refless("nvr"), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "the same source+ref is throttled")
}

// notified records an event plus its notification, i.e. something the user
// has seen (newest notification of a key = what the user last saw).
func notified(t *testing.T, db *store.DB, ev *bellapi.Event) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, db.InsertEvent(ctx, ev))
	require.NoError(t, db.InsertNotification(ctx, &store.Notification{
		ID: bellapi.NewEventID(), EventID: ev.ID, Severity: ev.Severity, Title: ev.Title, CreatedAt: ev.CreatedAt}))
}

// What the user last saw decides what a cooldown drop means: a key last
// seen RESOLVED is re-opening (a state change the user has not seen) →
// deferred to the window end; a key last seen firing is a repeat → dropped;
// a key never seen keeps the anti-flap drop across keys.
func TestCooldownDefersReopenedAlertOnly(t *testing.T) {
	base := time.Now().Truncate(time.Millisecond)
	db := newTestStore(t)
	ctx := context.Background()
	rl := &rule.Rule{Name: "r", Channels: []string{"c"}, CooldownSeconds: 300, Enabled: true}
	require.NoError(t, db.InsertRule(ctx, rl))
	now := base
	clock := func() time.Time { return now }
	g := newCooldownGate(db, nil, clock)
	st := NewState(clock)
	st.SetRule(&rule.Rule{ID: rl.ID, CooldownSeconds: 300})

	// key "reopen": fired and recovered, both shown to the user
	fired := evOf("reopen", base)
	notified(t, db, fired)
	g.MarkPassed(rl.ID, fired, base)
	rec := evOf("reopen", base.Add(40*time.Second))
	rt := rec.FiredAt
	rec.ResolvedAt = &rt
	rec.CreatedAt = rt
	notified(t, db, rec)

	now = base.Add(90 * time.Second)
	again := evOf("reopen", now)
	require.NoError(t, db.InsertEvent(ctx, again))
	d, err := g.Process(ctx, again, st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "still inside the window")
	assert.Contains(t, d.Reason, "deferred")
	due, err := db.DueCooldownDeferrals(ctx, base.Add(300*time.Second), 10)
	require.NoError(t, err)
	require.Len(t, due, 1, "re-opening is held, not eaten")
	assert.Equal(t, again.ID, due[0].EventID)
	assert.True(t, due[0].DueAt.Equal(base.Add(300*time.Second)), "due when the window ends: %s", due[0].DueAt)
	notYet, err := db.DueCooldownDeferrals(ctx, base.Add(299*time.Second), 10)
	require.NoError(t, err)
	assert.Empty(t, notYet)

	// key "repeat": last seen firing → a repeat, dropped for good
	rep := evOf("repeat", base)
	notified(t, db, rep)
	d, err = g.Process(ctx, evOf("repeat", now), st)
	require.NoError(t, err)
	assert.True(t, d.Drop)
	assert.NotContains(t, d.Reason, "deferred")

	// key "fresh": never shown → the documented anti-flap drop across keys
	d, err = g.Process(ctx, evOf("fresh", now), st)
	require.NoError(t, err)
	assert.True(t, d.Drop)
	assert.NotContains(t, d.Reason, "deferred")

	due, err = db.DueCooldownDeferrals(ctx, base.Add(time.Hour), 10)
	require.NoError(t, err)
	assert.Len(t, due, 1, "only the re-opened key was deferred")
}

func TestPersistFilterGate(t *testing.T) {
	base := time.Now()
	clock := frozenClock(base)
	st := NewState(clock)
	g := newPersistFilter(time.Minute, 3, clock)
	ctx := context.Background()

	warn := func(at time.Time) *bellapi.Event {
		ev := evOf("pk", at)
		ev.Severity = bellapi.SeverityWarning
		return ev
	}

	e1, e2, e3 := warn(base), warn(base.Add(time.Second)), warn(base.Add(2*time.Second))
	st.Append(e1)
	d, err := g.Process(ctx, e1, st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "1/3 drops")
	st.Append(e2)
	d, _ = g.Process(ctx, e2, st)
	assert.True(t, d.Drop, "2/3 drops")
	st.Append(e3)
	d, _ = g.Process(ctx, e3, st)
	assert.False(t, d.Drop, "3/3 passes")

	// error/critical never filtered
	err1 := evOf("pk2", base)
	err1.Severity = bellapi.SeverityError
	st2 := NewState(clock)
	d, err = g.Process(ctx, err1, st2)
	require.NoError(t, err)
	assert.False(t, d.Drop, "error bypasses persist filter")
}

func TestEWMATaggerBurst(t *testing.T) {
	base := time.Now()
	now := base
	clock := func() time.Time { return now }
	g := newEWMATagger(0.3, clock)
	st := NewState(clock)
	ctx := context.Background()

	// baseline: events a minute apart
	for i := 0; i < 5; i++ {
		now = now.Add(time.Minute)
		ev := evOf("ek", now)
		d, err := g.Process(ctx, ev, st)
		require.NoError(t, err)
		assert.False(t, d.Modified, "regular cadence never tagged")
	}
	// burst: next arrival after 1 second
	now = now.Add(time.Second)
	burst := evOf("ek", now)
	d, err := g.Process(ctx, burst, st)
	require.NoError(t, err)
	assert.True(t, d.Modified, "burst detected")
	assert.Equal(t, "true", burst.Tags["frequency_anomaly"])
}

func TestSimAggGate(t *testing.T) {
	base := time.Now()
	clock := frozenClock(base)
	st := NewState(clock)
	g := newSimAgg(time.Minute, 0.85)
	ctx := context.Background()

	first := evOf("sk1", base)
	first.Title = "motion person front-yard"
	st.Append(first)

	similar := evOf("sk2", base.Add(5*time.Second))
	similar.Type = first.Type
	similar.Title = "motion person front-yard"
	d, err := g.Process(ctx, similar, st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "near-identical signature from same ref drops")
	assert.Contains(t, d.Reason, "simagg")

	different := evOf("sk3", base.Add(5*time.Second))
	different.Title = "disk almost full storage pool b"
	different.Type = "storage.health.changed"
	d, err = g.Process(ctx, different, st)
	require.NoError(t, err)
	assert.False(t, d.Drop, "unrelated signature passes")
}

func TestCommonCauseGate(t *testing.T) {
	base := time.Now()
	clock := frozenClock(base)
	st := NewState(clock)
	g := newCommonCause(time.Minute, 3)
	ctx := context.Background()

	add := func(ref string) *bellapi.Event {
		ev := evOf("ck-"+ref, base)
		ev.SourceRef = ref
		ev.Tags = map[string]string{"zone": "rack-a"}
		st.Append(ev)
		return ev
	}

	for _, ref := range []string{"sw-port1", "sw-port2"} {
		d, err := g.Process(ctx, add(ref), st)
		require.NoError(t, err)
		assert.False(t, d.Drop, "first devices of a zone pass")
	}
	d, err := g.Process(ctx, add("sw-port3"), st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "third device in same zone collapses")
	assert.Contains(t, d.Reason, "zone=rack-a")

	// different zone passes
	other := evOf("ck-other", base)
	other.SourceRef = "other-1"
	other.Tags = map[string]string{"zone": "rack-b"}
	d, err = g.Process(ctx, other, st)
	require.NoError(t, err)
	assert.False(t, d.Drop)
}

func TestDependencySuppressGate(t *testing.T) {
	base := time.Now()
	clock := frozenClock(base)
	st := NewState(clock)
	g := newDependencySuppress(5 * time.Minute)
	ctx := context.Background()

	nvr := evOf("nvr-1", base)
	nvr.SourceRef = "nvr-1"
	nvr.Severity = bellapi.SeverityError
	st.Append(nvr)

	derived := evOf("dk1", base.Add(time.Second))
	derived.SourceRef = "cam-9"
	derived.Tags = map[string]string{"depends_on": "nvr-1"}
	d, err := g.Process(ctx, derived, st)
	require.NoError(t, err)
	assert.True(t, d.Drop, "derived alert suppressed while dependency down")

	healthy := evOf("nvr-1", base) // not error severity
	healthy.Severity = bellapi.SeverityInfo
	st2 := NewState(clock)
	st2.Append(healthy)
	d, err = g.Process(ctx, derived, st2)
	require.NoError(t, err)
	assert.False(t, d.Drop, "healthy dependency does not suppress")
}

func TestEnrichGatePassThrough(t *testing.T) {
	g := &enrichGate{}
	d, err := g.Process(context.Background(), evOf("k", time.Now()), nil)
	require.NoError(t, err)
	assert.False(t, d.Drop)
}

func TestRegistryRegisterIfAbsent(t *testing.T) {
	assert.Equal(t, "enrich", (&enrichGate{}).Name())
	NewRunner(Config{}) // building a runner registers the built-in gates
	RegisterIfAbsent(&enrichGate{})
	_, ok := Lookup("enrich")
	assert.True(t, ok)
	names := Names()
	assert.Contains(t, names, "cooldown")
	assert.Contains(t, names, "ewma_tagger")
}
