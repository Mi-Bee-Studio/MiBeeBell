package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestLoadMissingFileYieldsDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	require.NoError(t, err)
	assert.Equal(t, ":9080", c.Server.Listen)
	assert.Equal(t, "sqlite", c.Storage.Driver)
	assert.Equal(t, "mibee-bell.db", c.Storage.Path)
	assert.Equal(t, "30d", c.Storage.Retention.Events)
	assert.Equal(t, "zh-CN", c.Render.DefaultLang)
	assert.False(t, c.Mesh.Enabled)
}

func TestLoadYAMLAndDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yaml := `
server:
  listen: ":9999"
ingest:
  mqtt:
    - broker: "tcp://192.0.2.5:1883"
storage:
  retention:
    events: 7d
`
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	c, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, ":9999", c.Server.Listen)
	assert.Equal(t, "tcp://192.0.2.5:1883", c.Ingest.MQTT[0].Broker)
	assert.Equal(t, "mibee", c.Ingest.MQTT[0].TopicPrefix, "topic_prefix default applied")
	assert.Equal(t, "7d", c.Storage.Retention.Events)
	assert.Equal(t, "90d", c.Storage.Retention.Notifications, "other retention defaults applied")
}

func TestLoadInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server: [broken"), 0o600))
	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse config")
}

func TestValidate(t *testing.T) {
	valid := func() Config {
		c := Default()
		return c
	}

	t.Run("postgres driver fails fast", func(t *testing.T) {
		c := valid()
		c.Storage.Driver = "postgres"
		err := c.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not implemented")
	})

	t.Run("unknown driver", func(t *testing.T) {
		c := valid()
		c.Storage.Driver = "mysql"
		require.ErrorContains(t, c.Validate(), "unknown storage driver")
	})

	t.Run("empty listen", func(t *testing.T) {
		c := valid()
		c.Server.Listen = ""
		require.ErrorContains(t, c.Validate(), "server.listen")
	})

	t.Run("bad retention", func(t *testing.T) {
		c := valid()
		c.Storage.Retention.Events = "5x"
		require.ErrorContains(t, c.Validate(), "storage.retention.events")
	})

	t.Run("bad broker scheme", func(t *testing.T) {
		c := valid()
		c.Ingest.MQTT = []MQTTBroker{{Broker: "http://x", TopicPrefix: "mibee"}}
		require.ErrorContains(t, c.Validate(), "tcp:// or ssl://")
	})

	t.Run("empty webhook token", func(t *testing.T) {
		c := valid()
		c.Ingest.WebhookTokens = []WebhookToken{{Token: ""}}
		require.ErrorContains(t, c.Validate(), "must not be empty")
	})

	t.Run("duplicate webhook tokens", func(t *testing.T) {
		c := valid()
		c.Ingest.WebhookTokens = []WebhookToken{{Token: "a"}, {Token: "a"}}
		require.ErrorContains(t, c.Validate(), "duplicates")
	})

	t.Run("bad lang", func(t *testing.T) {
		c := valid()
		c.Render.DefaultLang = "fr-FR"
		require.ErrorContains(t, c.Validate(), "default_lang")
	})

	t.Run("bad timezone", func(t *testing.T) {
		c := valid()
		c.Render.Timezone = "Mars/Olympus"
		require.ErrorContains(t, c.Validate(), "timezone")
	})

	t.Run("rule without name", func(t *testing.T) {
		c := valid()
		c.Rules = []RuleSeed{{Channels: []string{"c"}}}
		require.ErrorContains(t, c.Validate(), "rules[0].name")
	})

	t.Run("rule without channels", func(t *testing.T) {
		c := valid()
		c.Rules = []RuleSeed{{Name: "r"}}
		require.ErrorContains(t, c.Validate(), "channels is required")
	})

	t.Run("rule bad cooldown", func(t *testing.T) {
		c := valid()
		c.Rules = []RuleSeed{{Name: "r", Channels: []string{"c"}, Cooldown: "5x"}}
		require.ErrorContains(t, c.Validate(), "cooldown")
	})

	t.Run("rule bad dedup", func(t *testing.T) {
		c := valid()
		c.Rules = []RuleSeed{{Name: "r", Channels: []string{"c"}, Dedup: "abc"}}
		require.ErrorContains(t, c.Validate(), "dedup")
	})

	t.Run("rule bad escalate_after", func(t *testing.T) {
		c := valid()
		c.Rules = []RuleSeed{{Name: "r", Channels: []string{"c"}, EscalateAfter: "soon"}}
		require.ErrorContains(t, c.Validate(), "escalate_after")
	})

	t.Run("channel without name", func(t *testing.T) {
		c := valid()
		c.Channels = []ChannelSeed{{Type: "webhook"}}
		require.ErrorContains(t, c.Validate(), "channels[0].name")
	})

	t.Run("channel without type", func(t *testing.T) {
		c := valid()
		c.Channels = []ChannelSeed{{Name: "c"}}
		require.ErrorContains(t, c.Validate(), "channels[0].name")
	})

	t.Run("mesh enabled validates peer format", func(t *testing.T) {
		c := valid()
		c.Mesh.Enabled = true
		require.NoError(t, c.Validate(), "no peers is a valid single-seed node")
		c.Mesh.Peers = []string{"192.0.2.5"}
		require.ErrorContains(t, c.Validate(), "host:port")
		c.Mesh.Peers = []string{"192.0.2.5:7946"}
		require.NoError(t, c.Validate())
	})

	t.Run("valid default passes", func(t *testing.T) {
		c := valid()
		require.NoError(t, c.Validate())
	})
}

