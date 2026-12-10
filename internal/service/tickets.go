package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"support-desk/internal/repository"
)

const ticketPageSize = 20

var ErrInvalidTicketFilter = errors.New("invalid ticket filter")
var ErrTicketUserNotFound = errors.New("ticket user not found")

type TicketPage struct {
	Items    []repository.TicketSummary `json:"items"`
	Total    int64                      `json:"total"`
	Page     int64                      `json:"page"`
	PageSize int                        `json:"page_size"`
	Status   string                     `json:"-"`
	Previous int64                      `json:"-"`
	Next     int64                      `json:"-"`
}

type Tickets struct {
	db *repository.Postgres
}

func NewTickets(db *repository.Postgres) *Tickets {
	return &Tickets{db: db}
}

func (s *Tickets) List(ctx context.Context, userID int64, status, rawPage string) (TicketPage, error) {
	switch status {
	case "", "new", "in_progress", "closed":
	default:
		return TicketPage{}, fmt.Errorf("%w: status must be new, in_progress or closed", ErrInvalidTicketFilter)
	}

	page := int64(1)
	if rawPage != "" {
		number, err := strconv.ParseInt(rawPage, 10, 32)
		if err != nil || number < 1 {
			return TicketPage{}, fmt.Errorf("%w: page must be a positive integer", ErrInvalidTicketFilter)
		}
		page = number
	}

	items, total, err := s.db.ListTickets(ctx, userID, status, ticketPageSize, (page-1)*ticketPageSize)
	if errors.Is(err, repository.ErrUserNotFound) {
		return TicketPage{}, ErrTicketUserNotFound
	}
	if err != nil {
		return TicketPage{}, fmt.Errorf("list tickets: %w", err)
	}

	result := TicketPage{Items: items, Total: total, Page: page, PageSize: ticketPageSize, Status: status}
	last := max(int64(1), (total+ticketPageSize-1)/ticketPageSize)
	if page > 1 {
		result.Previous = min(page-1, last)
	}
	if page < last {
		result.Next = page + 1
	}
	return result, nil
}

var ErrInvalidTicketID = errors.New("invalid ticket ID")
var ErrTicketNotFound = errors.New("ticket not found")

func (s *Tickets) Get(ctx context.Context, userID int64, rawID string) (TicketCard, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		return TicketCard{}, ErrInvalidTicketID
	}

	ticket, err := s.db.GetTicket(ctx, userID, id)
	switch {
	case errors.Is(err, repository.ErrUserNotFound):
		return TicketCard{}, ErrTicketUserNotFound
	case errors.Is(err, repository.ErrTicketNotFound):
		return TicketCard{}, ErrTicketNotFound
	case err != nil:
		return TicketCard{}, fmt.Errorf("get ticket: %w", err)
	default:
		return TicketCard{TicketDetail: ticket, Reaction: calculateReaction(ticket, time.Now())}, nil
	}
}

var ErrInvalidCommentBody = errors.New("comment must contain between 1 and 2000 characters")

func (s *Tickets) AddComment(ctx context.Context, userID int64, rawID, body string) (repository.TicketComment, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		return repository.TicketComment{}, ErrInvalidTicketID
	}
	body = strings.TrimSpace(body)
	if body == "" || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || utf8.RuneCountInString(body) > 2000 {
		return repository.TicketComment{}, ErrInvalidCommentBody
	}

	comment, err := s.db.AddComment(ctx, userID, id, body)
	switch {
	case errors.Is(err, repository.ErrUserNotFound):
		return repository.TicketComment{}, ErrTicketUserNotFound
	case errors.Is(err, repository.ErrTicketNotFound):
		return repository.TicketComment{}, ErrTicketNotFound
	case err != nil:
		return repository.TicketComment{}, fmt.Errorf("add ticket comment: %w", err)
	default:
		return comment, nil
	}
}

var ErrInvalidTicketStatus = errors.New("invalid ticket status")
var ErrTicketStatusForbidden = errors.New("ticket status update is forbidden")
var ErrTicketStatusConflict = errors.New("ticket status transition is not allowed")

func (s *Tickets) ChangeStatus(ctx context.Context, userID int64, rawID, target string) (repository.TicketStatus, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		return repository.TicketStatus{}, ErrInvalidTicketID
	}

	expected, valid := expectedTicketStatus(target)
	if !valid {
		return repository.TicketStatus{}, ErrInvalidTicketStatus
	}

	ticket, err := s.db.ChangeTicketStatus(ctx, userID, id, expected, target)
	switch {
	case errors.Is(err, repository.ErrUserNotFound):
		return repository.TicketStatus{}, ErrTicketUserNotFound
	case errors.Is(err, repository.ErrTicketNotFound):
		return repository.TicketStatus{}, ErrTicketNotFound
	case errors.Is(err, repository.ErrTicketStatusForbidden):
		return repository.TicketStatus{}, ErrTicketStatusForbidden
	case errors.Is(err, repository.ErrTicketStatusConflict):
		return repository.TicketStatus{}, ErrTicketStatusConflict
	case err != nil:
		return repository.TicketStatus{}, fmt.Errorf("change ticket status: %w", err)
	default:
		return ticket, nil
	}
}

func expectedTicketStatus(target string) (string, bool) {
	switch target {
	case "new":
		return "", true // Only an unchanged status is allowed.
	case "in_progress":
		return "new", true
	case "closed":
		return "in_progress", true
	default:
		return "", false
	}
}

