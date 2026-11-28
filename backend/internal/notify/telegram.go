package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoapi"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

var (
	ErrTelegramUnavailable = errors.New("Telegram bot is not available")
	ErrTelegramLinked      = errors.New("unlink your current Telegram chat before linking a new one")
	botUsername            = regexp.MustCompile(`^[a-zA-Z0-9_]{5,64}$`)
)

type telegramBot struct {
	bot      *telego.Bot
	db       *gorm.DB
	redis    *redis.Client
	identity atomic.Pointer[telego.BotFullInfo]
}

func NewTelegramClient(token string, options ...telego.BotOption) (*telego.Bot, error) {
	if token == "" {
		return nil, nil
	}
	base := []telego.BotOption{telego.WithHTTPClient(&http.Client{Timeout: 18 * time.Second}), telego.WithDiscardLogger()}
	bot, err := telego.NewBot(token, append(base, options...)...)
	if err != nil {
		return nil, errors.New("invalid Telegram bot configuration")
	}
	return bot, nil
}

var storeCooldown = redis.NewScript(`
	if redis.call('PTTL', KEYS[1]) < tonumber(ARGV[1]) then
		redis.call('PSETEX', KEYS[1], ARGV[1], '1')
	end
	return 1
`)

func (b *telegramBot) send(ctx context.Context, chatID int64, text string) outcome {
	identity := b.identity.Load()
	if identity == nil {
		return outcome{message: "Telegram bot not ready", deferred: true, retryAfter: 10 * time.Second}
	}
	key := fmt.Sprintf("trello:notifications:telegram:%d:cooldown", identity.ID)
	delay, err := b.redis.PTTL(ctx, key).Result()
	if err != nil {
		return outcome{message: "could not check Telegram cooldown", deferred: true, retryAfter: 2 * time.Second}
	}
	if delay > 0 {
		return outcome{message: "Telegram rate limit", deferred: true, retryAfter: delay}
	}
	_, err = b.bot.SendMessage(ctx, &telego.SendMessageParams{ChatID: telego.ChatID{ID: chatID}, Text: text})
	result := telegramOutcome(err)
	if result.message == "Telegram rate limit" {
		delay = max(result.retryAfter, 2*time.Second)
		cooldownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		_ = storeCooldown.Run(cooldownCtx, b.redis, []string{key}, delay.Milliseconds()).Err()
		cancel()
	}
	return result
}

func telegramOutcome(err error) outcome {
	if err == nil {
		return outcome{}
	}
	var apiErr *telegoapi.Error
	if errors.As(err, &apiErr) {
		if apiErr.ErrorCode == http.StatusTooManyRequests {
			result := outcome{message: "Telegram rate limit"}
			if apiErr.Parameters != nil && apiErr.Parameters.RetryAfter > 0 {
				result.retryAfter = time.Duration(min(int64(apiErr.Parameters.RetryAfter), math.MaxInt64/int64(time.Second))) * time.Second
			}
			return result
		}
		return outcome{message: fmt.Sprintf("Telegram response %d", apiErr.ErrorCode),
			permanent: apiErr.ErrorCode >= 400 && apiErr.ErrorCode < 500}
	}
	return outcome{message: "Telegram request failed"}
}

func (s *Service) TelegramUsername() string {
	if s.bot != nil {
		if identity := s.bot.identity.Load(); identity != nil {
			return identity.Username
		}
	}
	return ""
}

func (s *Service) CreateTelegramLink(ctx context.Context, userID uuid.UUID) (string, error) {
	username := s.TelegramUsername()
	if username == "" {
		return "", ErrTelegramUnavailable
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	row := s.db.WithContext(ctx).Model(&store.User{}).Where("id = ? AND telegram_chat_id IS NULL", userID).
		Updates(map[string]any{"telegram_link_hash": linkHash(token), "telegram_link_expires": afterSeconds(600)})
	if row.Error != nil {
		return "", row.Error
	}
	if row.RowsAffected == 0 {
		return "", ErrTelegramLinked
	}
	return "https://t.me/" + username + "?start=" + token, nil
}

func linkHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func (b *telegramBot) poll(ctx context.Context) {
	for ctx.Err() == nil && b.identity.Load() == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		identity, err := b.bot.GetMe(probe)
		cancel()
		if err == nil && identity != nil && identity.ID > 0 && botUsername.MatchString(identity.Username) {
			b.identity.Store(identity)
			break
		}
		if ctx.Err() == nil {
			log.Print("Telegram bot identity unavailable; will retry")
		}
		if !sleep(ctx, 10*time.Second) {
			return
		}
	}
	identity := b.identity.Load()
	if identity == nil {
		return
	}
	for ctx.Err() == nil {
		delay, err := b.pollBatch(ctx, identity)
		if err != nil && ctx.Err() == nil {
			log.Printf("Telegram polling failed (%T); will retry", err)
		}
		if !sleep(ctx, delay) {
			return
		}
	}
}

