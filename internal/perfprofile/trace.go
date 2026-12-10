package perfprofile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const AppLogPrefix = "OKSP_PROFILE "
const PostgresLogPrefix = "PGPROFILE|"

type requestKey struct{}
type queryKey struct{}

type Event struct {
	Type      string  `json:"type"`
	RequestID string  `json:"request_id,omitempty"`
	PID       uint32  `json:"pid,omitempty"`
	SQLHash   string  `json:"sql_hash,omitempty"`
	Command   string  `json:"command,omitempty"`
	MS        float64 `json:"ms"`
	Failed    bool    `json:"failed,omitempty"`
}

type queryStart struct {
	at      time.Time
	sqlHash string
	command string
}

var output = log.New(os.Stdout, AppLogPrefix, 0)
var requestIDPattern = regexp.MustCompile(`^k6p-[a-zA-Z0-9_-]{1,120}$`)

func emit(event Event) {
	data, err := json.Marshal(event)
	if err == nil {
		output.Print(string(data))
	}
}

func sqlHash(sql string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(sql), " ")))
	return hex.EncodeToString(sum[:])
}

func WrapHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if !requestIDPattern.MatchString(id) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ctx := context.WithValue(r.Context(), requestKey{}, id)
		defer func() {
			emit(Event{Type: "http", RequestID: id, MS: milliseconds(time.Since(start))})
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type QueryTracer struct{}

func (QueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// Take the timestamp after hashing so the hash itself is not counted as waiting on pgx.
	sql := strings.TrimSpace(data.SQL)
	command, _, _ := strings.Cut(strings.ToUpper(sql), " ")
	start := queryStart{sqlHash: sqlHash(sql), command: command, at: time.Now()}
	return context.WithValue(ctx, queryKey{}, start)
}

func (QueryTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	finish := time.Now()
	start, ok := ctx.Value(queryKey{}).(queryStart)
	if !ok {
		return
	}
	id, _ := ctx.Value(requestKey{}).(string)
	emit(Event{
		Type: "sql", RequestID: id, PID: conn.PgConn().PID(), SQLHash: start.sqlHash,
		Command: start.command, MS: milliseconds(finish.Sub(start.at)), Failed: data.Err != nil,
	})
}

func milliseconds(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
