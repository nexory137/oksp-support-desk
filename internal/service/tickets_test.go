package service

import (
	"testing"
	"time"

	"support-desk/internal/repository"
)

func TestCalculateReaction(t *testing.T) {
	created := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	const requester = 2
	comment := func(authorID int64, role string, minutes int) repository.TicketComment {
		return repository.TicketComment{
			AuthorID: authorID, AuthorRole: role, CreatedAt: created.Add(time.Duration(minutes) * time.Minute),
		}
	}
	ownComment := comment(requester, "agent", 1)
	requesterComment := comment(10, "requester", 2)
	tests := []struct {
		name      string
		now       int
		comments  []repository.TicketComment
		wantState string
		response  int64
		remaining int64
		overdue   int64
	}{
		{"ignores requester and selects earliest staff reply", 90, []repository.TicketComment{
			ownComment, requesterComment, comment(1, "agent", 12), comment(1, "agent", 42),
		}, "on_time", 720, -1, -1},
		{"reply exactly at deadline", 90, []repository.TicketComment{comment(1, "agent", 30)}, "on_time", 1800, -1, -1},
		{"late reply", 90, []repository.TicketComment{comment(1, "agent", 42)}, "late", 2520, -1, 720},
		{"still waiting", 12, []repository.TicketComment{ownComment}, "waiting", -1, 1080, -1},
		{"waiting at the deadline", 30, nil, "waiting", -1, 0, -1},
		{"waiting overdue", 42, []repository.TicketComment{requesterComment}, "waiting_overdue", -1, -1, 720},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ticket := repository.TicketDetail{
				TicketSummary: repository.TicketSummary{CreatedAt: created}, RequesterID: requester,
				ResponseTargetMinutes: 30, Comments: tt.comments,
			}
			reaction := calculateReaction(ticket, created.Add(time.Duration(tt.now)*time.Minute))
			if reaction.State != tt.wantState || reaction.TargetMinutes != 30 {
				t.Fatalf("got state %s and target %d, want %s and 30", reaction.State, reaction.TargetMinutes, tt.wantState)
			}
			assertReactionSeconds(t, "response", reaction.ResponseSeconds, tt.response)
			assertReactionSeconds(t, "remaining", reaction.RemainingSeconds, tt.remaining)
			assertReactionSeconds(t, "overdue", reaction.OverdueSeconds, tt.overdue)
			if tt.response < 0 {
				if reaction.FirstResponseAt != nil {
					t.Fatalf("first response should be nil, got %v", reaction.FirstResponseAt)
				}
			} else if reaction.FirstResponseAt == nil || !reaction.FirstResponseAt.Equal(created.Add(time.Duration(tt.response)*time.Second)) {
				t.Fatalf("incorrect first response time: %v", reaction.FirstResponseAt)
			}
		})
	}
}

func assertReactionSeconds(t *testing.T, name string, value *int64, want int64) {
	t.Helper()
	if want < 0 {
		if value != nil {
			t.Fatalf("%s seconds = %d, want nil", name, *value)
		}
		return
	}
	if value == nil {
		t.Fatalf("%s seconds = nil, want %d", name, want)
	}
	if *value != want {
		t.Fatalf("%s seconds = %d, want %d", name, *value, want)
	}
}

func TestExpectedTicketStatus(t *testing.T) {
	for _, tt := range []struct {
		target, expected string
		ok               bool
	}{
		{"new", "", true},
		{"in_progress", "new", true},
		{"closed", "in_progress", true},
		{"cancelled", "", false},
		{"", "", false},
	} {
		t.Run(tt.target, func(t *testing.T) {
			expected, ok := expectedTicketStatus(tt.target)
			if expected != tt.expected || ok != tt.ok {
				t.Fatalf("expectedTicketStatus(%q) = %q, %t; want %q, %t", tt.target, expected, ok, tt.expected, tt.ok)
			}
		})
	}
}
