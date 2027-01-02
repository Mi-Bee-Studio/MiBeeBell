package seed

import (
	"context"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 元表已存在时不可读（库已关）：错误原样上抛并带定位前缀。
func TestSeedRunClosedDBErrors(t *testing.T) {
	db := newDB(t)
	require.NoError(t, db.Close())
	err := Run(context.Background(), db, config.Default(), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "count rules")
}

// 规则冷却时长写坏：种子中止并把解析错误带回（config 修复后再启动）。
func TestSeedRunBadCooldownAborts(t *testing.T) {
	db := newDB(t)
	cfg := config.Default()
	cfg.Rules = []config.RuleSeed{
		{Name: "bad-cooldown", Channels: []string{"c"}, Cooldown: "5x"},
	}
	err := Run(context.Background(), db, cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad-cooldown cooldown")
}

// 同名规则冲突（rules.name UNIQUE）：第二条插入失败，种子中止且不吞错。
func TestSeedRunDuplicateRuleNameErrors(t *testing.T) {
	db := newDB(t)
	cfg := config.Default()
	cfg.Rules = []config.RuleSeed{
		{Name: "dup", Channels: []string{"c"}},
		{Name: "dup", Channels: []string{"c"}},
	}
	require.Error(t, Run(context.Background(), db, cfg, nil), "同名规则第二条必须报错")
}

// 同名渠道冲突（channels.name UNIQUE）：第二条插入失败，种子中止。
func TestSeedRunDuplicateChannelNameErrors(t *testing.T) {
	db := newDB(t)
	cfg := config.Default()
	cfg.Channels = []config.ChannelSeed{
		{Name: "same", Type: "webhook", Config: map[string]string{"url": "http://127.0.0.1:1/hook"}},
		{Name: "same", Type: "webhook", Config: map[string]string{"url": "http://127.0.0.1:1/other"}},
	}
	require.Error(t, Run(context.Background(), db, cfg, nil), "同名渠道第二条必须报错")
}

// 同 token 冲突（ingest_tokens.token UNIQUE）：第二条插入失败，种子中止。
func TestSeedRunDuplicateTokenErrors(t *testing.T) {
	db := newDB(t)
	cfg := config.Default()
	cfg.Ingest.WebhookTokens = []config.WebhookToken{
		{Token: "dup-token", DefaultSource: "a"},
		{Token: "dup-token", DefaultSource: "b"},
	}
	require.Error(t, Run(context.Background(), db, cfg, nil), "同 token 第二条必须报错")
}

// 种子中止后不产生半成品身份：默认 mibee 令牌旗标不受污染（下次启动重来）。
func TestSeedAbortsLeaveNoDefaultFlag(t *testing.T) {
	db := newDB(t)
	cfg := config.Default()
	cfg.Rules = []config.RuleSeed{
		{Name: "dup", Channels: []string{"c"}},
		{Name: "dup", Channels: []string{"c"}},
	}
	require.Error(t, Run(context.Background(), db, cfg, nil))
	flag, ok, err := db.GetMeta(context.Background(), builtinSeedFlag)
	require.NoError(t, err)
	assert.False(t, ok, "种子失败不置默认令牌旗标")
	assert.Empty(t, flag)
}
