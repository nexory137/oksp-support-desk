//go:build integration

package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"support-desk/internal/repository"
	"support-desk/internal/seed"
	"support-desk/internal/service"
)

const testSchema = "oksp_test"
const testSecret = "oksp-integration-tests-only-secret"

func integrationRouter(t *testing.T) (http.Handler, *repository.Postgres) {
	t.Helper()
	if os.Getenv("RUN_OKSP_INTEGRATION") != "1" {
		t.Skip("run with the dedicated PostgreSQL from compose.test.yaml")
	}
	if os.Getenv("PGUSER") != "oksp_test_runner" || os.Getenv("PGHOST") == "" {
		t.Fatal("integration tests require the dedicated oksp_test database and test role")
	}
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	db, err := repository.OpenPostgres(ctx, testSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)

	data, err := seed.New("small", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SeedDataset(ctx, data, true); err != nil {
		t.Fatal(err)
	}
	auth, err := service.NewAuth(db, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewRouter(service.NewReadiness(db), auth, service.NewTickets(db), false)
	if err != nil {
		t.Fatal(err)
	}
	return router, db
}

func requestAPI(router http.Handler, method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func loginRequest(router http.Handler, user, password string) *httptest.ResponseRecorder {
	form := url.Values{"login": {user}, "password": {password}}
	request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func login(t *testing.T, router http.Handler, user string) *http.Cookie {
	t.Helper()
	response := loginRequest(router, user, "demo")
	assertStatus(t, response, http.StatusSeeOther)
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == authCookie {
			if !cookie.HttpOnly || cookie.MaxAge != 3600 || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("incorrect session attributes: HttpOnly=%t MaxAge=%d SameSite=%d",
					cookie.HttpOnly, cookie.MaxAge, cookie.SameSite)
			}
			return cookie
		}
	}
	t.Fatal("login did not set a session cookie")
	return nil
}

func assertStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("HTTP %d, want %d; body: %s", response.Code, want, response.Body)
	}
}

func decodeResponse[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON response: %v; body: %s", err, response.Body)
	}
	return value
}

