package database

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// An arbitrary key, the same in every service: two replicas never apply migrations at once.
const migrationLock = 7215403301

// Migrate applies the migrations (the .sql files of dir in files, in name order) that the database has not applied,
// each in a transaction, and records them in schema_migrations. It holds an advisory lock meanwhile, so that replicas
// starting together apply each migration once.
func Migrate(ctx context.Context, connString, schema string, files fs.FS, dir string, logger *slog.Logger) error {
	config, err := Config(connString)
	if err != nil {
		return err
	}

	// Migration files hold several statements, which only the simple protocol takes
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		return fmt.Errorf("connect for migrations: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock) //nolint:errcheck

	quoted := pgx.Identifier{schema}.Sanitize()

	setup := fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s;
CREATE TABLE IF NOT EXISTS %s."schema_migrations" ("version" TEXT PRIMARY KEY, "applied_at" TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP)`, quoted, quoted)
	if _, err := conn.Exec(ctx, setup); err != nil {
		return err
	}

	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return err
	}

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}

	sort.Strings(names)

	for _, name := range names {
		version := strings.TrimSuffix(name, ".sql")

		var applied bool
		if err := conn.QueryRow(ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s."schema_migrations" WHERE "version" = $1)`, quoted), version).Scan(&applied); err != nil {
			return err
		}

		if applied {
			continue
		}

		sql, err := fs.ReadFile(files, path.Join(dir, name))
		if err != nil {
			return err
		}

		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+quoted); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s."schema_migrations" ("version") VALUES ($1)`, quoted), version)

			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", version, err)
		}

		logger.Info("Migration applied", "migration", version)
	}

	return nil
}
