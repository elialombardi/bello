package notify

import (
	"github.com/google/uuid"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

const (
	EventBoardSubscription = "board_subscribed"
	EventCommentMention    = "comment_mentioned"
)

func assignmentAlert(board store.Board, card store.Card) *store.InboxNotification {
	return &store.InboxNotification{
		UserID: card.AssigneeID, BoardID: board.ID, BoardTitle: board.Title,
		CardID: &card.ID, CardTitle: card.Title, Event: EventAssignment,
	}
}

func RecordBoardSubscriptions(tx *gorm.DB, board store.Board, userIDs ...uuid.UUID) error {
	alerts := make([]store.InboxNotification, 0, len(userIDs))
	for _, id := range userIDs {
		alerts = append(alerts, store.InboxNotification{
			UserID: id, BoardID: board.ID, BoardTitle: board.Title, Event: EventBoardSubscription,
		})
	}
	return saveInboxAlerts(tx, alerts)
}

func RecordImportedAssignments(tx *gorm.DB, board store.Board, cards []store.Card) error {
	var alerts []store.InboxNotification
	for _, card := range cards {
		if card.AssigneeID != board.OwnerID {
			alerts = append(alerts, *assignmentAlert(board, card))
		}
	}
	return saveInboxAlerts(tx, alerts)
}

func RecordCommentMentions(tx *gorm.DB, boardID, cardID uuid.UUID, sender string, recipients []uuid.UUID) error {
	if len(recipients) == 0 {
		return nil
	}
	var titles struct{ BoardTitle, CardTitle string }
	if err := tx.Model(&store.Card{}).Select("boards.title AS board_title, cards.title AS card_title").
		Joins("JOIN lists ON lists.id = cards.list_id").
		Joins("JOIN boards ON boards.id = lists.board_id").
		Where("boards.id = ? AND cards.id = ?", boardID, cardID).Take(&titles).Error; err != nil {
		return err
	}
	alerts := make([]store.InboxNotification, 0, len(recipients))
	for _, id := range recipients {
		alerts = append(alerts, store.InboxNotification{
			UserID: id, BoardID: boardID, BoardTitle: titles.BoardTitle, CardID: &cardID, CardTitle: titles.CardTitle,
			SenderName: sender, Event: EventCommentMention,
		})
	}
	return saveInboxAlerts(tx, alerts)
}

func saveInboxAlerts(tx *gorm.DB, alerts []store.InboxNotification) error {
	if len(alerts) == 0 {
		return nil
	}
	return tx.CreateInBatches(&alerts, 100).Error
}
