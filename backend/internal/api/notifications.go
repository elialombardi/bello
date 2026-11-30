package api

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

const notificationPageSize = 25

type notificationPage struct {
	Notifications []store.InboxNotification `json:"notifications"`
	Unseen        int64                     `json:"unseen"`
	Before        *uuid.UUID                `json:"before,omitempty"`
}

func (a *API) inbox(c fiber.Ctx) *gorm.DB {
	return a.db.WithContext(c.Context()).Model(&store.InboxNotification{}).
		Where("user_id = ? AND EXISTS (SELECT 1 FROM board_members WHERE board_id = inbox_notifications.board_id AND user_id = inbox_notifications.user_id)", principal(c))
}

func (a *API) listNotifications(c fiber.Ctx) error {
	page := notificationPage{Notifications: make([]store.InboxNotification, 0)}
	query := a.inbox(c)
	if raw := c.Query("before"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			return badRequest("before must be a notification ID")
		}
		var anchor store.InboxNotification
		if err := a.inbox(c).Select("id", "created_at").Take(&anchor, "id = ?", id).Error; err != nil {
			return err
		}
		query = query.Where("(created_at, id) < (?, ?)", anchor.CreatedAt, anchor.ID)
	}
	if err := a.inbox(c).Where("seen = ?", false).Count(&page.Unseen).Error; err != nil {
		return err
	}
	if err := query.Order("created_at DESC, id DESC").Limit(notificationPageSize + 1).Find(&page.Notifications).Error; err != nil {
		return err
	}
	if len(page.Notifications) > notificationPageSize {
		page.Notifications = page.Notifications[:notificationPageSize]
		page.Before = &page.Notifications[notificationPageSize-1].ID
	}
	return c.JSON(page)
}

func (a *API) setNotificationSeen(c fiber.Ctx) error {
	id, err := pathID(c, "notificationId")
	if err != nil {
		return err
	}
	var input struct {
		Seen *bool `json:"seen"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	if input.Seen == nil {
		return badRequest("seen must be a boolean")
	}
	update := a.inbox(c).Where("id = ?", id).UpdateColumn("seen", *input.Seen)
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return c.SendStatus(fiber.StatusNoContent)
}
