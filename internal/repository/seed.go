package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"support-desk/internal/seed"
)

var ErrSeedDatabaseNotEmpty = errors.New("database is not empty; use RESET=1 to replace the dataset")

const countDatasetRows = `
	SELECT (SELECT count(*) FROM users),
	       (SELECT count(*) FROM categories),
	       (SELECT count(*) FROM tickets),
	       (SELECT count(*) FROM comments)
`

func scanSeedCounts(row pgx.Row) (seed.Counts, error) {
	var counts seed.Counts
	err := row.Scan(&counts.Users, &counts.Categories, &counts.Tickets, &counts.Comments)
	return counts, err
}

func (db *Postgres) SeedCounts(ctx context.Context) (seed.Counts, error) {
	return scanSeedCounts(db.pool.QueryRow(ctx, countDatasetRows))
}

func (db *Postgres) SeedDataset(ctx context.Context, data seed.Dataset, reset bool) (seed.Counts, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return seed.Counts{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "LOCK TABLE users, categories, tickets, comments IN ACCESS EXCLUSIVE MODE"); err != nil {
		return seed.Counts{}, err
	}

	var hasData bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users) OR EXISTS (SELECT 1 FROM categories)
		    OR EXISTS (SELECT 1 FROM tickets) OR EXISTS (SELECT 1 FROM comments)
	`).Scan(&hasData)
	if err != nil {
		return seed.Counts{}, err
	}
	if hasData && !reset {
		return seed.Counts{}, ErrSeedDatabaseNotEmpty
	}
	if reset {
		if _, err := tx.Exec(ctx, "TRUNCATE comments, tickets, categories, users RESTART IDENTITY"); err != nil {
			return seed.Counts{}, fmt.Errorf("clear dataset: %w", err)
		}
	}

	tables := []struct {
		name    string
		columns []string
		count   int
		row     func(int) []any
	}{
		{"users", []string{"id", "login", "password_hash", "display_name", "role"}, data.Counts.Users, data.UserRow},
		{"categories", []string{"id", "name", "response_target_minutes"}, data.Counts.Categories, data.CategoryRow},
		{"tickets", []string{"id", "requester_id", "category_id", "title", "body", "status", "created_at"}, data.Counts.Tickets, data.TicketRow},
		{"comments", []string{"id", "ticket_id", "author_id", "body", "created_at"}, data.Counts.Comments, data.CommentRow},
	}
	for _, table := range tables {
		rows := pgx.CopyFromSlice(table.count, func(i int) ([]any, error) { return table.row(i), nil })
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{table.name}, table.columns, rows); err != nil {
			return seed.Counts{}, fmt.Errorf("fill %s: %w", table.name, err)
		}
		// CopyFrom uses explicit IDs, so advance the identity for future API writes.
		restart := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN id RESTART WITH %d", pgx.Identifier{table.name}.Sanitize(), table.count+1)
		if _, err := tx.Exec(ctx, restart); err != nil {
			return seed.Counts{}, fmt.Errorf("restart %s identity: %w", table.name, err)
		}
	}

	actual, err := scanSeedCounts(tx.QueryRow(ctx, countDatasetRows))
	if err != nil {
		return seed.Counts{}, err
	}
	if actual != data.Counts {
		return seed.Counts{}, fmt.Errorf("unexpected row counts: got %+v, want %+v", actual, data.Counts)
	}
	if err := tx.Commit(ctx); err != nil {
		return seed.Counts{}, err
	}
	return actual, nil
}
