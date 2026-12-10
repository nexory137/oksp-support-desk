package repository

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"support-desk/internal/perfprofile"
)

type Postgres struct {
	pool *pgxpool.Pool
}

func OpenPostgres(ctx context.Context, prefix string) (*Postgres, error) {
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		return nil, fmt.Errorf("parse PostgreSQL connection settings: %w", err)
	}
	config.ConnConfig.Database = prefix
	config.ConnConfig.RuntimeParams["search_path"] = prefix
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	if os.Getenv("PROFILE_SQL") == "1" {
		config.ConnConfig.Tracer = perfprofile.QueryTracer{}
	}

	if raw := os.Getenv("PGPOOL_MAX_CONNS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("PGPOOL_MAX_CONNS must be a positive integer")
		}
		config.MaxConns = int32(n)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL connection pool: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

func (db *Postgres) CheckSchema(ctx context.Context) error {
	_, err := db.pool.Exec(ctx, "SELECT 1 FROM users, categories, tickets, comments LIMIT 0")
	return err
}

func (db *Postgres) Close() {
	db.pool.Close()
}
