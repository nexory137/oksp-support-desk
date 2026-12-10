package perfprofile

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

type Sample struct {
	RequestID string
	Operation string
	HTTPMS    float64
	GinMS     float64
	GoMS      float64
	PGXMS     float64
	PGMS      float64
	SQLCount  int
	TxCount   int
}

type serverSQL struct {
	hash string
	ms   float64
}

func scan(r io.Reader, fn func(string) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 4<<20)
	for s.Scan() {
		if err := fn(s.Text()); err != nil {
			return err
		}
	}
	return s.Err()
}

func readApp(r io.Reader) (map[string]Event, map[uint32][]Event, error) {
	httpEvents := map[string]Event{}
	sqlEvents := map[uint32][]Event{}
	err := scan(r, func(line string) error {
		line, ok := strings.CutPrefix(strings.TrimSpace(line), AppLogPrefix)
		if !ok {
			return nil
		}
		var event Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return fmt.Errorf("decode app event: %w", err)
		}
		switch event.Type {
		case "http":
			if _, duplicate := httpEvents[event.RequestID]; duplicate {
				return fmt.Errorf("duplicate HTTP event %s", event.RequestID)
			}
			httpEvents[event.RequestID] = event
		case "sql":
			sqlEvents[event.PID] = append(sqlEvents[event.PID], event)
		}
		return nil
	})
	return httpEvents, sqlEvents, err
}

var logDuration = regexp.MustCompile(`duration: ([0-9.]+) ms\s+(statement|parse [^:]+|bind [^:]+|execute [^:]+):\s*(.*)`)

func readPostgres(r io.Reader) (map[uint32][]serverSQL, error) {
	events := map[uint32][]serverSQL{}
	prepareMS := map[uint32]float64{}
	var sql strings.Builder
	var pid uint32
	var phase string
	var duration float64

	flush := func() {
		switch {
		case strings.HasPrefix(phase, "parse "), strings.HasPrefix(phase, "bind "):
			prepareMS[pid] += duration
		case phase == "statement", strings.HasPrefix(phase, "execute "):
			events[pid] = append(events[pid], serverSQL{hash: sqlHash(sql.String()), ms: prepareMS[pid] + duration})
			delete(prepareMS, pid)
		}
		phase = ""
		sql.Reset()
	}

	err := scan(r, func(line string) error {
		message, newEntry := strings.CutPrefix(strings.TrimSpace(line), PostgresLogPrefix)
		if !newEntry {
			if phase != "" {
				sql.WriteByte(' ')
				sql.WriteString(strings.TrimSpace(line))
			}
			return nil
		}
		flush()

		parts := strings.SplitN(message, "|", 3)
		if len(parts) != 3 {
			return fmt.Errorf("malformed PostgreSQL profile entry")
		}
		match := logDuration.FindStringSubmatch(parts[2])
		if match == nil {
			return nil
		}
		pidNumber, err := strconv.ParseUint(parts[0], 10, 32)
		if err != nil {
			return err
		}
		duration, err = strconv.ParseFloat(match[1], 64)
		if err != nil {
			return err
		}
		pid, phase = uint32(pidNumber), match[2]
		sql.WriteString(match[3])
		return nil
	})
	flush()
	return events, err
}

type sqlTotal struct {
	pgxMS, pgMS       float64
	sqlCount, txCount int
}

func matchSQL(client map[uint32][]Event, server map[uint32][]serverSQL) (map[string]sqlTotal, error) {
	totals := map[string]sqlTotal{}
	for pid, sql := range client {
		pg := server[pid]
		if len(sql) != len(pg) {
			return nil, fmt.Errorf("PID %d: %d pgx calls, %d PostgreSQL statements; check the captured logs", pid, len(sql), len(pg))
		}
		for i, event := range sql {
			if event.SQLHash != pg[i].hash {
				return nil, fmt.Errorf("PID %d, SQL command %d: pgx and PostgreSQL statements differ", pid, i+1)
			}
			if event.RequestID == "" {
				continue
			}
			if event.Failed {
				return nil, fmt.Errorf("request %s: SQL execution failed", event.RequestID)
			}
			total := totals[event.RequestID]
			total.pgxMS += event.MS
			total.pgMS += pg[i].ms
			switch event.Command {
			case "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE":
				total.txCount++
			default:
				total.sqlCount++
			}
			totals[event.RequestID] = total
		}
	}
	return totals, nil
}

func Join(k6, app, postgres io.Reader) ([]Sample, error) {
	requests, queries, err := readApp(app)
	if err != nil {
		return nil, err
	}
	server, err := readPostgres(postgres)
	if err != nil {
		return nil, err
	}
	totals, err := matchSQL(queries, server)
	if err != nil {
		return nil, err
	}

	var samples []Sample
	seen := map[string]bool{}
	err = scan(k6, func(line string) error {
		var point struct {
			Type   string `json:"type"`
			Metric string `json:"metric"`
			Data   struct {
				Value float64           `json:"value"`
				Tags  map[string]string `json:"tags"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &point); err != nil {
			return err
		}
		if point.Type != "Point" || point.Metric != "profile_http_ms" {
			return nil
		}
		id := point.Data.Tags["request_id"]
		op := point.Data.Tags["operation"]
		if id == "" || op == "" || seen[id] {
			return fmt.Errorf("invalid or duplicate k6 measurement for request %q", id)
		}
		seen[id] = true
		request, ok := requests[id]
		if !ok {
			return fmt.Errorf("missing Gin timing for request %s", id)
		}
		total, ok := totals[id]
		if !ok {
			return fmt.Errorf("missing SQL timing for request %s", id)
		}
		samples = append(samples, Sample{
			RequestID: id, Operation: op, HTTPMS: point.Data.Value, GinMS: request.MS,
			GoMS: request.MS - total.pgxMS, PGXMS: total.pgxMS, PGMS: total.pgMS,
			SQLCount: total.sqlCount, TxCount: total.txCount,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("no k6 profile measurements found")
	}
	return samples, nil
}
