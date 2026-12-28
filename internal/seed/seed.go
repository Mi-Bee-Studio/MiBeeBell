// Package seed imports rules and channels from config.yaml on first boot
// (ADR-014): the seed runs only while the corresponding table is empty;
// afterwards the database is the source of truth.
package seed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/protocol"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// Run seeds empty tables from the config; safe to call on every boot.
func Run(ctx context.Context, db *store.DB, cfg config.Config, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}

	if n, err := db.CountRules(ctx); err != nil {
		return fmt.Errorf("count rules: %w", err)
	} else if n == 0 && len(cfg.Rules) > 0 {
		for i := range cfg.Rules {
			r, err := ruleFromSeed(cfg.Rules[i])
			if err != nil {
				return err
			}
			if err := db.InsertRule(ctx, r); err != nil {
				return err
			}
			logger.Info("seeded rule", "name", r.Name, "id", r.ID)
		}
	}

	if n, err := db.CountChannels(ctx); err != nil {
		return fmt.Errorf("count channels: %w", err)
	} else if n == 0 && len(cfg.Channels) > 0 {
		for i := range cfg.Channels {
			cs := cfg.Channels[i]
			cfgJSON, err := json.Marshal(cs.Config)
			if err != nil {
				return fmt.Errorf("channel %s config: %w", cs.Name, err)
			}
			c := &store.Channel{
				Name: cs.Name, Type: cs.Type, ConfigJSON: string(cfgJSON),
				Proxy: cs.Proxy, Enabled: true,
			}
			if err := db.InsertChannel(ctx, c); err != nil {
				return err
			}
			logger.Info("seeded channel", "name", c.Name, "type", c.Type, "id", c.ID)
		}
	}

	// ADR-034: yaml ingest tokens seed the DB table on first boot only;
	// afterwards the table is the source of truth (web CRUD, hot-reload).
	if n, err := db.CountIngestTokens(ctx); err != nil {
		return fmt.Errorf("count ingest tokens: %w", err)
	} else if n == 0 && len(cfg.Ingest.WebhookTokens) > 0 {
		for _, wt := range cfg.Ingest.WebhookTokens {
			name := wt.DefaultSource
			if name == "" {
				name = "custom"
			}
			protocols := protocol.Dedup(wt.Protocols)
			if len(protocols) == 0 {
				protocols = []string{protocol.Webhook}
			}
			t := &store.IngestToken{Name: name, Token: wt.Token, DefaultSource: wt.DefaultSource, Protocols: protocols}
			if err := db.InsertIngestToken(ctx, t); err != nil {
				return err
			}
			logger.Info("seeded ingest token", "name", t.Name, "id", t.ID)
		}
	}

	// Built-in default ingest token: a fresh install must offer a
	// ready-to-use URL speaking the MiBee internal envelope protocol
	// (docs/api.md §1) — other MiBee products point at it out of the box.
	// The meta flag makes this exactly-once: deleting the token afterwards
	// is honored and it never resurrects.
	if seeded, _, err := db.GetMeta(ctx, builtinSeedFlag); err != nil {
		return fmt.Errorf("read default-token flag: %w", err)
	} else if seeded == "" {
		raw := make([]byte, 18)
		if _, err := rand.Read(raw); err != nil {
			return fmt.Errorf("default token: %w", err)
		}
		t := &store.IngestToken{
			Name:          "mibee",
			Token:         "bell-" + hex.EncodeToString(raw),
			DefaultSource: "mibee",
			Protocols:     []string{protocol.Webhook},
		}
		if err := db.InsertIngestToken(ctx, t); err != nil {
			return fmt.Errorf("seed default ingest token: %w", err)
		}
		if err := db.SetMeta(ctx, builtinSeedFlag, "1"); err != nil {
			return fmt.Errorf("write default-token flag: %w", err)
		}
		logger.Info("seeded default ingest token", "name", t.Name, "id", t.ID)
	}
	return nil
}

// builtinSeedFlag marks "the built-in mibee token was seeded once" in the
// meta table, so a user who deletes it is honored.
const builtinSeedFlag = "seeded_default_token"

func ruleFromSeed(rs config.RuleSeed) (*rule.Rule, error) {
	cooldown := 5 * time.Minute
	if rs.Cooldown != "" {
		d, err := time.ParseDuration(rs.Cooldown)
		if err != nil {
			return nil, fmt.Errorf("rule %s cooldown: %w", rs.Name, err)
		}
		cooldown = d
	}
	dedup := time.Minute
	if rs.Dedup != "" {
		d, err := time.ParseDuration(rs.Dedup)
		if err != nil {
			return nil, fmt.Errorf("rule %s dedup: %w", rs.Name, err)
		}
		dedup = d
	}
	var escalateAfter int
	if rs.EscalateAfter != "" {
		d, err := time.ParseDuration(rs.EscalateAfter)
		if err != nil {
			return nil, fmt.Errorf("rule %s escalate_after: %w", rs.Name, err)
		}
		escalateAfter = int(d.Seconds())
	}
	notifyResolved := true
	if rs.NotifyResolved != nil {
		notifyResolved = *rs.NotifyResolved
	}
	return &rule.Rule{
		Name: rs.Name, Match: rs.Match, Channels: rs.Channels,
		CooldownSeconds:      int(cooldown.Seconds()),
		DedupSeconds:         int(dedup.Seconds()),
		EscalateAfterSeconds: escalateAfter,
		EscalateTo:           rs.EscalateTo,
		PersistFilter:        rs.PersistFilter,
		NotifyResolved:       notifyResolved,
		Enabled:              true,
		Priority:             rs.Priority,
	}, nil
}
