package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
)

// backfillChannelModes classifies pre-v0.3 channel rows once after migration
// 015 (mode = ”): a recipient-capable channel with a non-empty recipient
// field becomes broadcast, one without becomes template; types with no
// per-person recipient field are always broadcast. Config may be encrypted,
// so classification runs on decrypted ListChannels output rather than SQL.
func (d *DB) backfillChannelModes(ctx context.Context) error {
	rows, err := d.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("channel mode backfill: %w", err)
	}
	for _, c := range rows {
		if c.Mode != "" {
			continue
		}
		mode := ChannelModeBroadcast
		keys := channel.RecipientKeys(c.Type)
		if len(keys) > 0 {
			var cfg map[string]string
			_ = json.Unmarshal([]byte(c.ConfigJSON), &cfg)
			has := false
			for _, k := range keys {
				if strings.TrimSpace(cfg[k]) != "" {
					has = true
					break
				}
			}
			if !has {
				mode = ChannelModeTemplate
			}
		}
		if _, err := d.ExecContext(ctx, d.Rebind(
			`UPDATE channels SET mode = ? WHERE id = ? AND mode = ''`), mode, c.ID); err != nil {
			return fmt.Errorf("channel mode backfill (id %d): %w", c.ID, err)
		}
	}
	return nil
}
