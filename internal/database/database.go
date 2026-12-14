// Package database connects a service to its PostgreSQL database, through PgBouncer when there is one, and applies
// its migrations.
package database

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Env is how the variables are read, os.Getenv by default.
type Env func(string) string

// URL is the connection string the service uses at runtime. DATABASE_URL wins when it is set; otherwise it is built
// from DB_HOST, DB_PORT, DB_USERNAME, DB_PASSWORD and DB_DATABASE. When PgBouncer sits in front of Postgres, this is
// the pooled address.
func URL(getenv Env) string {
	if getenv == nil {
		getenv = os.Getenv
	}

	if value := getenv("DATABASE_URL"); value != "" {
		return value
	}

	return build(getenv, getenv("DB_HOST"), getenv("DB_PORT"))
}

// DirectURL is the connection string of the migrations, which need a direct connection to Postgres: they hold a
// session-level advisory lock, which a transaction-mode pooler such as PgBouncer does not keep. DIRECT_DATABASE_URL
// wins, then DB_DIRECT_HOST and DB_DIRECT_PORT with the other DB_* variables, then URL, which is right when there is
// no pooler.
func DirectURL(getenv Env) string {
	if getenv == nil {
		getenv = os.Getenv
	}

	if value := getenv("DIRECT_DATABASE_URL"); value != "" {
		return value
	}

	if getenv("DB_DIRECT_HOST") == "" {
		return URL(getenv)
	}

	port := getenv("DB_DIRECT_PORT")
	if port == "" {
		port = getenv("DB_PORT")
	}

	return build(getenv, getenv("DB_DIRECT_HOST"), port)
}

// Schema is the schema of the service's tables: the URL's schema parameter, or DB_SCHEMA, or public.
func Schema(getenv Env) string {
	if getenv == nil {
		getenv = os.Getenv
	}

	if parsed, err := url.Parse(URL(getenv)); err == nil {
		if schema := parsed.Query().Get("schema"); schema != "" {
			return schema
		}
	}

	return "public"
}

func build(getenv Env, host, port string) string {
	value := func(name, def string) string {
		if v := getenv(name); v != "" {
			return v
		}

		return def
	}

	if host == "" {
		host = "localhost"
	}

	if port == "" {
		port = "5432"
	}

	u := url.URL{
		Scheme:   "postgresql",
		User:     url.UserPassword(value("DB_USERNAME", "postgres"), getenv("DB_PASSWORD")),
		Host:     host + ":" + port,
		Path:     "/" + value("DB_DATABASE", "postgres"),
		RawQuery: url.Values{"schema": {value("DB_SCHEMA", "public")}}.Encode(),
	}

	return u.String()
}

// Config is the pgx configuration of a connection string. The schema parameter, which PostgreSQL does not know, is
// dropped (queries qualify their tables), and so is Prisma's pgbouncer flag. Statements are sent unnamed, which
// PgBouncer's transaction pooling handles as is. Queries made in a traced request are spans of its trace: the SQL is
// recorded, which has placeholders for the values, never the values themselves.
func Config(connString string) (*pgxpool.Config, error) {
	parsed, err := url.Parse(connString)
	if err != nil {
		return nil, fmt.Errorf("invalid database URL: %w", err)
	}

	q := parsed.Query()
	q.Del("schema")
	q.Del("pgbouncer")
	parsed.RawQuery = q.Encode()

	config, err := pgxpool.ParseConfig(parsed.String())
	if err != nil {
		return nil, err
	}

	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	config.ConnConfig.Tracer = otelpgx.NewTracer()

	return config, nil
}

// Open is a pool of connections to the database. It does not wait for the database: queries fail until it answers.
func Open(ctx context.Context, connString string) (*pgxpool.Pool, error) {
	config, err := Config(connString)
	if err != nil {
		return nil, err
	}

	return pgxpool.NewWithConfig(ctx, config)
}
