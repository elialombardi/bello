package api

import (
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

const (
	sessionCookie = "trello_session"
	sessionTTL    = 2 * time.Hour
	tokenIssuer   = "trello-workspace"
	tokenAudience = "trello-browser"
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)

func normalizeEmail(email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	if len(email) == 0 || len(email) > 254 {
		return "", false
	}
	address, err := mail.ParseAddress(email)
	return email, err == nil && address.Address == email
}

func (a *API) register(c fiber.Ctx) error {
	var input struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	email, validEmail := normalizeEmail(input.Email)
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !validEmail {
		return badRequest("invalid email")
	}
	if !usernamePattern.MatchString(username) {
		return badRequest("username must be 3 to 32 characters using letters, digits, underscores, or hyphens")
	}
	if len(input.Password) < 8 || len(input.Password) > 72 {
		return badRequest("password must be 8 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcryptCost)
	if err != nil {
		return err
	}
	user := store.User{Username: username, Email: email, PasswordHash: string(hash), Role: store.RoleUser}
	err = a.db.WithContext(c.Context()).Create(&user).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fiber.NewError(fiber.StatusConflict, "username or email already registered")
	}
	if err != nil {
		return err
	}
	if err := a.setSession(c, user.ID); err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(user)
}

func (a *API) login(c fiber.Ctx) error {
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	email, valid := normalizeEmail(input.Email)
	if !valid || len(input.Password) == 0 || len(input.Password) > 72 {
		return badRequest("valid email and password are required")
	}
	var user store.User
	err := a.db.WithContext(c.Context()).Where("email = ?", email).Take(&user).Error
	found := err == nil
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	hash := a.dummyHash
	if found {
		hash = []byte(user.PasswordHash)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) != nil || !found {
		return fiber.NewError(fiber.StatusUnauthorized, "invalid credentials")
	}
	if err := a.setSession(c, user.ID); err != nil {
		return err
	}
	return c.JSON(user)
}

func (a *API) logout(c fiber.Ctx) error {
	a.writeCookie(c, "", -1, time.Unix(0, 0))
	return c.SendStatus(fiber.StatusNoContent)
}

func (a *API) me(c fiber.Ctx) error {
	var user store.User
	if err := a.db.WithContext(c.Context()).Take(&user, "id = ?", principal(c)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.ErrUnauthorized
		}
		return err
	}
	return c.JSON(user)
}

func (a *API) setSession(c fiber.Ctx, id uuid.UUID) error {
	now := time.Now()
	expires := now.Add(sessionTTL)
	claims := jwt.RegisteredClaims{
		Issuer:    tokenIssuer,
		Subject:   id.String(),
		Audience:  jwt.ClaimStrings{tokenAudience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(expires),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(a.secret)
	if err != nil {
		return err
	}
	a.writeCookie(c, token, int(sessionTTL.Seconds()), expires)
	return nil
}

func (a *API) writeCookie(c fiber.Ctx, value string, maxAge int, expires time.Time) {
	c.Cookie(&fiber.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Expires:  expires,
		HTTPOnly: true,
		Secure:   a.secure,
		SameSite: "Lax",
	})
}

type session struct {
	userID    uuid.UUID
	expiresAt time.Time
}

func (a *API) authenticate(encoded string) (session, error) {
	if encoded == "" {
		return session{}, fiber.ErrUnauthorized
	}
	var claims jwt.RegisteredClaims
	token, err := jwt.ParseWithClaims(encoded, &claims, func(*jwt.Token) (any, error) {
		return a.secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(tokenIssuer),
		jwt.WithAudience(tokenAudience), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid {
		return session{}, fiber.ErrUnauthorized
	}
	id, err := uuid.Parse(claims.Subject)
	if err != nil || id == uuid.Nil {
		return session{}, fiber.ErrUnauthorized
	}
	return session{userID: id, expiresAt: claims.ExpiresAt.Time}, nil
}

func (a *API) requireAuth(c fiber.Ctx) error {
	userSession, err := a.authenticate(c.Cookies(sessionCookie))
	if err != nil {
		return err
	}
	c.Locals(principalKey{}, userSession.userID)
	return c.Next()
}
