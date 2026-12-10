package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"time"

	"support-desk/internal/perfprofile"
	"support-desk/internal/repository"
	"support-desk/internal/service"
	"support-desk/internal/transport"
)

var prefixPattern = regexp.MustCompile(`^[a-z]+_[a-z]+$`)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	prefix := os.Getenv("APP_PREFIX")
	if len(prefix) > 63 || !prefixPattern.MatchString(prefix) {
		return fmt.Errorf("APP_PREFIX must be a Latin first and last name, e.g. ivan_ivanov")
	}

	db, err := openDatabase(prefix)
	if err != nil {
		return err
	}
	defer db.Close()

	readiness := service.NewReadiness(db)
	auth, err := service.NewAuth(db, os.Getenv("JWT_SECRET"))
	if err != nil {
		return err
	}
	router, err := transport.NewRouter(readiness, auth, service.NewTickets(db), os.Getenv("COOKIE_SECURE") != "false")
	if err != nil {
		return fmt.Errorf("load HTTP templates: %w", err)
	}
	var handler http.Handler = router
	if os.Getenv("PROFILE_SQL") == "1" {
		handler = perfprofile.WrapHTTP(handler)
	}
	stopDiagnostics, err := startDiagnostics()
	if err != nil {
		return err
	}
	defer stopDiagnostics()
	server := &http.Server{
		Addr:              ":8080",
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("support desk listening on %s using schema %s", server.Addr, prefix)
	return server.ListenAndServe()
}

func openDatabase(prefix string) (*repository.Postgres, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	db, err := repository.OpenPostgres(ctx, prefix)
	if err != nil {
		return nil, err
	}
	if err := db.CheckSchema(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("check PostgreSQL schema %s: %w", prefix, err)
	}
	return db, nil
}
