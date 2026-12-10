package main

import (
	"encoding/csv"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"support-desk/internal/perfprofile"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: profile-summary <directory with k6.ndjson, app.log and postgres.log>")
	}
	dir := os.Args[1]
	var inputs []*os.File
	for _, name := range []string{"k6.ndjson", "app.log", "postgres.log"} {
		file, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		defer file.Close()
		inputs = append(inputs, file)
	}
	samples, err := perfprofile.Join(inputs[0], inputs[1], inputs[2])
	if err != nil {
		return err
	}
	if err := writeSamples(filepath.Join(dir, "requests.csv"), samples); err != nil {
		return err
	}
	return writeSummary(filepath.Join(dir, "operations.csv"), samples)
}

func ms(value float64) string { return strconv.FormatFloat(value, 'f', 3, 64) }

func withCSV(path string, write func(*csv.Writer) error) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	out := csv.NewWriter(file)
	if err := write(out); err != nil {
		return err
	}
	out.Flush()
	return out.Error()
}

func writeSamples(path string, samples []perfprofile.Sample) error {
	return withCSV(path, func(out *csv.Writer) error {
		if err := out.Write([]string{"request_id", "operation", "k6_ms", "gin_ms", "go_ms", "pgx_ms", "postgres_ms", "sql_queries", "tx_commands"}); err != nil {
			return err
		}
		for _, s := range samples {
			if err := out.Write([]string{s.RequestID, s.Operation, ms(s.HTTPMS), ms(s.GinMS), ms(s.GoMS),
				ms(s.PGXMS), ms(s.PGMS), strconv.Itoa(s.SQLCount), strconv.Itoa(s.TxCount)}); err != nil {
				return err
			}
		}
		return nil
	})
}

func median(values []float64) float64 {
	sort.Float64s(values)
	middle := len(values) / 2
	if len(values)%2 == 1 {
		return values[middle]
	}
	return (values[middle-1] + values[middle]) / 2
}

func writeSummary(path string, samples []perfprofile.Sample) error {
	type series struct {
		http, gin, goSide, pgx, postgres, queries, tx []float64
	}
	operations := map[string]*series{}
	for _, s := range samples {
		v := operations[s.Operation]
		if v == nil {
			v = new(series)
			operations[s.Operation] = v
		}
		v.http = append(v.http, s.HTTPMS)
		v.gin = append(v.gin, s.GinMS)
		v.goSide = append(v.goSide, s.GoMS)
		v.pgx = append(v.pgx, s.PGXMS)
		v.postgres = append(v.postgres, s.PGMS)
		v.queries = append(v.queries, float64(s.SQLCount))
		v.tx = append(v.tx, float64(s.TxCount))
	}
	var names []string
	for name := range operations {
		names = append(names, name)
	}
	sort.Strings(names)

	return withCSV(path, func(out *csv.Writer) error {
		header := []string{"operation", "samples", "k6_p50_ms", "gin_p50_ms", "go_p50_ms", "pgx_p50_ms", "postgres_p50_ms", "sql_queries_p50", "tx_commands_p50"}
		fmt.Println(strings.Join(header, "\t"))
		if err := out.Write(header); err != nil {
			return err
		}
		for _, name := range names {
			v := operations[name]
			row := []string{name, strconv.Itoa(len(v.http)), ms(median(v.http)), ms(median(v.gin)),
				ms(median(v.goSide)), ms(median(v.pgx)), ms(median(v.postgres)), ms(median(v.queries)), ms(median(v.tx))}
			fmt.Println(strings.Join(row, "\t"))
			if err := out.Write(row); err != nil {
				return err
			}
		}
		return nil
	})
}
