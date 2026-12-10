package seed

import (
	"fmt"
	"time"
)

type Counts struct {
	Users      int
	Categories int
	Tickets    int
	Comments   int
}

type Dataset struct {
	Counts Counts
	AsOf   time.Time
}

const commentsPerTicket = 3

// Fixed bcrypt hash of "demo" for the two synthetic accounts.
const demoHash = "$2a$10$aXTUj6.uBau3bdb.YhuT3uFLUHuSYkEbAvVFtoXuu7NXKJhUigXaO"

var categoryNames = [...]string{
	"Доступы", "Оборудование", "Программы", "Сеть", "Почта",
	"Учётные записи", "Печать", "Хранилище", "Телефония", "Другое",
}

var ticketStatuses = [...]string{"new", "in_progress", "closed"}

func New(name string, asOf time.Time) (Dataset, error) {
	var counts Counts
	switch name {
	case "small":
		counts = Counts{Users: 50, Categories: 5, Tickets: 300}
	case "work":
		counts = Counts{Users: 3000, Categories: 10, Tickets: 50000}
	default:
		return Dataset{}, fmt.Errorf("unknown dataset %q: use small or work", name)
	}
	counts.Comments = counts.Tickets * commentsPerTicket
	return Dataset{Counts: counts, AsOf: asOf.UTC().Truncate(time.Microsecond)}, nil
}

func (d Dataset) UserRow(i int) []any {
	id := int64(i + 1)
	if id == 1 {
		return []any{id, "bench_agent", demoHash, "Сотрудник для замеров", "agent"}
	}
	if id == 2 {
		return []any{id, "demo", demoHash, "Демо-пользователь", "requester"}
	}
	role := "requester"
	if id%10 == 0 {
		role = "agent"
	}
	return []any{id, fmt.Sprintf("user_%05d", id), "disabled", fmt.Sprintf("Пользователь №%d", id), role}
}

func categoryTarget(i int) int {
	return 60 + i*15
}

func (d Dataset) CategoryRow(i int) []any {
	return []any{int64(i + 1), categoryNames[i], categoryTarget(i)}
}

type ticketFixture struct {
	id, requesterID, categoryID int64
	createdAt                   time.Time
	responseTarget              time.Duration
	status                      string
	responseCase                int
}

func (d Dataset) ticket(i int) ticketFixture {
	category := i % d.Counts.Categories
	batch := i / d.Counts.Categories
	responseCase := (batch + category) % 4
	createdAt := d.AsOf.Add(-24*time.Hour - time.Duration(i%(14*24*60))*time.Minute)
	if responseCase == 2 {
		createdAt = d.AsOf.Add(-time.Duration(5+i%20) * time.Minute)
	}
	return ticketFixture{
		id:             int64(i + 1),
		requesterID:    int64(2 + i%(d.Counts.Users-1)),
		categoryID:     int64(category + 1),
		createdAt:      createdAt,
		responseTarget: time.Duration(categoryTarget(category)) * time.Minute,
		status:         ticketStatuses[(batch+2*category)%len(ticketStatuses)],
		responseCase:   responseCase,
	}
}

func (d Dataset) TicketRow(i int) []any {
	t := d.ticket(i)
	category := categoryNames[t.categoryID-1]
	title := fmt.Sprintf("%s: заявка №%d", category, t.id)
	body := fmt.Sprintf("Учебная заявка №%d. Нужна помощь по категории «%s».", t.id, category)
	return []any{t.id, t.requesterID, t.categoryID, title, body, t.status, t.createdAt}
}

func (d Dataset) CommentRow(i int) []any {
	t := d.ticket(i / commentsPerTicket)
	step := i % commentsPerTicket
	author := t.requesterID
	at := t.createdAt.Add(time.Duration(step+1) * time.Minute)
	body := "Дополнение автора к заявке."

	if step > 0 && (t.responseCase == 0 || t.responseCase == 1) {
		replyDelay := t.responseTarget / 2
		if t.responseCase == 1 {
			replyDelay = t.responseTarget + 15*time.Minute
		}
		at = t.createdAt.Add(replyDelay + time.Duration(step-1)*time.Minute)
		if step == 1 {
			author = 1
			body = "Ответ сотрудника поддержки."
		} else {
			body = "Уточнение автора после ответа поддержки."
		}
	}

	return []any{int64(i + 1), t.id, author, body, at}
}
