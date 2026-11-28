package api

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

func (a *API) SetNotifications(service *notify.Service) { a.notifications = service }

type notificationSettings struct {
	EmailEnabled       bool   `json:"email_enabled"`
	EmailChatAlerts    bool   `json:"email_chat_alerts"`
	EmailConfigured    bool   `json:"email_configured"`
	TelegramConfigured bool   `json:"telegram_configured"`
	TelegramBot        string `json:"telegram_bot_username,omitempty"`
	TelegramLinked     bool   `json:"telegram_linked"`
	TelegramUsername   string `json:"telegram_username,omitempty"`
	TelegramChatAlerts bool   `json:"telegram_chat_alerts"`
}

func (a *API) notificationSettings(user store.User) notificationSettings {
	view := notificationSettings{
		EmailEnabled: user.EmailNotifications, EmailChatAlerts: user.EmailChatAlerts,
		TelegramUsername: user.TelegramUsername, TelegramChatAlerts: user.TelegramChatAlerts,
		TelegramLinked: user.TelegramChatID != nil,
	}
	if a.notifications != nil {
		view.EmailConfigured = a.notifications.EmailConfigured()
		view.TelegramConfigured = a.notifications.TelegramConfigured()
		view.TelegramBot = a.notifications.TelegramUsername()
	}
	return view
}

func (a *API) getNotificationSettings(c fiber.Ctx) error {
	var user store.User
	if err := a.db.WithContext(c.Context()).Take(&user, "id = ?", principal(c)).Error; err != nil {
		return err
	}
	return c.JSON(a.notificationSettings(user))
}

func (a *API) patchNotificationSettings(c fiber.Ctx) error {
	var input struct {
		EmailEnabled       optional[bool] `json:"email_enabled"`
		EmailChatAlerts    optional[bool] `json:"email_chat_alerts"`
		TelegramChatAlerts optional[bool] `json:"telegram_chat_alerts"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	updates := make(map[string]any)
	for _, field := range []struct {
		column string
		value  optional[bool]
	}{
		{"email_notifications", input.EmailEnabled}, {"email_chat_alerts", input.EmailChatAlerts},
		{"telegram_chat_alerts", input.TelegramChatAlerts},
	} {
		if field.value.present {
			if field.value.value == nil {
				return badRequest("notification preferences cannot be null")
			}
			updates[field.column] = *field.value.value
		}
	}
	if len(updates) == 0 {
		return badRequest("no preference changes supplied")
	}
	var user store.User
	err := a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&user, "id = ?", principal(c)).Error; err != nil {
			return err
		}
		if updates["telegram_chat_alerts"] == true && user.TelegramChatID == nil {
			return fiber.NewError(fiber.StatusConflict, "link a Telegram chat first")
		}
		return tx.Model(&user).Clauses(clause.Returning{}).Updates(updates).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(a.notificationSettings(user))
}

func (a *API) createTelegramLink(c fiber.Ctx) error {
	if a.notifications == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "Telegram bot is not available")
	}
	link, err := a.notifications.CreateTelegramLink(c.Context(), principal(c))
	switch {
	case errors.Is(err, notify.ErrTelegramUnavailable):
		return fiber.NewError(fiber.StatusServiceUnavailable, err.Error())
	case errors.Is(err, notify.ErrTelegramLinked):
		return fiber.NewError(fiber.StatusConflict, err.Error())
	case err != nil:
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"url": link})
}

func (a *API) unlinkTelegram(c fiber.Ctx) error {
	err := a.db.WithContext(c.Context()).Model(&store.User{}).Where("id = ?", principal(c)).
		Updates(map[string]any{
			"telegram_chat_id": nil, "telegram_username": "", "telegram_chat_alerts": false,
			"telegram_link_hash": nil, "telegram_link_expires": nil,
		}).Error
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (a *API) testTelegram(c fiber.Ctx) error {
	if a.notifications == nil || a.notifications.TelegramUsername() == "" {
		return fiber.NewError(fiber.StatusServiceUnavailable, "Telegram bot is not available")
	}
	var job store.Notification
	err := a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var user store.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&user, "id = ?", principal(c)).Error; err != nil {
			return err
		}
		if user.TelegramChatID == nil {
			return fiber.NewError(fiber.StatusConflict, "link a Telegram chat first")
		}
		var recent int64
		if err := tx.Model(&store.Notification{}).Where("user_id = ? AND event = ? AND created_at > clock_timestamp() - interval '30 seconds'",
			user.ID, notify.EventTelegramTest).Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			return fiber.NewError(fiber.StatusTooManyRequests, notify.ErrTestRateLimit.Error())
		}
		job = store.Notification{
			UserID: user.ID, Event: notify.EventTelegramTest, Channel: notify.ChannelTelegram, TelegramChatID: user.TelegramChatID,
		}
		return tx.Create(&job).Error
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"id": job.ID, "status": job.Status})
}
