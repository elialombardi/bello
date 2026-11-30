package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"trello.local/backend/internal/commentimages"
	"trello.local/backend/internal/notify"
)

const bcryptCost = 12

type API struct {
	db            *gorm.DB
	redis         *redis.Client
	secret        []byte
	origin        string
	secure        bool
	dummyHash     []byte
	chat          *chatHub
	notifications *notify.Service
	commentImages commentimages.Storage
}

type principalKey struct{}

func New(db *gorm.DB, cache *redis.Client, secret, origin string) (*API, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 bytes")
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || origin != u.Scheme+"://"+u.Host {
		return nil, errors.New("PUBLIC_ORIGIN must be an HTTP(S) origin without a path")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("placeholder-for-unknown-users"), bcryptCost)
	if err != nil {
		return nil, err
	}
	return &API{db: db, redis: cache, secret: []byte(secret), origin: origin, secure: u.Scheme == "https", dummyHash: hash}, nil
}

func (a *API) Register(app *fiber.App) {
	api := app.Group("/api", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		switch c.Method() {
		case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
		default:
			if c.Get(fiber.HeaderOrigin) != a.origin {
				return fiber.NewError(fiber.StatusForbidden, "untrusted origin")
			}
		}
		timeout := 5 * time.Second
		if c.Method() == fiber.MethodPost && (strings.EqualFold(c.Path(), "/api/import/trello") ||
			strings.EqualFold(c.Path(), "/api/import/trello/preview")) {
			timeout = 30 * time.Second
			if len(c.BodyRaw()) > 12*1024*1024 {
				return fiber.ErrRequestEntityTooLarge
			}
		} else if c.Method() == fiber.MethodPost && strings.HasSuffix(c.Path(), "/comments") {
			timeout = 30 * time.Second
		} else if len(c.BodyRaw()) > 256*1024 {
			return fiber.ErrRequestEntityTooLarge
		}
		ctx, cancel := context.WithTimeout(c.RequestCtx(), timeout)
		defer cancel()
		c.SetContext(ctx)
		return c.Next()
	})

	api.Post("/auth/register", a.register)
	api.Post("/auth/login", a.login)
	api.Post("/auth/logout", a.logout)
	api.Get("/auth/me", a.requireAuth, a.me)
	api.Post("/import/trello/preview", a.requireAuth, a.previewTrello)
	api.Post("/import/trello", a.requireAuth, a.importTrello)

	api.Get("/admin/users/:username", a.requireAuth, a.findRoleAccount)
	api.Patch("/admin/users/:username", a.requireAuth, a.setAccountRole)

	api.Get("/notifications", a.requireAuth, a.listNotifications)
	api.Patch("/notifications/:notificationId", a.requireAuth, a.setNotificationSeen)

	settings := api.Group("/settings", a.requireAuth)
	settings.Get("/notifications", a.getNotificationSettings)
	settings.Patch("/notifications", a.patchNotificationSettings)
	settings.Post("/telegram/link", a.createTelegramLink)
	settings.Delete("/telegram/link", a.unlinkTelegram)
	settings.Post("/telegram/test", a.testTelegram)

	boards := api.Group("/boards", a.requireAuth)
	boards.Get("/", a.listBoards)
	boards.Post("/", a.createBoard)
	boards.Get("/:boardId", a.getBoard)
	boards.Patch("/:boardId", a.updateBoard)
	boards.Delete("/:boardId", a.deleteBoard)
	boards.Get("/:boardId/members", a.listMembers)
	boards.Get("/:boardId/invite-candidates", a.inviteCandidates)
	boards.Post("/:boardId/members", a.inviteMember)
	boards.Get("/:boardId/lists", a.listLists)
	boards.Post("/:boardId/lists", a.createList)
	boards.Get("/:boardId/lists/:listId", a.getList)
	boards.Patch("/:boardId/lists/:listId", a.updateList)
	boards.Delete("/:boardId/lists/:listId", a.deleteList)
	boards.Get("/:boardId/lists/:listId/cards", a.listCards)
	boards.Post("/:boardId/lists/:listId/cards", a.createCard)
	boards.Get("/:boardId/lists/:listId/cards/:cardId", a.getCard)
	boards.Patch("/:boardId/lists/:listId/cards/:cardId", a.updateCard)
	boards.Delete("/:boardId/lists/:listId/cards/:cardId", a.deleteCard)
	boards.Get("/:boardId/chat/messages", a.chatHistory)
	boards.Get("/:boardId/cards/:cardId/comments", a.listComments)
	boards.Post("/:boardId/cards/:cardId/comments", a.createComment)
	boards.Patch("/:boardId/cards/:cardId/comments/:commentId", a.editComment)
	boards.Get("/:boardId/cards/:cardId/comments/:commentId/images/:imageId", a.getCommentImage)
	a.registerChatSocket(app)
}

func DecodeJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func ErrorHandler(c fiber.Ctx, err error) error {
	var httpErr *fiber.Error
	switch {
	case errors.As(err, &httpErr):
		return c.Status(httpErr.Code).JSON(fiber.Map{"error": httpErr.Message})
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
	default:
		log.Printf("request failed: %s %q (%T)", c.Method(), c.Path(), err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "internal server error"})
	}
}

func bind(c fiber.Ctx, dst any) error {
	mediaType, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	if err != nil || mediaType != "application/json" {
		return fiber.NewError(fiber.StatusUnsupportedMediaType, "expected application/json")
	}
	body := bytes.TrimSpace(c.Body())
	if len(body) == 0 || body[0] != '{' {
		return badRequest("expected a JSON object")
	}
	if err := c.Bind().Body(dst); err != nil {
		return badRequest("invalid JSON body")
	}
	return nil
}

func principal(c fiber.Ctx) uuid.UUID {
	return fiber.Locals[uuid.UUID](c, principalKey{})
}

func pathID(c fiber.Ctx, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(name))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, badRequest(name + " must be a valid UUID")
	}
	return id, nil
}

func badRequest(message string) error {
	return fiber.NewError(fiber.StatusBadRequest, message)
}

type optional[T any] struct {
	present bool
	value   *T
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.present = true
	return json.Unmarshal(data, &o.value)
}