func TestParseRetention(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"30d", 30 * 24 * time.Hour, false},
		{"90d", 90 * 24 * time.Hour, false},
		{"24h", 24 * time.Hour, false},
		{"45m", 45 * time.Minute, false},
		{"10s", 10 * time.Second, false},
		{"1w", 7 * 24 * time.Hour, false},
		{"0", 0, false},
		{"0d", 0, false},
		{"5x", 0, true},
		{"d30", 0, true},
		{"", 0, true},
		{"1.5d", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseRetention(tc.in)
		if tc.wantErr {
			assert.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
}

func TestHashPasswordRoundtrip(t *testing.T) {
	h, err := HashPassword("s3cret")
	require.NoError(t, err)
	assert.NotEqual(t, "s3cret", h)
	assert.True(t, CheckPassword(h, "s3cret"))
	assert.False(t, CheckPassword(h, "wrong"))
}

func TestApplyDefaultsOnZeroConfig(t *testing.T) {
	var c Config
	c.ApplyDefaults()
	assert.Equal(t, ":9080", c.Server.Listen)
	assert.Equal(t, "sqlite", c.Storage.Driver)
	assert.Equal(t, "mibee-bell.db", c.Storage.Path)
	assert.Equal(t, "30d", c.Storage.Retention.Events)
	assert.Equal(t, "90d", c.Storage.Retention.Notifications)
	assert.Equal(t, "30d", c.Storage.Retention.Deliveries)
	assert.Equal(t, "30d", c.Storage.Retention.StaleSources)
	assert.Equal(t, "zh-CN", c.Render.DefaultLang)
	assert.Equal(t, "Asia/Shanghai", c.Render.Timezone)

	var c2 Config
	c2.Ingest.MQTT = []MQTTBroker{{Broker: "tcp://192.0.2.9:1883"}}
	c2.ApplyDefaults()
	assert.Equal(t, "mibee", c2.Ingest.MQTT[0].TopicPrefix)
	require.NoError(t, c2.Validate())
}

func TestLoadReadError(t *testing.T) {
	// reading a directory is an error distinct from "file missing"
	_, err := Load(t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read config")
}

func TestValidateSQLiteEmptyPath(t *testing.T) {
	c := Default()
	c.Storage.Path = ""
	require.ErrorContains(t, c.Validate(), "storage.path")
}

func TestCryptoKeyValidation(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c := Default()
	c.Crypto.Key = good
	if err := c.Validate(); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	c.Crypto.Key = "not-base64!!!"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "crypto.key") {
		t.Fatalf("invalid base64 must fail with crypto.key hint, got %v", err)
	}
	c.Crypto.Key = base64.StdEncoding.EncodeToString(make([]byte, 16))
	err = c.Validate()
	if err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Fatalf("short key must fail, got %v", err)
	}
}

func TestCryptoKeyEnvOverride(t *testing.T) {
	c := Crypto{Key: "config-value"}
	t.Setenv("MIBEEBELL_KEY", "env-value")
	if got := c.EffectiveKey(); got != "env-value" {
		t.Fatalf("env must override config, got %q", got)
	}
}

func TestEnrichValidation(t *testing.T) {
	c := Default()
	c.Enrich = []EnrichEndpoint{{Name: "a", URL: "http://x:1/enrich"}}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid endpoint rejected: %v", err)
	}

	c.Enrich = []EnrichEndpoint{{Name: "", URL: "http://x"}}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("missing name must fail, got %v", err)
	}

	c.Enrich = []EnrichEndpoint{{Name: "a", URL: "ftp://x"}}
	if err = c.Validate(); err == nil || !strings.Contains(err.Error(), "url") {
		t.Fatalf("non-http url must fail, got %v", err)
	}

	c.Enrich = []EnrichEndpoint{
		{Name: "a", URL: "http://x"}, {Name: "a", URL: "http://y"},
	}
	if err = c.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate name must fail, got %v", err)
	}

	c.Enrich = []EnrichEndpoint{{Name: "a", URL: "http://x", Stage: "midway"}}
	if err = c.Validate(); err == nil || !strings.Contains(err.Error(), "stage") {
		t.Fatalf("bad stage must fail, got %v", err)
	}
}

