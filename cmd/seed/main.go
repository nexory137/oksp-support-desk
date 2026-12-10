package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"time"

	"support-desk/internal/repository"
	"support-desk/internal/seed"
)

var prefixPattern = regexp.MustCompile(`^[a-z]+_[a-z]+$`)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("usage: seed small|work|counts")
	}
	mode := os.Args[1]
	if mode != "small" && mode != "work" && mode != "counts" {
		return errors.New("usage: seed small|work|counts")
	}
	prefix := os.Getenv("APP_PREFIX")
	if len(prefix) > 63 || !prefixPattern.MatchString(prefix) {
		return errors.New("APP_PREFIX must be a Latin first and last name, e.g. ivan_ivanov")
	}

	reset := os.Getenv("RESET")
	if reset != "" && reset != "0" && reset != "1" {
		return errors.New("RESET must be 0 or 1")
	}
	var dataset seed.Dataset
	if mode != "counts" {
		asOf, err := time.Parse(time.RFC3339, os.Getenv("SEED_AT"))
		if err != nil {
			return errors.New("set SEED_AT in .env to a fixed RFC3339 timestamp, e.g. 2026-12-10T12:00:00Z")
		}
		dataset, err = seed.New(mode, asOf)
		if err != nil {
			return err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db, err := repository.OpenPostgres(ctx, prefix)
	if err != nil {
		return err
	}
	defer db.Close()

	var counts seed.Counts
	if mode == "counts" {
		counts, err = db.SeedCounts(ctx)
	} else {
		counts, err = db.SeedDataset(ctx, dataset, reset == "1")
	}
	if err != nil {
		return fmt.Errorf("%s in database and schema %s: %w", mode, prefix, err)
	}
	fmt.Printf("database/schema\t%s\n", prefix)
	if mode != "counts" {
		fmt.Printf("dataset\t%s\nseed_at\t%s\n", mode, dataset.AsOf.Format(time.RFC3339))
	}
	fmt.Printf("table\trows\nusers\t%d\ncategories\t%d\ntickets\t%d\ncomments\t%d\n",
		counts.Users, counts.Categories, counts.Tickets, counts.Comments)
	return nil
}
