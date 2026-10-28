package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
)

// encryptConfig seals sensitive fields before a write (nil cipher = passthrough).
func (d *DB) encryptConfig(cfgJSON string) string {
	if d.crypto == nil {
		return cfgJSON
	}
	return d.crypto.EncryptConfig(cfgJSON)
}

// decryptConfig opens enc: fields after a read (nil cipher = passthrough).
func (d *DB) decryptConfig(name, cfgJSON string) (string, error) {
	if d.crypto == nil {
		return cfgJSON, nil
	}
	dec, err := d.crypto.DecryptConfig(cfgJSON)
	if err != nil {
		return "", fmt.Errorf("channel %q: %w — check crypto.key / MIBEEBELL_KEY", name, err)
	}
	return dec, nil
}

// decryptChannels decrypts config_json in place for a batch read.
func (d *DB) decryptChannels(cs []Channel) error {
	for i := range cs {
		dec, err := d.decryptConfig(cs[i].Name, cs[i].ConfigJSON)
		if err != nil {
			return err
		}
		cs[i].ConfigJSON = dec
	}
	return nil
}

// EncryptChannelSecrets re-encrypts any plaintext credential fields found
// in the channels table (the `encrypt-config` migration). It returns the
// number of channels rewritten and credential fields encrypted; a second
// run is a no-op.
func (d *DB) EncryptChannelSecrets(ctx context.Context) (channels, fields int, err error) {
	if d.crypto == nil {
		return 0, 0, fmt.Errorf("store: cipher not configured — set crypto.key first")
	}
	rows, err := d.QueryContext(ctx, d.Rebind(`SELECT id, name, config_json FROM channels ORDER BY id`))
	if err != nil {
		return 0, 0, fmt.Errorf("scan channels for encryption: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type pending struct {
		id   int64
		json string
	}
	var rewrite []pending
	for rows.Next() {
		var id int64
		var name, cfgJSON string
		if err := rows.Scan(&id, &name, &cfgJSON); err != nil {
			return 0, 0, fmt.Errorf("scan channel row: %w", err)
		}
		var m map[string]string
		if json.Unmarshal([]byte(cfgJSON), &m) != nil {
			continue // legacy non-JSON row: leave untouched
		}
		n := 0
		for _, k := range secret.SensitiveKeys {
			if v, ok := m[k]; ok && v != "" && !secret.IsEnc(v) {
				n++
			}
		}
		if n == 0 {
			continue
		}
		rewrite = append(rewrite, pending{id: id, json: d.crypto.EncryptConfig(cfgJSON)})
		fields += n
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, p := range rewrite {
		if _, err := d.ExecContext(ctx, d.Rebind(
			`UPDATE channels SET config_json = ?, updated_at = ? WHERE id = ?`),
			p.json, nowMS(), p.id); err != nil {
			return 0, 0, fmt.Errorf("re-encrypt channel %d: %w", p.id, err)
		}
	}
	return len(rewrite), fields, nil
}