type NewTicket struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	CategoryID int64  `json:"category_id"`
}

var ErrInvalidTicketTitle = errors.New("invalid ticket title")
var ErrInvalidTicketBody = errors.New("invalid ticket description")
var ErrInvalidTicketCategory = errors.New("invalid ticket category")

func (s *Tickets) ListCategories(ctx context.Context) ([]repository.CategoryOption, error) {
	return s.db.ListCategories(ctx)
}

func (s *Tickets) Create(ctx context.Context, userID int64, draft NewTicket) (repository.TicketDetail, error) {
	title := strings.TrimSpace(draft.Title)
	if title == "" || !utf8.ValidString(title) || strings.ContainsRune(title, 0) {
		return repository.TicketDetail{}, ErrInvalidTicketTitle
	}
	body := strings.TrimSpace(draft.Body)
	if body == "" || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return repository.TicketDetail{}, ErrInvalidTicketBody
	}
	if draft.CategoryID < 1 {
		return repository.TicketDetail{}, ErrInvalidTicketCategory
	}

	ticket, err := s.db.CreateTicket(ctx, userID, draft.CategoryID, title, body)
	switch {
	case errors.Is(err, repository.ErrUserNotFound):
		return repository.TicketDetail{}, ErrTicketUserNotFound
	case errors.Is(err, repository.ErrTicketCategoryNotFound):
		return repository.TicketDetail{}, ErrInvalidTicketCategory
	case err != nil:
		return repository.TicketDetail{}, fmt.Errorf("create ticket: %w", err)
	default:
		return ticket, nil
	}
}

type TicketCard struct {
	repository.TicketDetail
	Reaction TicketReaction `json:"reaction"`
}

type TicketReaction struct {
	TargetMinutes    int        `json:"target_minutes"`
	State            string     `json:"state"`
	FirstResponseAt  *time.Time `json:"first_response_at"`
	ResponseSeconds  *int64     `json:"response_seconds"`
	RemainingSeconds *int64     `json:"remaining_seconds"`
	OverdueSeconds   *int64     `json:"overdue_seconds"`
}

func calculateReaction(ticket repository.TicketDetail, now time.Time) TicketReaction {
	reaction := TicketReaction{TargetMinutes: ticket.ResponseTargetMinutes}
	deadline := ticket.CreatedAt.Add(time.Duration(reaction.TargetMinutes) * time.Minute)

	// The repository orders comments by creation time and then ID.
	for _, comment := range ticket.Comments {
		if comment.AuthorRole != "agent" || comment.AuthorID == ticket.RequesterID {
			continue
		}
		reaction.FirstResponseAt = &comment.CreatedAt
		reaction.ResponseSeconds = durationSeconds(comment.CreatedAt.Sub(ticket.CreatedAt))
		reaction.State = "on_time"
		if comment.CreatedAt.After(deadline) {
			reaction.State = "late"
			reaction.OverdueSeconds = durationSeconds(comment.CreatedAt.Sub(deadline))
		}
		return reaction
	}

	if now.After(deadline) {
		reaction.State = "waiting_overdue"
		reaction.OverdueSeconds = durationSeconds(now.Sub(deadline))
	} else {
		reaction.State = "waiting"
		reaction.RemainingSeconds = durationSeconds(deadline.Sub(now))
	}
	return reaction
}

func durationSeconds(d time.Duration) *int64 {
	seconds := int64(d / time.Second)
	return &seconds
}

func (r TicketReaction) Description() string {
	switch r.State {
	case "waiting":
		return "Ожидает ответа. До истечения норматива: " + formatReactionSeconds(*r.RemainingSeconds) + "."
	case "waiting_overdue":
		return "Ответа пока нет. Норматив превышен на " + formatReactionSeconds(*r.OverdueSeconds) + "."
	case "on_time":
		return "Первый ответ через " + formatReactionSeconds(*r.ResponseSeconds) + ". В срок."
	case "late":
		return "Первый ответ через " + formatReactionSeconds(*r.ResponseSeconds) +
			". Просрочка: " + formatReactionSeconds(*r.OverdueSeconds) + "."
	default:
		return ""
	}
}

func formatReactionSeconds(seconds int64) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%d с", seconds)
	case seconds%60 == 0:
		return fmt.Sprintf("%d мин", seconds/60)
	default:
		return fmt.Sprintf("%d мин %d с", seconds/60, seconds%60)
	}
}

type TicketSummaryCategory struct {
	repository.CategoryTicketCounts
	OverdueShare *float64 `json:"overdue_share"`
}

type TicketSummary struct {
	Categories []TicketSummaryCategory `json:"categories"`
}

func (c TicketSummaryCategory) OverduePercent() string {
	if c.OverdueShare == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", *c.OverdueShare*100)
}

func (s *Tickets) Summary(ctx context.Context) (TicketSummary, error) {
	counts, err := s.db.TicketSummaryByCategory(ctx)
	if err != nil {
		return TicketSummary{}, fmt.Errorf("summarize open tickets: %w", err)
	}

	summary := TicketSummary{Categories: make([]TicketSummaryCategory, 0, len(counts))}
	for _, row := range counts {
		category := TicketSummaryCategory{CategoryTicketCounts: row}
		if row.OpenCount > 0 {
			share := float64(row.OverdueCount) / float64(row.OpenCount)
			category.OverdueShare = &share
		}
		summary.Categories = append(summary.Categories, category)
	}
	return summary, nil
}
