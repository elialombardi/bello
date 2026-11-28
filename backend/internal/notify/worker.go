package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mymmrac/telego"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/store"
)

const (
	queueKey              = "trello:notifications:jobs:v1"
	dispatchLeaseSeconds  = 30
	deliveryLeaseSeconds  = 45
	maxAttempts           = 6
	notificationBatchSize = 32
)

type Service struct {
	db     *gorm.DB
	redis  *redis.Client
	origin string
	mailer *Mailer
	bot    *telegramBot
	stop   context.CancelFunc
	wg     sync.WaitGroup
}

func New(db *gorm.DB, cache *redis.Client, origin string, mailer *Mailer, bot *telego.Bot) *Service {
	s := &Service{db: db, redis: cache, origin: origin, mailer: mailer}
	if bot != nil {
		s.bot = &telegramBot{bot: bot, db: db, redis: cache}
	}
	return s
}

func (s *Service) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s.stop = cancel
	s.wg.Go(func() { s.dispatchLoop(ctx) })
	s.wg.Go(func() { s.work(ctx) })
	if s.bot != nil {
		s.wg.Go(func() { s.bot.poll(ctx) })
	}
}

func (s *Service) Stop() {
	if s.stop != nil {
		s.stop()
	}
}

func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) EmailConfigured() bool    { return s.mailer != nil }
func (s *Service) TelegramConfigured() bool { return s.bot != nil }

type queuedJob struct {
	ID    uuid.UUID `json:"id"`
	Lease uuid.UUID `json:"lease"`
}

func (s *Service) dispatchLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.dispatch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("notification dispatch failed (%T)", err)
		}
		if !sleep(ctx, time.Second) {
			return
		}
	}
}

func (s *Service) dispatch(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	var payloads []any
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var jobs []store.Notification
		if err := tx.Select("id", "attempts").
			Where("status IN ? AND available_at <= clock_timestamp()", []string{"pending", "queued", "sending"}).
			Order("available_at, id").Limit(notificationBatchSize).
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Find(&jobs).Error; err != nil {
			return err
		}
		for _, job := range jobs {
			row := tx.Model(&store.Notification{}).Where("id = ?", job.ID)
			if job.Attempts >= maxAttempts {
				if err := row.Updates(map[string]any{
					"status": "failed", "lease": nil, "last_error": "delivery not confirmed after the retry limit",
				}).Error; err != nil {
					return err
				}
				continue
			}
			claim := queuedJob{ID: job.ID, Lease: uuid.New()}
			if err := row.Updates(map[string]any{
				"status": "queued", "lease": claim.Lease, "available_at": afterSeconds(dispatchLeaseSeconds),
			}).Error; err != nil {
				return err
			}
			encoded, err := json.Marshal(claim)
			if err != nil {
				return err
			}
			payloads = append(payloads, encoded)
		}
		return nil
	})
	if err != nil || len(payloads) == 0 {
		return err
	}
	// PostgreSQL holds the durable lease; a failed push or abandoned pop is redispatched when it expires.
	return s.redis.RPush(ctx, queueKey, payloads...).Err()
}

func afterSeconds(seconds int64) clause.Expr {
	return gorm.Expr("clock_timestamp() + (? * interval '1 second')", seconds)
}

func (s *Service) work(ctx context.Context) {
	for ctx.Err() == nil {
		items, err := s.redis.BLPop(ctx, time.Second, queueKey).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("notification pop failed (%T)", err)
			}
			if !sleep(ctx, time.Second) {
				return
			}
			continue
		}
		var claim queuedJob
		if len(items) != 2 || json.Unmarshal([]byte(items[1]), &claim) != nil || claim.ID == uuid.Nil || claim.Lease == uuid.Nil {
			continue
		}
		if err := s.consume(ctx, claim); err != nil && ctx.Err() == nil {
			log.Printf("notification processing failed (%T)", err)
		}
	}
}

