package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var ErrUserNotFound = errors.New("user not found")

type LoginUser struct {
	ID           int64
	PasswordHash string
}

func (db *Postgres) FindLoginUser(ctx context.Context, login string) (LoginUser, error) {
	var user LoginUser
	err := db.pool.QueryRow(ctx, `
		SELECT id, password_hash
		FROM users
		WHERE login = $1
		ORDER BY id
		LIMIT 1
	`, login).Scan(&user.ID, &user.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return LoginUser{}, ErrUserNotFound
	}
	return user, err
}

func (db *Postgres) SeedDemoUser(ctx context.Context, passwordHash string) (bool, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return false, err
	}
	result, err := tx.Exec(ctx, `
		INSERT INTO users (login, password_hash, display_name, role)
		SELECT 'demo', $1, 'Демо-пользователь', 'requester'
		WHERE NOT EXISTS (SELECT 1 FROM users WHERE login = 'demo')
	`, passwordHash)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() == 1, tx.Commit(ctx)
}