func TestAPIAuthentication(t *testing.T) {
	router, _ := integrationRouter(t)
	assertStatus(t, loginRequest(router, "demo", "wrong password"), http.StatusUnauthorized)
	login(t, router, "demo")
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets", "", nil), http.StatusUnauthorized)
	page := requestAPI(router, http.MethodGet, "/", "", nil)
	assertStatus(t, page, http.StatusSeeOther)
	if page.Header().Get("Location") != "/login" {
		t.Fatalf("redirected to %q, want /login", page.Header().Get("Location"))
	}

	claims := jwt.RegisteredClaims{
		Issuer: "support-desk", Subject: "1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	expired := &http.Cookie{Name: authCookie, Value: token}
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/summary", "", expired), http.StatusUnauthorized)
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/summary", "", &http.Cookie{Name: authCookie, Value: "invalid"}), http.StatusUnauthorized)
}

func TestAPITicketListAndDetail(t *testing.T) {
	router, _ := integrationRouter(t)
	agent := login(t, router, "bench_agent")
	first := requestAPI(router, http.MethodGet, "/api/tickets?status=new&page=1", "", agent)
	second := requestAPI(router, http.MethodGet, "/api/tickets?status=new&page=2", "", agent)
	assertStatus(t, first, http.StatusOK)
	assertStatus(t, second, http.StatusOK)
	page1 := decodeResponse[service.TicketPage](t, first)
	page2 := decodeResponse[service.TicketPage](t, second)
	if len(page1.Items) != 20 || len(page2.Items) != 20 || page1.Total != page2.Total ||
		page1.Total <= 40 || page2.Page != 2 || page2.PageSize != 20 {
		t.Fatalf("unexpected pagination: totals %d/%d, lengths %d/%d, page %d",
			page1.Total, page2.Total, len(page1.Items), len(page2.Items), page2.Page)
	}
	seen := map[int64]bool{}
	for _, item := range append(page1.Items, page2.Items...) {
		if seen[item.ID] || item.Status != "new" || item.Category == "" || item.Title == "" || item.CreatedAt.IsZero() {
			t.Fatalf("unexpected item: %+v", item)
		}
		seen[item.ID] = true
	}

	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets?status=unknown", "", agent), http.StatusBadRequest)
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets?page=0", "", agent), http.StatusBadRequest)
	demo := login(t, router, "demo")
	detail := requestAPI(router, http.MethodGet, "/api/tickets/1", "", demo)
	assertStatus(t, detail, http.StatusOK)
	card := decodeResponse[service.TicketCard](t, detail)
	if card.ID != 1 || card.Body == "" || card.Requester != "Демо-пользователь" ||
		len(card.Comments) != 3 || card.Reaction.State != "on_time" || card.Reaction.FirstResponseAt == nil {
		t.Fatalf("unexpected card: %+v", card)
	}
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets/2", "", demo), http.StatusNotFound)
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets/2", "", agent), http.StatusOK)
	assertStatus(t, requestAPI(router, http.MethodGet, "/api/tickets/0", "", agent), http.StatusBadRequest)
	web := requestAPI(router, http.MethodGet, "/tickets/1", "", demo)
	assertStatus(t, web, http.StatusOK)
	if !strings.Contains(web.Body.String(), "Время реакции") || strings.Contains(web.Body.String(), "Взять в работу") {
		t.Fatal("requester's card is missing the reaction or shows the agent action")
	}
	assertStatus(t, requestAPI(router, http.MethodGet, "/tickets/new", "", demo), http.StatusOK)
}

func TestAPICreateTicketAndComment(t *testing.T) {
	router, _ := integrationRouter(t)
	demo := login(t, router, "demo")
	for _, body := range []string{
		`{"title":" ","body":"Description","category_id":1}`,
		`{"title":"Title","body":"","category_id":1}`,
		`{"title":"Title","body":"Description","category_id":999}`,
	} {
		assertStatus(t, requestAPI(router, http.MethodPost, "/api/tickets", body, demo), http.StatusUnprocessableEntity)
	}
	assertStatus(t, requestAPI(router, http.MethodPost, "/api/tickets",
		`{"title":"Title","body":"Description","category_id":1,"requester_id":1}`, demo), http.StatusBadRequest)

	created := requestAPI(router, http.MethodPost, "/api/tickets",
		`{"title":"New ticket","body":"Description","category_id":1}`, demo)
	assertStatus(t, created, http.StatusCreated)
	card := decodeResponse[repository.TicketDetail](t, created)
	path := "/api/tickets/" + strconv.FormatInt(card.ID, 10)
	if card.ID != 301 || card.Title != "New ticket" || card.Body != "Description" || card.Status != "new" ||
		card.Requester != "Демо-пользователь" || created.Header().Get("Location") != path {
		t.Fatalf("unexpected new ticket: %+v; Location: %q", card, created.Header().Get("Location"))
	}

	assertStatus(t, requestAPI(router, http.MethodPost, path+"/comments", `{"body":" "}`, demo), http.StatusUnprocessableEntity)
	assertStatus(t, requestAPI(router, http.MethodPost, "/api/tickets/2/comments", `{"body":"no access"}`, demo), http.StatusNotFound)
	reply := requestAPI(router, http.MethodPost, path+"/comments", `{"body":"  Comment  "}`, demo)
	assertStatus(t, reply, http.StatusCreated)
	comment := decodeResponse[repository.TicketComment](t, reply)
	if comment.ID != 901 || comment.Body != "Comment" || comment.Author != "Демо-пользователь" || comment.CreatedAt.IsZero() {
		t.Fatalf("unexpected created comment: %+v", comment)
	}
	detail := requestAPI(router, http.MethodGet, path, "", demo)
	assertStatus(t, detail, http.StatusOK)
	cardWithComment := decodeResponse[service.TicketCard](t, detail)
	if len(cardWithComment.Comments) != 1 || cardWithComment.Comments[0].ID != comment.ID ||
		cardWithComment.Reaction.FirstResponseAt != nil || cardWithComment.Reaction.ResponseSeconds != nil {
		t.Fatalf("comment was not persisted or was counted as an agent reply: %+v", cardWithComment)
	}
}

func TestAPITicketStatusPermissionsAndTransitions(t *testing.T) {
	router, _ := integrationRouter(t)
	demo := login(t, router, "demo")
	agent := login(t, router, "bench_agent")
	const path = "/api/tickets/1/status"
	assertStatus(t, requestAPI(router, http.MethodPatch, path, `{"status":"in_progress"}`, demo), http.StatusForbidden)

	for _, tt := range []struct {
		target string
		code   int
	}{
		{"invalid", http.StatusUnprocessableEntity},
		{"closed", http.StatusConflict},
		{"in_progress", http.StatusOK},
		{"in_progress", http.StatusOK},
		{"new", http.StatusConflict},
		{"closed", http.StatusOK},
		{"in_progress", http.StatusConflict},
	} {
		response := requestAPI(router, http.MethodPatch, path, `{"status":"`+tt.target+`"}`, agent)
		assertStatus(t, response, tt.code)
		if tt.code == http.StatusOK {
			status := decodeResponse[repository.TicketStatus](t, response)
			if status.ID != 1 || status.Status != tt.target {
				t.Fatalf("unexpected persisted status: %+v", status)
			}
		}
	}
}

func TestAPISummaryCountsOnlyOpenTickets(t *testing.T) {
	router, _ := integrationRouter(t)
	mainID, emptyID := addSummaryFixtures(t)
	demo := login(t, router, "demo")
	response := requestAPI(router, http.MethodGet, "/api/summary", "", demo)
	assertStatus(t, response, http.StatusOK)
	summary := decodeResponse[service.TicketSummary](t, response)
	rows := make(map[int64]service.TicketSummaryCategory)
	for _, row := range summary.Categories {
		rows[row.CategoryID] = row
	}
	main, ok := rows[mainID]
	if !ok || main.OpenCount != 3 || main.OverdueCount != 2 || main.OverdueShare == nil || *main.OverdueShare != 2.0/3 {
		t.Fatalf("summary fixture: got %+v, want 3 open, 2 overdue and share 2/3", main)
	}
	empty, ok := rows[emptyID]
	if !ok || empty.OpenCount != 0 || empty.OverdueCount != 0 || empty.OverdueShare != nil {
		t.Fatalf("empty summary row: %+v", empty)
	}
	page := requestAPI(router, http.MethodGet, "/summary", "", demo)
	assertStatus(t, page, http.StatusOK)
	if !strings.Contains(page.Body.String(), "66.7%") {
		t.Fatalf("percentage missing from the summary HTML: %s", page.Body)
	}
}

func addSummaryFixtures(t *testing.T) (int64, int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	config, err := pgx.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.Database = testSchema
	config.RuntimeParams["search_path"] = testSchema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	var mainID, emptyID int64
	if err := conn.QueryRow(ctx, "INSERT INTO categories (name, response_target_minutes) VALUES ('Summary test', 60) RETURNING id").Scan(&mainID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, "INSERT INTO categories (name, response_target_minutes) VALUES ('Empty test', 60) RETURNING id").Scan(&emptyID); err != nil {
		t.Fatal(err)
	}
	// The requests belong to user 3, so demo can only see them in the aggregate.
	_, err = conn.Exec(ctx, `
		WITH fixture AS (
			INSERT INTO tickets (requester_id, category_id, title, body, status, created_at)
			VALUES (3, $1, 'On time', 'Test', 'new', now() - interval '3 hours'),
			       (3, $1, 'Late', 'Test', 'in_progress', now() - interval '3 hours'),
			       (3, $1, 'Unanswered', 'Test', 'new', now() - interval '3 hours'),
			       (3, $1, 'Closed', 'Test', 'closed', now() - interval '3 hours')
			RETURNING id, title, created_at
		)
		INSERT INTO comments (ticket_id, author_id, body, created_at)
		SELECT id, 1, 'Reply', created_at + CASE title
			WHEN 'On time' THEN interval '60 minutes' ELSE interval '90 minutes' END
		FROM fixture
		WHERE title IN ('On time', 'Late')
	`, mainID)
	if err != nil {
		t.Fatal(err)
	}
	return mainID, emptyID
}

func TestDatasetResetGuard(t *testing.T) {
	_, db := integrationRouter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dataset, err := seed.New("small", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SeedDataset(ctx, dataset, false); !errors.Is(err, repository.ErrSeedDatabaseNotEmpty) {
		t.Fatalf("expected refusal to overwrite data, got %v", err)
	}
	counts, err := db.SeedCounts(ctx)
	if err != nil || counts != dataset.Counts {
		t.Fatalf("data changed after refusing reset: %+v %v", counts, err)
	}
}
