package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
)

//go:embed migrations/*.sql
var migrations embed.FS

var baselineTable = regexp.MustCompile("(?m)^CREATE TABLE ([a-z_][a-z_0-9]*) \\(")

// Migrate serializes startup and commits migration SQL with its history in
// the same PostgreSQL transaction.
func Migrate(ctx context.Context, db *sql.DB) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(118173437, 7850947)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS oss_gateway_migrations (
		name text PRIMARY KEY, checksum text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return err
	}
	var appliedCount int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM oss_gateway_migrations").Scan(&appliedCount); err != nil {
		return err
	}
	if appliedCount > len(files) {
		return errors.New("database has migrations newer than this API")
	}
	for index, name := range files {
		content, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(content)
		checksum := hex.EncodeToString(digest[:])
		var recorded string
		err = tx.QueryRowContext(ctx, "SELECT checksum FROM oss_gateway_migrations WHERE name=$1", name).Scan(&recorded)
		switch {
		case err == nil:
			if recorded != checksum {
				return fmt.Errorf("migration %s checksum mismatch", name)
			}
			continue
		case !errors.Is(err, sql.ErrNoRows):
			return err
		case index < appliedCount:
			return fmt.Errorf("migration history is missing %s", name)
		}
		adopt := false
		if index == 0 {
			adopt, err = hasEntBaseline(ctx, tx, content)
			if err != nil {
				return err
			}
		}
		if !adopt {
			if _, err := tx.ExecContext(ctx, string(content)); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO oss_gateway_migrations (name, checksum) VALUES ($1, $2)", name, checksum); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Previous releases used Ent's additive schema synchronization. Adopt only a
// complete set of the baseline tables, within the application's schema.
func hasEntBaseline(ctx context.Context, tx *sql.Tx, baseline []byte) (bool, error) {
	tables := baselineTable.FindAllSubmatch(baseline, -1)
	if len(tables) == 0 {
		return false, errors.New("Ent baseline contains no tables")
	}
	var present int
	for _, table := range tables {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND c.relname = $1 AND c.relkind = 'r'
		)`, string(table[1])).Scan(&exists); err != nil {
			return false, err
		}
		if exists {
			present++
		}
	}
	if present != 0 && present != len(tables) {
		return false, fmt.Errorf("existing schema contains %d of %d Ent baseline tables", present, len(tables))
	}
	return present == len(tables), nil
}
