package seed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedConfig() config.Config {
	cfg := config.Default()
	cfg.Rules = []config.RuleSeed{
		{
			Name:          "nvr-camera-offline",
			Match:         rule.Match{Source: "mibee-nvr", Type: "health.lost"},
			Channels:      []string{"wecom-ops"},
			Cooldown:      "5m",
			EscalateAfter: "15m",
			EscalateTo:    []string{"dingtalk-oncall"},
		},
	}
	cfg.Channels = []config.ChannelSeed{
		{Name: "wecom-ops", Type: "wecom_robot", Config: map[string]string{"key": "abc"}},
		{Name: "tg", Type: "telegram", Config: map[string]string{"token": "t", "chat_id": "1"}, Proxy: "socks5://127.0.0.1:1080"},
	}
	if err := cfg.Validate(); err != nil {
		panic(err)
	}
	return cfg
}

func newDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "seed.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

func TestSeedFirstBoot(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()

	require.NoError(t, Run(ctx, db, seedConfig(), nil))

	rules, err := db.ListRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, "nvr-camera-offline", rules[0].Name)
	assert.Equal(t, 300, rules[0].CooldownSeconds)
	assert.Equal(t, 900, rules[0].EscalateAfterSeconds)
	assert.Equal(t, []string{"dingtalk-oncall"}, rules[0].EscalateTo)
	assert.True(t, rules[0].NotifyResolved, "default true")

	chans, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	require.Len(t, chans, 2)
	assert.Equal(t, "wecom_robot", chans[0].Type)
	assert.JSONEq(t, `{"key":"abc"}`, chans[0].ConfigJSON)
	assert.Equal(t, "socks5://127.0.0.1:1080", chans[1].Proxy)
}

func TestSeedIdempotentAndDoesNotOverride(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()

	require.NoError(t, Run(ctx, db, seedConfig(), nil))
	// DB is now authoritative: a second boot with the same config must not
	// duplicate or override anything.
	require.NoError(t, Run(ctx, db, seedConfig(), nil))
	rules, err := db.ListRules(ctx)
	require.NoError(t, err)
	assert.Len(t, rules, 1, "second boot does not duplicate")
	chans, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	assert.Len(t, chans, 2)
}

func TestSeedPartialEmptyTables(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()

	// DB already has a rule (operator created); channels table still empty
	require.NoError(t, db.InsertRule(ctx, &rule.Rule{
		Name: "existing", Channels: []string{"c"}, Enabled: true, NotifyResolved: true,
	}))
	require.NoError(t, Run(ctx, db, seedConfig(), nil))

	rules, err := db.ListRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, "existing", rules[0].Name, "existing rules are never overridden")

	chans, err := db.ListEnabledChannels(ctx)
	require.NoError(t, err)
	assert.Len(t, chans, 2, "empty channels table still seeded")
}

func TestRuleFromSeedDefaultsAndErrors(t *testing.T) {
	// defaults with all durations empty
	r, err := ruleFromSeed(config.RuleSeed{
		Name: "r", Match: rule.Match{Source: "s"}, Channels: []string{"c"},
	})
	require.NoError(t, err)
	assert.Equal(t, 300, r.CooldownSeconds, "5m default cooldown")
	assert.Equal(t, 60, r.DedupSeconds, "60s default dedup")
	assert.Equal(t, 0, r.EscalateAfterSeconds)
	assert.True(t, r.NotifyResolved)

	// explicit durations and notify_resolved=false
	no := false
	r, err = ruleFromSeed(config.RuleSeed{
		Name: "r2", Channels: []string{"c"}, Cooldown: "1m", Dedup: "30s",
		EscalateAfter: "10m", NotifyResolved: &no, Priority: 5,
	})
	require.NoError(t, err)
	assert.Equal(t, 60, r.CooldownSeconds)
	assert.Equal(t, 30, r.DedupSeconds)
	assert.Equal(t, 600, r.EscalateAfterSeconds)
	assert.False(t, r.NotifyResolved)
	assert.Equal(t, 5, r.Priority)

	// unparseable durations surface as errors
	for _, tc := range []struct {
		name string
		rs   config.RuleSeed
	}{
		{"cooldown", config.RuleSeed{Name: "r", Channels: []string{"c"}, Cooldown: "5x"}},
		{"dedup", config.RuleSeed{Name: "r", Channels: []string{"c"}, Dedup: "5x"}},
		{"escalate", config.RuleSeed{Name: "r", Channels: []string{"c"}, EscalateAfter: "5x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ruleFromSeed(tc.rs)
			require.Error(t, err)
		})
	}
}

func TestRunEmptyConfigNoOp(t *testing.T) {
	db := newDB(t)
	require.NoError(t, Run(context.Background(), db, config.Default(), nil))
	n, err := db.CountRules(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

// ADR-034: yaml ingest.webhook_tokens seed the DB table on first boot only.
func TestSeedIngestTokens(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "s3.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))

	cfg := config.Default()
	cfg.Ingest.WebhookTokens = []config.WebhookToken{
		{Token: "seed-tok-1", DefaultSource: "mibee-steward"},
		{Token: "seed-tok-2", DefaultSource: ""},
	}
	require.NoError(t, Run(context.Background(), db, cfg, nil))

	rows, err := db.ListIngestTokens(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 3, "两个 yaml 令牌 + 内置 mibee 默认令牌")
	assert.Equal(t, "mibee-steward", rows[0].DefaultSource)
	assert.Equal(t, "mibee-steward", rows[0].Name, "name 缺省取 source")
	default_ := rows[2]
	assert.Equal(t, "mibee", default_.Name)
	assert.Equal(t, "mibee", default_.DefaultSource)
	assert.Equal(t, []string{"webhook"}, default_.Protocols, "默认令牌只讲 MiBee 内部信封协议")
	assert.Less(t, 12, len(default_.Token), "随机 bell_ 前缀令牌")

	// second boot with the same yaml: no duplicates (DB is truth now, and
	// the default-token meta flag fires exactly once)
	cfg2 := config.Default()
	cfg2.Ingest.WebhookTokens = []config.WebhookToken{{Token: "seed-tok-1", DefaultSource: "mibee-steward"}}
	require.NoError(t, Run(context.Background(), db, cfg2, nil))
	rows2, err := db.ListIngestTokens(context.Background())
	require.NoError(t, err)
	assert.Len(t, rows2, 3, "已有令牌时不再种子 yaml 令牌，默认令牌也不复活")
}

// The built-in mibee token seeds exactly once: deleting it afterwards is
// honored — a later boot must not resurrect it.
func TestDefaultTokenNeverResurrects(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	require.NoError(t, Run(ctx, db, config.Default(), nil))
	rows, err := db.ListIngestTokens(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1, "默认令牌已播种")

	require.NoError(t, db.DeleteIngestToken(ctx, rows[0].ID))
	require.NoError(t, Run(ctx, db, config.Default(), nil))
	rows2, err := db.ListIngestTokens(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows2, "meta 旗标已置位：删除后不复活")
}
