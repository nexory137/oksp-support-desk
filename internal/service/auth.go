package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"support-desk/internal/repository"
)

const LoginTTL = time.Hour

var ErrInvalidCredentials = errors.New("invalid login or password")

type Auth struct {
	db        *repository.Postgres
	secret    []byte
	dummyHash []byte
}

func NewAuth(db *repository.Postgres, secret string) (*Auth, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 bytes")
	}
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("unused password"), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("create fallback bcrypt hash: %w", err)
	}
	return &Auth{db: db, secret: []byte(secret), dummyHash: dummyHash}, nil
}

func (a *Auth) Login(ctx context.Context, login, password string) (string, error) {
	if login == "" || password == "" || len(password) > 72 {
		return "", ErrInvalidCredentials
	}

	user, err := a.db.FindLoginUser(ctx, login)
	if errors.Is(err, repository.ErrUserNotFound) {
		_ = bcrypt.CompareHashAndPassword(a.dummyHash, []byte(password))
		return "", ErrInvalidCredentials
	}
	if err != nil {
		return "", fmt.Errorf("find login user: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return "", ErrInvalidCredentials
	}

	now := time.Now()
	claims := jwt.RegisteredClaims{
		Issuer:    "support-desk",
		Subject:   strconv.FormatInt(user.ID, 10),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(LoginTTL)),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.secret)
}

func (a *Auth) UserIDFromToken(raw string) (int64, error) {
	claims := new(jwt.RegisteredClaims)
	_, err := jwt.ParseWithClaims(raw, claims, func(_ *jwt.Token) (any, error) {
		return a.secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("support-desk"), jwt.WithExpirationRequired())
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("invalid user ID in token")
	}
	return id, nil
}
