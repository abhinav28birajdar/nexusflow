package migrations

import (
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed *.sql
var files embed.FS

func Run(ctx context.Context, p *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(793118); CREATE TABLE IF NOT EXISTS schema_migrations(version text PRIMARY KEY, checksum text NOT NULL, applied timestamptz NOT NULL DEFAULT now())"); e != nil {
			return e
		}
		entries, err := files.ReadDir(".")
		if err != nil {
			return err
		}
		for _, f := range entries {
			b, e := files.ReadFile(f.Name())
			if e != nil {
				return e
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(b))
			var old string
			e = tx.QueryRow(ctx, "select checksum from schema_migrations where version=$1", f.Name()).Scan(&old)
			if e == nil {
				if old != sum {
					return fmt.Errorf("modified migration %s", f.Name())
				}
				continue
			}
			if e != pgx.ErrNoRows {
				return e
			}
			if _, e = tx.Exec(ctx, string(b)); e != nil {
				return fmt.Errorf("%s: %w", f.Name(), e)
			}
			if _, e = tx.Exec(ctx, "insert into schema_migrations(version,checksum) values($1,$2)", f.Name(), sum); e != nil {
				return e
			}
		}
		return nil
	})
}
