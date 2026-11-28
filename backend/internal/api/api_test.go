package api

import (
	"errors"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func TestAuthenticate(t *testing.T) {
	a := &API{secret: []byte("test-secret-with-at-least-32-bytes")}
	id := uuid.New()
	for _, tc := range []struct {
		name     string
		method   jwt.SigningMethod
		audience string
		expires  *jwt.NumericDate
		valid    bool
	}{
		{"valid", jwt.SigningMethodHS256, tokenAudience, jwt.NewNumericDate(time.Now().Add(time.Hour)), true},
		{"expired", jwt.SigningMethodHS256, tokenAudience, jwt.NewNumericDate(time.Now().Add(-time.Minute)), false},
		{"missing expiration", jwt.SigningMethodHS256, tokenAudience, nil, false},
		{"wrong audience", jwt.SigningMethodHS256, "another-app", jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
		{"wrong algorithm", jwt.SigningMethodHS384, tokenAudience, jwt.NewNumericDate(time.Now().Add(time.Hour)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := jwt.NewWithClaims(tc.method, jwt.RegisteredClaims{
				Issuer: tokenIssuer, Subject: id.String(),
				Audience: jwt.ClaimStrings{tc.audience}, ExpiresAt: tc.expires,
			}).SignedString(a.secret)
			if err != nil {
				t.Fatal(err)
			}

			got, err := a.authenticate(token)
			if tc.valid {
				if err != nil || got.userID != id || !got.expiresAt.Equal(tc.expires.Time) {
					t.Fatalf("authenticate returned %+v, %v", got, err)
				}
			} else if !errors.Is(err, fiber.ErrUnauthorized) || got.userID != uuid.Nil {
				t.Fatalf("invalid token returned %+v, %v", got, err)
			}
		})
	}
}

func TestChatRateLimiterAllowsBriefBursts(t *testing.T) {
	var limiter chatRateLimiter
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	for i := range 4 {
		if !limiter.allow(now) {
			t.Fatalf("message %d within the burst was rejected", i+1)
		}
	}
	if limiter.allow(now) || limiter.allow(now.Add(150*time.Millisecond)) {
		t.Fatal("the burst limit can be exceeded without recovery time")
	}
	if !limiter.allow(now.Add(200 * time.Millisecond)) {
		t.Fatal("a message should be accepted after the limiter recovers")
	}
}
