package config

// 覆盖率补齐：settings API 的分区校验入口、WriteSections 的错误路径与
// 替换分支、retention 溢出、bcrypt 超长密码、federation 缺名/缺 URL/缺
// token、health-check 超时钳制、MQTT topic_prefix 校验。
// 注：WriteSections 的 tmp.Write/fsync/rename 失败分支在 Linux tmpfs 上
// 无法可靠注入，yaml.Marshal(doc) 不会失败，均属不可达，见任务报告。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// settings API 分区校验入口。
func TestLiftValidateSectionEntryPoints(t *testing.T) {
	// otel：禁用即通过；启用缺 endpoint 报错
	assert.NoError(t, ValidateOtelSection(Otel{}))
	assert.ErrorContains(t, ValidateOtelSection(Otel{Enabled: true}), "otel.endpoint")

	// render：语言白名单 + 时区可加载
	assert.NoError(t, ValidateRenderSection(Render{DefaultLang: "en-US", Timezone: "UTC"}))
	assert.NoError(t, ValidateRenderSection(Render{}), "空值用默认语言/时区")
	assert.ErrorContains(t, ValidateRenderSection(Render{DefaultLang: "fr"}), "default_lang")
	assert.ErrorContains(t, ValidateRenderSection(Render{Timezone: "Mars/Olympus"}), "timezone")

	// retention：空串取默认；坏串报错
	assert.NoError(t, ValidateRetentionSection(Retention{}))
	assert.NoError(t, ValidateRetentionSection(Retention{Events: "7d", Notifications: "1w", Deliveries: "45m", StaleSources: "24h"}))
	assert.ErrorContains(t, ValidateRetentionSection(Retention{Events: "bogus"}), "storage.retention.events")
}

// HashPassword 对超长密码报错（bcrypt 72 字节上限）。
func TestLiftHashPasswordTooLong(t *testing.T) {
	_, err := HashPassword(strings.Repeat("x", 100))
	assert.Error(t, err, "超长密码应报错而非静默截断")
}

// ParseRetention 数字溢出路径。
func TestLiftParseRetentionOverflow(t *testing.T) {
	_, err := ParseRetention("99999999999999999999m")
	assert.Error(t, err, "超出 int 范围应报错")
}

// HealthCheck.ValidatedTimeout 的三段钳制。
func TestLiftValidatedTimeoutClamps(t *testing.T) {
	assert.Equal(t, 10, HealthCheck{}.ValidatedTimeout(), "零值回退默认 10s")
	assert.Equal(t, 5, HealthCheck{TimeoutSeconds: 5}.ValidatedTimeout(), "合理值原样返回")
	assert.Equal(t, 60, HealthCheck{TimeoutSeconds: 61}.ValidatedTimeout(), "上限 60s")
}

// Validate：MQTT broker 必须 配 topic_prefix；federation 站点三处缺失分支。
func TestLiftValidateMQTTAndFederationSites(t *testing.T) {
	c := Default()
	c.Ingest.MQTT = []MQTTBroker{{Broker: "tcp://broker:1883"}}
	assert.ErrorContains(t, c.Validate(), "topic_prefix is required")

	noName := Default()
	noName.Federation.Sites = []FederationSite{{URL: "https://a.local", Token: "t"}}
	assert.ErrorContains(t, noName.Validate(), "name is required")

	badURL := Default()
	badURL.Federation.Sites = []FederationSite{{Name: "s", URL: "", Token: "t"}}
	assert.ErrorContains(t, badURL.Validate(), "absolute URL")

	noToken := Default()
	noToken.Federation.Sites = []FederationSite{{Name: "s", URL: "https://a.local"}}
	assert.ErrorContains(t, noToken.Validate(), "token is required")
}

// ValidateAIEnrich：enrich 超时上限 30。
func TestLiftValidateAIEnrichTimeout(t *testing.T) {
	c := Config{Enrich: []EnrichEndpoint{{Name: "e", URL: "http://x", TimeoutSeconds: 31}}}
	assert.ErrorContains(t, c.ValidateAIEnrich(), "timeout_seconds")
}

// WriteSections 错误路径与节点替换分支。
func TestLiftWriteSectionsErrorPaths(t *testing.T) {
	// 已有文件解析失败
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	require.NoError(t, os.WriteFile(bad, []byte("{not a mapping: ["), 0o600))
	assert.ErrorContains(t, WriteSections(bad, map[string]any{"a": 1}), "parse existing config")

	// 已有文件不是 mapping（纯标量）
	scalar := filepath.Join(t.TempDir(), "scalar.yaml")
	require.NoError(t, os.WriteFile(scalar, []byte("just-a-string\n"), 0o600))
	assert.ErrorContains(t, WriteSections(scalar, map[string]any{"a": 1}), "not a yaml mapping")

	// 读入其它错误（目录）原样返回
	assert.Error(t, WriteSections(t.TempDir(), map[string]any{"a": 1}))

	// 目录不存在 → CreateTemp 失败
	nodir := filepath.Join(t.TempDir(), "missing", "bell.yaml")
	assert.Error(t, WriteSections(nodir, map[string]any{"a": 1}))
}

// WriteSections 正常分支：替换已有节、新建文件、注释保留。
func TestLiftWriteSectionsReplaceAndCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bell.yaml")
	existing := "# 顶部注释\nserver:\n  listen: \":9080\"\nai:\n  stale_key: 1\n"
	require.NoError(t, os.WriteFile(path, []byte(existing), 0o600))

	require.NoError(t, WriteSections(path, map[string]any{
		"ai":    map[string]any{"providers": []any{}},
		"extra": map[string]any{"new": true},
	}))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "# 顶部注释", "注释保留")
	assert.Contains(t, string(raw), "listen")
	assert.NotContains(t, string(raw), "stale_key", "旧 ai 节内容被整体替换")
	assert.Contains(t, string(raw), "extra", "新节追加")

	// 文件不存在 → 内容即整文档
	fresh := filepath.Join(t.TempDir(), "fresh.yaml")
	require.NoError(t, WriteSections(fresh, map[string]any{"render": map[string]any{"default_lang": "zh-CN"}}))
	raw, err = os.ReadFile(fresh)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "default_lang")
}
