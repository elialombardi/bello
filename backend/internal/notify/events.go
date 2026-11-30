package notify

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

const (
	EventAssignment   = "card_assigned"
	EventChat         = "chat_message"
	EventTelegramTest = "telegram_test"
	ChannelEmail      = "email"
	ChannelTelegram   = "telegram"
)

var preferenceColumns = []string{"users.id", "users.email_notifications", "users.email_chat_alerts", "users.telegram_chat_id", "users.telegram_chat_alerts"}

func RecordAssignment(tx *gorm.DB, board store.Board, card store.Card) error {
	if err := tx.Create(assignmentAlert(board, card)).Error; err != nil {
		return err
	}
	var recipient store.User
	if err := tx.Select(preferenceColumns).Where("users.id = ?", card.AssigneeID).Take(&recipient).Error; err != nil {
		return err
	}
	event := store.Notification{BoardID: &board.ID, BoardTitle: board.Title, CardTitle: card.Title, Event: EventAssignment}
	jobs := addDeliveries(nil, recipient, event)
	if len(jobs) == 0 {
		return nil
	}
	return tx.Create(&jobs).Error
}

func RecordChat(tx *gorm.DB, board store.Board, sender uuid.UUID, username string) error {
	var recipients []store.User
	if err := tx.Model(&store.User{}).Select(preferenceColumns).
		Joins("JOIN board_members ON board_members.user_id = users.id").
		Where("board_members.board_id = ? AND users.id <> ?", board.ID, sender).
		Where("(users.email_notifications AND users.email_chat_alerts) OR (users.telegram_chat_id IS NOT NULL AND users.telegram_chat_alerts)").
		Find(&recipients).Error; err != nil {
		return err
	}
	event := store.Notification{BoardID: &board.ID, BoardTitle: board.Title, SenderName: username, Event: EventChat}
	var jobs []store.Notification
	for _, recipient := range recipients {
		jobs = addDeliveries(jobs, recipient, event)
	}
	if len(jobs) == 0 {
		return nil
	}
	return tx.CreateInBatches(&jobs, 100).Error
}

func addDeliveries(jobs []store.Notification, recipient store.User, event store.Notification) []store.Notification {
	event.UserID = recipient.ID
	for _, channel := range []string{ChannelEmail, ChannelTelegram} {
		event.Channel = channel
		if permitted(recipient, event) {
			if channel == ChannelTelegram {
				event.TelegramChatID = recipient.TelegramChatID
			}
			jobs = append(jobs, event)
		}
	}
	return jobs
}

func permitted(user store.User, event store.Notification) bool {
	switch event.Channel {
	case ChannelEmail:
		return user.EmailNotifications && (event.Event != EventChat || user.EmailChatAlerts)
	case ChannelTelegram:
		return user.TelegramChatID != nil && (event.Event != EventChat || user.TelegramChatAlerts)
	default:
		return false
	}
}

var ErrTestRateLimit = errors.New("wait 30 seconds before sending another test notification")
