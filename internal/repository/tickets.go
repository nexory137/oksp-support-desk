package repository

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type TicketSummary struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Category  string    `json:"category"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type TicketComment struct {
	ID         int64     `json:"id"`
	Author     string    `json:"author"`
	AuthorID   int64     `json:"-"`
	AuthorRole string    `json:"-"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

type TicketDetail struct {
	TicketSummary
	Body                  string          `json:"body"`
	Requester             string          `json:"requester"`
	Comments              []TicketComment `json:"comments"`
	CanChangeStatus       bool            `json:"-"`
	RequesterID           int64           `json:"-"`
	ResponseTargetMinutes int             `json:"-"`
}

var ErrTicketNotFound = errors.New("ticket not found")

const ticketSource = `
	FROM tickets AS t
	JOIN categories AS c ON c.id = t.category_id
`

const ticketVisibility = ` WHERE ($1::boolean OR t.requester_id = $2) `

const visibleTickets = ticketSource + ticketVisibility + `
	AND ($3::text = '' OR t.status = $3)
`

func (db *Postgres) ListTickets(ctx context.Context, userID int64, status string, limit int, offset int64) ([]TicketSummary, int64, error) {
	// Read the user's role, the total and the page from the same database snapshot.
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback(ctx)

	isAgent, err := ticketAgent(ctx, tx, userID)
	if err != nil {
		return nil, 0, err
	}

	var total int64
	if err := tx.QueryRow(ctx, "SELECT count(*)"+visibleTickets, isAgent, userID, status).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := tx.Query(ctx, `
		SELECT t.id, t.title, c.name AS category, t.status, t.created_at
	`+visibleTickets+`
		ORDER BY t.created_at DESC, t.id DESC
		LIMIT $4 OFFSET $5
	`, isAgent, userID, status, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByName[TicketSummary])
	if err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (db *Postgres) GetTicket(ctx context.Context, userID, ticketID int64) (TicketDetail, error) {
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return TicketDetail{}, err
	}
	defer tx.Rollback(ctx)

	isAgent, err := ticketAgent(ctx, tx, userID)
	if err != nil {
		return TicketDetail{}, err
	}

	ticket := TicketDetail{CanChangeStatus: isAgent}
	err = tx.QueryRow(ctx, `
		SELECT t.id, t.title, c.name, t.status, t.created_at, t.body, requester.display_name,
		       t.requester_id, c.response_target_minutes
	`+ticketSource+`
		JOIN users AS requester ON requester.id = t.requester_id
	`+ticketVisibility+`
		AND t.id = $3
	`, isAgent, userID, ticketID).Scan(
		&ticket.ID, &ticket.Title, &ticket.Category, &ticket.Status,
		&ticket.CreatedAt, &ticket.Body, &ticket.Requester,
		&ticket.RequesterID, &ticket.ResponseTargetMinutes,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return TicketDetail{}, ErrTicketNotFound
	}
	if err != nil {
		return TicketDetail{}, err
	}

	rows, err := tx.Query(ctx, `
		SELECT cm.id, author.display_name AS author, cm.body, cm.created_at,
		       cm.author_id, author.role AS author_role
		FROM comments AS cm
		JOIN users AS author ON author.id = cm.author_id
		WHERE cm.ticket_id = $1
		ORDER BY cm.created_at, cm.id
	`, ticketID)
	if err != nil {
		return TicketDetail{}, err
	}
	ticket.Comments, err = pgx.CollectRows(rows, pgx.RowToStructByName[TicketComment])
	if err != nil {
		return TicketDetail{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TicketDetail{}, err
	}
	return ticket, nil
}

func ticketAgent(ctx context.Context, tx pgx.Tx, userID int64) (bool, error) {
	var role string
	err := tx.QueryRow(ctx, "SELECT role FROM users WHERE id = $1", userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrUserNotFound
	}
	return role == "agent", err
}

func (db *Postgres) AddComment(ctx context.Context, userID, ticketID int64, body string) (TicketComment, error) {
	var comment TicketComment
	err := db.pool.QueryRow(ctx, `
		WITH inserted AS (
			INSERT INTO comments (ticket_id, author_id, body)
			SELECT t.id, actor.id, $3
			FROM tickets AS t
			JOIN users AS actor ON actor.id = $1
			WHERE t.id = $2
			  AND (actor.role = 'agent' OR t.requester_id = actor.id)
			RETURNING id, author_id, body, created_at
		)
		SELECT inserted.id, author.display_name, inserted.body, inserted.created_at
		FROM inserted
		JOIN users AS author ON author.id = inserted.author_id
	`, userID, ticketID, body).Scan(&comment.ID, &comment.Author, &comment.Body, &comment.CreatedAt)
	if !errors.Is(err, pgx.ErrNoRows) {
		return comment, err
	}

	// An insert can be denied because the user disappeared or the ticket is inaccessible.
	var userExists bool
	if err := db.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)", userID).Scan(&userExists); err != nil {
		return TicketComment{}, err
	}
	if !userExists {
		return TicketComment{}, ErrUserNotFound
	}
	return TicketComment{}, ErrTicketNotFound
}

