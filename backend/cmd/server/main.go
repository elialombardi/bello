package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/static"
	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"trello.local/backend/internal/api"
	"trello.local/backend/internal/commentimages"
	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

const (
	port      = "3000"
	readyPath = "/api/readyz"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "healthcheck":
		err = checkHealth()
	case len(os.Args) == 3 && os.Args[1] == "promote-admin":
		err = promoteAdmin(os.Args[2])
	case len(os.Args) == 1:
		err = run()
	default:
		err = errors.New("usage: server [healthcheck | promote-admin <username>]")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func openConfiguredPostgres() (*gorm.DB, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load .env: %w", err)
	}
	return openPostgres()
}

func promoteAdmin(username string) error {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		return errors.New("username is required")
	}
	db, err := openConfiguredPostgres()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := db.WithContext(ctx).Model(&store.User{}).Where("username = ?", username).
		Update("role", store.RoleAdministrator)
	if result.Error != nil {
		return fmt.Errorf("promote administrator (start the updated backend first to migrate the database): %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return errors.New("account not found; register it first")
	}
	fmt.Println("Account is now an administrator.")
	return nil
}

func run() error {
	db, err := openConfiguredPostgres()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()

	cache := redis.NewClient(&redis.Options{
		Addr:                  net.JoinHostPort(envOr("REDIS_HOST", "localhost"), envOr("REDIS_PORT", "6379")),
		Password:              os.Getenv("REDIS_PASSWORD"),
		ContextTimeoutEnabled: true,
	})
	defer cache.Close()

	origin := envOr("PUBLIC_ORIGIN", "http://localhost:8080")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	routes, err := api.New(db, cache, os.Getenv("JWT_SECRET"), origin)
	if err != nil {
		return err
	}
	mailer, err := notify.NewMailer(notify.SMTPConfig{
		Host: os.Getenv("SMTP_HOST"), Port: envOr("SMTP_PORT", "1025"), User: os.Getenv("SMTP_USER"),
		Password: os.Getenv("SMTP_PASSWORD"), From: os.Getenv("SMTP_FROM"),
	})
	if err != nil {
		return err
	}
	bot, err := notify.NewTelegramClient(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if err != nil {
		return err
	}
	notices := notify.New(db, cache, origin, mailer, bot)
	routes.SetNotifications(notices)
	var images commentimages.Storage
	if name := os.Getenv("S3_BUCKET"); name != "" {
		load, cancel := context.WithTimeout(ctx, 5*time.Second)
		images, err = commentimages.Open(load, name, os.Getenv("S3_ENDPOINT"))
		cancel()
	} else {
		images, err = commentimages.OpenFilesystem(envOr("COMMENT_IMAGES_DIR", "data/comment-images"))
	}
	if err != nil {
		return fmt.Errorf("configure comment image storage: %w", err)
	}
	routes.SetCommentImages(images)

	check := func(ctx context.Context) error {
		if err := pool.PingContext(ctx); err != nil {
			return fmt.Errorf("PostgreSQL ping: %w", err)
		}
		if err := cache.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("Redis ping: %w", err)
		}
		return nil
	}
	startupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = check(startupCtx)
	cancel()
	if err != nil {
		return err
	}
	migrateCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = store.Migrate(db.WithContext(migrateCtx))
	cancel()
	if err != nil {
		return fmt.Errorf("migrate PostgreSQL schema: %w", err)
	}
	imageWorker, cancelImages := context.WithCancel(ctx)
	imagesDone := make(chan struct{})
	go func() {
		defer close(imagesDone)
		commentimages.Cleanup(imageWorker, db, images)
	}()
	defer func() { cancelImages(); <-imagesDone }()
	if err := routes.StartChat(ctx); err != nil {
		return fmt.Errorf("subscribe to Redis chat: %w", err)
	}
	defer routes.CloseChat()
	notices.Start(ctx)
	defer func() {
		notices.Stop()
		notices.Wait()
	}()

	app := newApp(check)
	routes.Register(app)
	if dir := os.Getenv("FRONTEND_DIR"); dir != "" {
		if err := registerFrontend(app, dir); err != nil {
			return err
		}
	}
	app.Hooks().OnPreShutdown(func() error {
		notices.Stop()
		return nil
	})
	app.Hooks().OnPostShutdown(func(error) error {
		notices.Wait()
		return nil
	})
	listener, err := net.Listen("tcp", net.JoinHostPort(os.Getenv("HTTP_HOST"), envOr("HTTP_PORT", port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	return app.Listener(listener, fiber.ListenConfig{
		DisableStartupMessage: true,
		GracefulContext:       ctx,
		ShutdownTimeout:       5 * time.Second,
	})
}

func newApp(check func(context.Context) error) *fiber.App {
	app := fiber.New(fiber.Config{
		BodyLimit:    commentimages.BodyLimit,
		JSONDecoder:  api.DecodeJSON,
		ErrorHandler: api.ErrorHandler,
	})
	app.Use(recover.New())
	app.Get("/api/healthz", func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})
	app.Get(readyPath, func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.RequestCtx(), 2*time.Second)
		defer cancel()
		if err := check(ctx); err != nil {
			return c.SendStatus(fiber.StatusServiceUnavailable)
		}
		return c.SendStatus(fiber.StatusOK)
	})
	return app
}

func registerFrontend(app *fiber.App, dir string) error {
	index := filepath.Join(dir, "index.html")
	info, err := os.Stat(index)
	if err != nil {
		return fmt.Errorf("load frontend index: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("frontend index %q is not a regular file", index)
	}

	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/*", func(c fiber.Ctx) error {
		segment, _, _ := strings.Cut(strings.TrimPrefix(c.Path(), "/"), "/")
		switch strings.ToLower(segment) {
		case "api", "ws":
			return fiber.ErrNotFound
		}
		return c.Next()
	}, static.New(dir), func(c fiber.Ctx) error {
		if c.Path() == "/assets" || strings.HasPrefix(c.Path(), "/assets/") || path.Ext(c.Path()) != "" {
			return fiber.ErrNotFound
		}
		return c.SendFile(index)
	})
	return nil
}

func openPostgres() (*gorm.DB, error) {
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(envOr("POSTGRES_USER", "trello"), os.Getenv("POSTGRES_PASSWORD")),
		Host:     net.JoinHostPort(envOr("POSTGRES_HOST", "localhost"), envOr("POSTGRES_PORT", "5432")),
		Path:     "/" + envOr("POSTGRES_DB", "trello"),
		RawQuery: url.Values{"sslmode": {envOr("POSTGRES_SSLMODE", "disable")}}.Encode(),
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{
		DisableAutomaticPing: true,
		TranslateError:       true,
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("initialize PostgreSQL driver: %w", err)
	}
	return db, nil
}

func checkHealth() error {
	client := http.Client{Timeout: 3 * time.Second}
	res, err := client.Get("http://127.0.0.1:" + envOr("HTTP_PORT", port) + readyPath)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("readiness returned %s", res.Status)
	}
	return nil
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
