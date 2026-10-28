// Package store owns persistence: a thin database/sql wrapper with dialect
// awareness (ADR-026), the embedded migration runner and table repositories.
// All SQL is ANSI-portable: placeholders are written as `?` and rebound per
// dialect; timestamps are unix milliseconds; JSON lives in TEXT and is
// (un)marshaled by the application.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
)

// ErrDriverNotImplemented reports a reserved-but-unimplemented driver (ADR-026).
var ErrDriverNotImplemented = errors.New("storage driver not implemented yet")

// Dialect enumerates supported SQL dialects.
type Dialect int

// Supported SQL dialects (ADR-026).
const (
	DialectSQLite Dialect = iota
	DialectPostgres
)

// DB wraps *sql.DB with dialect knowledge and an optional credential
// cipher: when set, channel config secrets are encrypted on write and
// decrypted on read (data-model.md §4); without it everything is
// plaintext passthrough.
type DB struct {
	*sql.DB
	dialect Dialect
	crypto  *secret.Cipher
}

// SetCrypto installs the channel-credential cipher (nil = plaintext mode).
func (d *DB) SetCrypto(c *secret.Cipher) { d.crypto = c }

// Dialect reports the active dialect.
func (d *DB) Dialect() Dialect { return d.dialect }

// Open opens the storage described by cfg. Only sqlite is implemented in v0.1.
func Open(cfg config.Storage) (*DB, error) {
	switch strings.ToLower(cfg.Driver) {
	case "", "sqlite":
		return openSQLite(cfg.Path)
	case "postgres":
		return nil, fmt.Errorf("storage.driver %q: %w", cfg.Driver, ErrDriverNotImplemented)
	default:
		return nil, fmt.Errorf("unknown storage driver %q", cfg.Driver)
	}
}

// Rebind converts `?` placeholders to `$n` on postgres; sqlite is identity.
func (d *DB) Rebind(query string) string {
	if d.dialect == DialectSQLite {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Ping verifies connectivity within timeout.
func (d *DB) Ping(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return d.PingContext(ctx)
}