var ErrTicketStatusForbidden = errors.New("only agents can change ticket status")
var ErrTicketStatusConflict = errors.New("ticket status transition is not allowed")

type TicketStatus struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

func (db *Postgres) ChangeTicketStatus(ctx context.Context, userID, ticketID int64, expected, target string) (TicketStatus, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return TicketStatus{}, err
	}
	defer tx.Rollback(ctx)

	isAgent, err := ticketAgent(ctx, tx, userID)
	if err != nil {
		return TicketStatus{}, err
	}
	if !isAgent {
		return TicketStatus{}, ErrTicketStatusForbidden
	}

	result := TicketStatus{ID: ticketID}
	err = tx.QueryRow(ctx, "SELECT status FROM tickets WHERE id = $1 FOR UPDATE", ticketID).Scan(&result.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return TicketStatus{}, ErrTicketNotFound
	}
	if err != nil {
		return TicketStatus{}, err
	}

	if result.Status != target {
		if result.Status != expected {
			return TicketStatus{}, ErrTicketStatusConflict
		}
		err = tx.QueryRow(ctx, "UPDATE tickets SET status = $2 WHERE id = $1 RETURNING status", ticketID, target).Scan(&result.Status)
		if err != nil {
			return TicketStatus{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return TicketStatus{}, err
	}
	return result, nil
}

type CategoryOption struct {
	ID   int64
	Name string
}

var ErrTicketCategoryNotFound = errors.New("ticket category not found")

func (db *Postgres) ListCategories(ctx context.Context) ([]CategoryOption, error) {
	rows, err := db.pool.Query(ctx, "SELECT id, name FROM categories ORDER BY name, id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[CategoryOption])
}

func (db *Postgres) CreateTicket(ctx context.Context, userID, categoryID int64, title, body string) (TicketDetail, error) {
	ticket := TicketDetail{Comments: []TicketComment{}}
	err := db.pool.QueryRow(ctx, `
		WITH created AS (
			INSERT INTO tickets (requester_id, category_id, title, body)
			SELECT requester.id, category.id, $3, $4
			FROM users AS requester
			CROSS JOIN categories AS category
			WHERE requester.id = $1 AND category.id = $2
			RETURNING id, requester_id, category_id, title, body, status, created_at
		)
		SELECT created.id, created.title, category.name, created.status,
		       created.created_at, created.body, requester.display_name
		FROM created
		JOIN categories AS category ON category.id = created.category_id
		JOIN users AS requester ON requester.id = created.requester_id
	`, userID, categoryID, title, body).Scan(
		&ticket.ID, &ticket.Title, &ticket.Category, &ticket.Status,
		&ticket.CreatedAt, &ticket.Body, &ticket.Requester,
	)
	if !errors.Is(err, pgx.ErrNoRows) {
		return ticket, err
	}

	var userExists bool
	if err := db.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)", userID).Scan(&userExists); err != nil {
		return TicketDetail{}, err
	}
	if !userExists {
		return TicketDetail{}, ErrUserNotFound
	}
	return TicketDetail{}, ErrTicketCategoryNotFound
}

type CategoryTicketCounts struct {
	CategoryID   int64  `json:"category_id"`
	Category     string `json:"category"`
	OpenCount    int64  `json:"open_count"`
	OverdueCount int64  `json:"overdue_count"`
}

func (db *Postgres) TicketSummaryByCategory(ctx context.Context) ([]CategoryTicketCounts, error) {
	rows, err := db.pool.Query(ctx, `
		WITH open_tickets AS (
			SELECT id, requester_id, category_id, created_at
			FROM tickets
			WHERE status IN ('new', 'in_progress')
		), first_replies AS (
			SELECT cm.ticket_id, min(cm.created_at) AS replied_at
			FROM comments AS cm
			JOIN open_tickets AS t ON t.id = cm.ticket_id
			JOIN users AS author ON author.id = cm.author_id
			WHERE author.role = 'agent' AND cm.author_id <> t.requester_id
			GROUP BY cm.ticket_id
		)
		SELECT c.id AS category_id, c.name AS category, count(t.id) AS open_count,
		       count(t.id) FILTER (
		           WHERE coalesce(r.replied_at, statement_timestamp())
		                 > t.created_at + make_interval(mins => c.response_target_minutes)
		       ) AS overdue_count
		FROM categories AS c
		LEFT JOIN open_tickets AS t ON t.category_id = c.id
		LEFT JOIN first_replies AS r ON r.ticket_id = t.id
		GROUP BY c.id, c.name
		ORDER BY c.name, c.id
	`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[CategoryTicketCounts])
}