func TestAIValidation(t *testing.T) {
	c := Default()
	c.AI.Providers = []AIProvider{{Name: "ds", BaseURL: "https://api.deepseek.com/v1", Model: "m"}}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		t.Fatalf("valid provider rejected: %v", err)
	}
	if c.AI.DailyBudget != 100 || c.AI.CacheTTLSeconds != 600 {
		t.Fatalf("defaults not applied: %+v", c.AI)
	}

	c.AI.Providers = []AIProvider{{Name: "", BaseURL: "http://x"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("missing name must fail, got %v", err)
	}

	c.AI.Providers = []AIProvider{{Name: "a", BaseURL: "ftp://x"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("bad base_url must fail, got %v", err)
	}

	c.AI.Providers = []AIProvider{{Name: "a", BaseURL: "http://x"}, {Name: "a", BaseURL: "http://y"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("duplicate name must fail, got %v", err)
	}

	c.AI.Providers = []AIProvider{{Name: "a", BaseURL: "http://x", TimeoutSeconds: 60}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("oversize timeout must fail, got %v", err)
	}

	c.AI.Providers = nil
	c.AI.DailyBudget = 999999
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "daily_budget") {
		t.Fatalf("oversize budget must fail, got %v", err)
	}
}

func TestAIDecisionEmbeddedValidation(t *testing.T) {
	// embedded mode answers the built-in question only
	bad := Config{AI: AI{Decision: AIDecision{Enabled: true, Embedded: true,
		Criteria: map[string]string{"x": "y"}}}}
	assert.ErrorContains(t, bad.validateAIEnrich(), "embedded")

	ok := Config{AI: AI{Decision: AIDecision{Enabled: true, Embedded: true}}}
	assert.NoError(t, ok.validateAIEnrich())

	// remote mode keeps the http(s) prefix rule
	badURL := Config{AI: AI{Decision: AIDecision{Enabled: true, BaseURL: "ftp://x"}}}
	assert.ErrorContains(t, badURL.validateAIEnrich(), "base_url")
}

// otel: section validation + defaults (ADR-033).
func TestOtelValidate(t *testing.T) {
	t.Run("disabled accepts anything", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: false, Protocol: "smtp", SampleRatio: 9}
		assert.NoError(t, c.Validate())
	})
	t.Run("enabled requires endpoint", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: true}
		assert.ErrorContains(t, c.Validate(), "otel.endpoint")
	})
	t.Run("endpoint must be host:port", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: true, Endpoint: "collector"}
		assert.ErrorContains(t, c.Validate(), "host:port")
	})
	t.Run("protocol enum", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: true, Endpoint: "otel-collector:4317", Protocol: "carrier-pigeon"}
		assert.ErrorContains(t, c.Validate(), "grpc or http")
	})
	t.Run("sample ratio bounds", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: true, Endpoint: "otel-collector:4317", SampleRatio: 1.5}
		assert.ErrorContains(t, c.Validate(), "sample_ratio")
	})
	t.Run("valid grpc config", func(t *testing.T) {
		c := Default()
		c.Otel = Otel{Enabled: true, Endpoint: "otel-collector:4317", Insecure: true}
		c.ApplyDefaults()
		assert.NoError(t, c.Validate())
		assert.Equal(t, "grpc", c.Otel.Protocol)
		assert.InDelta(t, 1.0, c.Otel.SampleRatio, 0.0001)
		assert.Equal(t, "mibee-bell", c.Otel.ServiceName)
	})
}

// ADR-032 breaker knob validation.
func TestAIBreakerValidate(t *testing.T) {
	c := Default()
	c.AI.BreakerFailureThreshold = 11
	assert.ErrorContains(t, c.Validate(), "breaker_failure_threshold")
	c2 := Default()
	c2.AI.BreakerCooldownSeconds = 7200
	assert.ErrorContains(t, c2.Validate(), "breaker_cooldown_seconds")
	c3 := Default()
	c3.AI.BreakerFailureThreshold = -1 // explicit off
	assert.NoError(t, c3.Validate())
}

