package seed

import (
	"reflect"
	"testing"
	"time"
)

func TestDatasetSizes(t *testing.T) {
	anchor := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for name, want := range map[string]Counts{
		"small": {Users: 50, Categories: 5, Tickets: 300, Comments: 900},
		"work":  {Users: 3000, Categories: 10, Tickets: 50000, Comments: 150000},
	} {
		t.Run(name, func(t *testing.T) {
			dataset, err := New(name, anchor)
			if err != nil {
				t.Fatal(err)
			}
			if dataset.Counts != want {
				t.Fatalf("counts = %+v, want %+v", dataset.Counts, want)
			}
			repeat, err := New(name, anchor)
			if err != nil {
				t.Fatal(err)
			}
			lastTicket := dataset.Counts.Tickets - 1
			lastComment := dataset.Counts.Comments - 1
			if !reflect.DeepEqual(dataset.TicketRow(lastTicket), repeat.TicketRow(lastTicket)) ||
				!reflect.DeepEqual(dataset.CommentRow(lastComment), repeat.CommentRow(lastComment)) {
				t.Fatal("same dataset and anchor generated different rows")
			}
			if got := dataset.CommentRow(lastComment)[1]; got != int64(lastTicket+1) {
				t.Fatalf("last comment belongs to ticket %v, want %d", got, lastTicket+1)
			}
		})
	}
}
