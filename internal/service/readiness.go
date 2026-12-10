package service

import (
	"context"
	"time"

	"support-desk/internal/repository"
)

type Readiness struct {
	db *repository.Postgres
}

func NewReadiness(db *repository.Postgres) *Readiness {
	return &Readiness{db: db}
}

func (s *Readiness) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.db.CheckSchema(ctx)
}