// ValidatedInterval/ValidatedTimeout clamps: disabled or below-floor → 0,
// over-cap → cap, timeout defaults to 10s.
func TestHealthCheckClamps(t *testing.T) {
	assert.Equal(t, 0, (HealthCheck{}).ValidatedInterval(), "未启用=0")
	assert.Equal(t, 0, (HealthCheck{Enabled: true}).ValidatedInterval(), "未设间隔=0")
	assert.Equal(t, 0, (HealthCheck{Enabled: true, IntervalSeconds: 299}).ValidatedInterval(), "低于 5 分钟下限=0")
	assert.Equal(t, 3600, (HealthCheck{Enabled: true, IntervalSeconds: 3600}).ValidatedInterval())
	assert.Equal(t, 604800, (HealthCheck{Enabled: true, IntervalSeconds: 99999999}).ValidatedInterval(), "上限 7 天")
	assert.Equal(t, 10, (HealthCheck{}).ValidatedTimeout(), "默认 10s")
	assert.Equal(t, 60, (HealthCheck{TimeoutSeconds: 120}).ValidatedTimeout())
}

// Discovery switch (LAN discovery contract): mDNS defaults ON with no yaml key, an
// explicit false turns it off and survives the round-trip; device_name stays
// opt-in and is never defaulted in memory (hostname fallback happens at the
// use site, so persisted writes never capture a derived name).
func TestDiscoveryDefaults(t *testing.T) {
	c := Default()
	assert.True(t, c.Server.Discovery.MDNS.MDNSEnabled(), "未配置=开")

	off := false
	c.Server.Discovery.MDNS.Enabled = &off
	assert.False(t, c.Server.Discovery.MDNS.MDNSEnabled())
	assert.NoError(t, c.Validate())

	on := true
	c.Server.Discovery.MDNS.Enabled = &on
	assert.True(t, c.Server.Discovery.MDNS.MDNSEnabled())
}

// Federation M1 validation: acceptance needs token + origin allow-list; site
// pushes are https unless explicitly insecure.
func TestFederationValidation(t *testing.T) {
	ok := Default()
	ok.Federation.Accept = FederationAccept{Enabled: true, Token: "t", AllowedOrigins: []string{"center"}}
	ok.Federation.Sites = []FederationSite{{Name: "home", URL: "https://h.local:9080", Token: "t"}}
	assert.NoError(t, ok.Validate())

	noToken := Default()
	noToken.Federation.Accept = FederationAccept{Enabled: true, AllowedOrigins: []string{"c"}}
	assert.ErrorContains(t, noToken.Validate(), "federation.accept.token")

	noOrigins := Default()
	noOrigins.Federation.Accept = FederationAccept{Enabled: true, Token: "t"}
	assert.ErrorContains(t, noOrigins.Validate(), "allowed_origins")

	plainHTTP := Default()
	plainHTTP.Federation.Sites = []FederationSite{{Name: "home", URL: "http://h.local:9080", Token: "t"}}
	assert.ErrorContains(t, plainHTTP.Validate(), "allow_insecure")

	plainHTTPOK := Default()
	plainHTTPOK.Federation.Sites = []FederationSite{{Name: "home", URL: "http://h.local:9080", Token: "t", AllowInsecure: true}}
	assert.NoError(t, plainHTTPOK.Validate())

	dup := Default()
	dup.Federation.Sites = []FederationSite{
		{Name: "home", URL: "https://a.local", Token: "t"}, {Name: "home", URL: "https://b.local", Token: "t"},
	}
	assert.ErrorContains(t, dup.Validate(), "duplicates")

	assert.Equal(t, 24, FederationAccept{}.ValidatedMaxDurationHours(), "默认上限 24h")
	assert.Equal(t, 2, FederationAccept{MaxDurationHours: 2}.ValidatedMaxDurationHours())
}

// #116: WriteSections is serialized, atomic (same-dir temp + rename), leaves
// no temp files behind, and always writes 0600 (config carries secrets).
func TestWriteSectionsConcurrentAtomic0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bell.yaml")
	require.NoError(t, os.WriteFile(path, []byte("server:\n  listen: \":9080\"\n"), 0o644))
	require.NoError(t, os.Chmod(path, 0o644)) // legacy loose mode

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("sec%02d", i)
			assert.NoError(t, WriteSections(path, map[string]any{key: map[string]any{"v": i}}))
		}(i)
	}
	wg.Wait()

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &got))
	for i := 0; i < 20; i++ {
		assert.Contains(t, got, fmt.Sprintf("sec%02d", i), "no concurrent update lost")
	}
	assert.Equal(t, ":9080", fmt.Sprint(got["server"].(map[string]any)["listen"]))
	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "config must not be group/other readable")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp files left behind")
}

// #116: hand-edited yaml Validate shares the same set as the settings API
// (decision block was previously skipped by Validate).
func TestValidateChecksAIDecision(t *testing.T) {
	c := Default()
	c.AI.Decision = AIDecision{Enabled: true, Embedded: true, Criteria: map[string]string{"x": "y"}}
	assert.ErrorContains(t, c.Validate(), "embedded")
	c.AI.Decision = AIDecision{Enabled: true, BaseURL: "ftp://x"}
	assert.ErrorContains(t, c.Validate(), "base_url")
}