func (s *Service) consume(parent context.Context, claim queuedJob) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	var job store.Notification
	claimed := s.db.WithContext(ctx).Raw(`UPDATE notifications
		SET status = 'sending', attempts = attempts + 1,
			available_at = clock_timestamp() + (? * interval '1 second'), updated_at = clock_timestamp()
		WHERE id = ? AND lease = ? AND status = 'queued' AND available_at > clock_timestamp()
		RETURNING *`, deliveryLeaseSeconds, claim.ID, claim.Lease).Scan(&job)
	cancel()
	if claimed.Error != nil || claimed.RowsAffected == 0 {
		return claimed.Error
	}

	ctx, cancel = context.WithTimeout(parent, 12*time.Second)
	result := s.deliver(ctx, job)
	cancel()
	ctx, cancel = context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	return s.finish(ctx, claim, job, result)
}

type outcome struct {
	message    string
	permanent  bool
	canceled   bool
	deferred   bool
	retryAfter time.Duration
}

func (s *Service) deliver(ctx context.Context, job store.Notification) outcome {
	var user store.User
	if err := s.db.WithContext(ctx).Where("id = ?", job.UserID).Take(&user).Error; err != nil {
		return outcome{message: "could not load recipient", canceled: errors.Is(err, gorm.ErrRecordNotFound)}
	}
	if !permitted(user, job) {
		return outcome{message: "notifications disabled or destination unlinked", canceled: true}
	}
	link := ""
	if job.BoardID != nil {
		link = s.origin + "/boards/" + job.BoardID.String()
	}
	switch job.Channel {
	case ChannelEmail:
		if s.mailer == nil {
			return outcome{message: "SMTP not configured", canceled: true}
		}
		return smtpOutcome(s.mailer.send(ctx, user.Email, job, link))
	case ChannelTelegram:
		if job.TelegramChatID == nil || *job.TelegramChatID != *user.TelegramChatID {
			return outcome{message: "Telegram destination changed", canceled: true}
		}
		if s.bot == nil {
			return outcome{message: "Telegram bot not configured", canceled: true}
		}
		return s.bot.send(ctx, *job.TelegramChatID, telegramText(job, link))
	default:
		return outcome{message: "unknown delivery channel", permanent: true}
	}
}

func (s *Service) finish(ctx context.Context, claim queuedJob, job store.Notification, result outcome) error {
	fields := map[string]any{"lease": nil, "last_error": result.message}
	switch {
	case result.canceled:
		fields["status"] = "canceled"
	case result.message == "":
		fields["status"] = "delivered"
	case result.permanent || (job.Attempts >= maxAttempts && !result.deferred):
		fields["status"] = "failed"
	default:
		fields["status"] = "pending"
		delay := result.retryAfter
		if result.deferred {
			fields["attempts"] = gorm.Expr("attempts - 1")
		} else {
			delay = max(delay, 2*time.Second<<min(job.Attempts-1, 8))
		}
		// Interval parameters use whole seconds, rounded up so a provider's Retry-After is never shortened.
		seconds := int64(delay / time.Second)
		if delay%time.Second != 0 {
			seconds++
		}
		fields["available_at"] = afterSeconds(max(1, seconds))
	}
	return s.db.WithContext(ctx).Model(&store.Notification{}).
		Where("id = ? AND lease = ? AND status = 'sending'", claim.ID, claim.Lease).Updates(fields).Error
}

func telegramText(job store.Notification, link string) string {
	var text string
	switch job.Event {
	case EventAssignment:
		text = fmt.Sprintf("You were assigned to card %q in board %q.", job.CardTitle, job.BoardTitle)
	case EventChat:
		text = fmt.Sprintf("%s posted a new chat message in board %q.", job.SenderName, job.BoardTitle)
	default:
		return "Bello test notification. Your Telegram chat is linked."
	}
	return text + "\n" + link
}

func sleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