var releasePollLease = redis.NewScript(`
	if redis.call('GET', KEYS[1]) == ARGV[1] then
		return redis.call('DEL', KEYS[1])
	end
	return 0
`)

func (b *telegramBot) pollBatch(parent context.Context, identity *telego.BotFullInfo) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(parent, 22*time.Second)
	defer cancel()
	prefix := fmt.Sprintf("trello:notifications:telegram:%d:", identity.ID)
	lock, token := prefix+"poll", uuid.NewString()
	acquired, err := b.redis.SetNX(ctx, lock, token, 30*time.Second).Result()
	if err != nil || !acquired {
		return 2 * time.Second, err
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(parent), time.Second)
		defer cancel()
		_ = releasePollLease.Run(release, b.redis, []string{lock}, token).Err()
	}()
	offset, err := b.redis.Get(ctx, prefix+"offset").Int()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 2 * time.Second, err
	}
	updates, err := b.bot.GetUpdates(ctx, &telego.GetUpdatesParams{
		Offset: offset, Limit: 20, Timeout: 10, AllowedUpdates: []string{telego.MessageUpdates},
	})
	if err != nil {
		return max(3*time.Second, telegramOutcome(err).retryAfter), err
	}
	for _, update := range updates {
		if update.UpdateID < offset {
			continue
		}
		reply, err := b.handleStart(ctx, identity.Username, update.Message)
		if err != nil {
			return 2 * time.Second, err
		}
		offset = update.UpdateID + 1
		if err := b.redis.Set(ctx, prefix+"offset", offset, 0).Err(); err != nil {
			return 2 * time.Second, err
		}
		if reply != "" {
			replyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = b.send(replyCtx, update.Message.Chat.ID, reply)
			cancel()
		}
	}
	return 200 * time.Millisecond, nil
}

func (b *telegramBot) handleStart(ctx context.Context, username string, message *telego.Message) (string, error) {
	if message == nil || message.Chat.Type != telego.ChatTypePrivate || message.Chat.ID <= 0 ||
		message.From == nil || message.From.IsBot || message.From.ID != message.Chat.ID {
		return "", nil
	}
	words := strings.Fields(message.Text)
	if len(words) == 0 || (words[0] != "/start" && !strings.EqualFold(words[0], "/start@"+username)) {
		return "", nil
	}
	if len(words) == 1 {
		return fmt.Sprintf("Your Telegram chat ID is %d. Use Link Telegram in Bello settings to verify this chat.", message.Chat.ID), nil
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(words[1])
	if len(words) != 2 || err != nil || len(token) != 32 {
		return "This link is invalid. Generate a new link in Bello settings.", nil
	}
	row := b.db.WithContext(ctx).Model(&store.User{}).
		Where("telegram_chat_id IS NULL AND telegram_link_hash = ? AND telegram_link_expires > clock_timestamp()", linkHash(words[1])).
		Updates(map[string]any{
			"telegram_chat_id": message.Chat.ID, "telegram_username": message.From.Username,
			"telegram_link_hash": nil, "telegram_link_expires": nil,
		})
	if errors.Is(row.Error, gorm.ErrDuplicatedKey) {
		return "This Telegram chat is already linked. Unlink it in Bello before trying again.", nil
	}
	if row.Error != nil {
		return "", row.Error
	}
	if row.RowsAffected == 0 {
		return "This link is no longer valid. Check your Bello settings.", nil
	}
	return fmt.Sprintf("Telegram linked successfully. Your chat ID is %d.", message.Chat.ID), nil
}
