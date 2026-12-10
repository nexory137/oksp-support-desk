package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"golang.org/x/crypto/bcrypt"

	"support-desk/internal/repository"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	prefix := os.Getenv("APP_PREFIX")
	if prefix == "" {
		return errors.New("APP_PREFIX is required")
	}
	password := os.Getenv("DEMO_PASSWORD")
	if password == "" {
		password = "demo"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash demo password: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := repository.OpenPostgres(ctx, prefix)
	if err != nil {
		return err
	}
	defer db.Close()

	created, err := db.SeedDemoUser(ctx, string(hash))
	if err != nil {
		return fmt.Errorf("seed demo user in %s: %w", prefix, err)
	}
	if created {
		log.Printf("created demo user in %s", prefix)
	} else {
		log.Printf("demo user already exists in %s", prefix)
	}
	return nil
}
