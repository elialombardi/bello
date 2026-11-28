package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

const (
	chatHistoryLimit = 50
	chatHistoryTTL   = 5 * time.Minute
	chatTopicPrefix  = "trello:chat:board:"
)

type chatMessage struct {
	ID        uuid.UUID `json:"id"`
	Sequence  int64     `json:"sequence"`
	UserID    uuid.UUID `json:"userId"`
	Username  string    `json:"username"`
	BoardID   uuid.UUID `json:"boardId"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

func chatHistoryKey(boardID uuid.UUID, revision int64) string {
	return fmt.Sprintf("trello:chat:history:v1:%s:%d", boardID, revision)
}

func chatBoard(db *gorm.DB, id, userID uuid.UUID) (store.Board, error) {
	var board store.Board
	err := boardScope(db, userID).Select("boards.id", "boards.chat_revision").
		Where("boards.id = ?", id).Take(&board).Error
	return board, err
}

func (a *API) chatHistory(c fiber.Ctx) error {
	id, err := pathID(c, "boardId")
	if err != nil {
		return err
	}
	userID, ctx := principal(c), c.Context()
	db := a.db.WithContext(ctx)
	board, err := chatBoard(db, id, userID)
	if err != nil {
		return err
	}
	if a.redis != nil {
		cacheCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		messages, ok := a.cachedChatHistory(cacheCtx, id, board.ChatRevision)
		cancel()
		if ok {
			return c.JSON(messages)
		}
	}

	messages := make([]chatMessage, 0, chatHistoryLimit)
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		board, err = chatBoard(tx, id, userID)
		if err != nil {
			return err
		}
		return tx.Model(&store.ChatMessage{}).
			Select("chat_messages.id, chat_messages.sequence, chat_messages.user_id, users.username, chat_messages.board_id, chat_messages.message, chat_messages.created_at AS timestamp").
			Joins("JOIN users ON users.id = chat_messages.user_id").
			Where("chat_messages.board_id = ?", id).Order("chat_messages.sequence DESC").
			Limit(chatHistoryLimit).Find(&messages).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	slices.Reverse(messages)
	if a.redis != nil {
		if payload, err := json.Marshal(messages); err == nil {
			cacheCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			_ = a.redis.Set(cacheCtx, chatHistoryKey(id, board.ChatRevision), payload, chatHistoryTTL).Err()
			cancel()
		}
	}
	return c.JSON(messages)
}

func (a *API) cachedChatHistory(ctx context.Context, boardID uuid.UUID, revision int64) ([]chatMessage, bool) {
	payload, err := a.redis.Get(ctx, chatHistoryKey(boardID, revision)).Bytes()
	if err != nil {
		return nil, false
	}
	var messages []chatMessage
	if json.Unmarshal(payload, &messages) != nil || messages == nil {
		return nil, false
	}
	wantLength := int(min(revision, chatHistoryLimit))
	if len(messages) != wantLength {
		return nil, false
	}
	for i, message := range messages {
		if message.BoardID != boardID || message.Sequence != revision-int64(wantLength-1-i) || message.ID == uuid.Nil {
			return nil, false
		}
	}
	return messages, true
}

func (a *API) saveChat(ctx context.Context, identity chatIdentity, text string) (chatMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var row store.ChatMessage
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var board store.Board
		// The per-board revision orders commits and makes history cache keys immutable.
		err := boardScope(tx, identity.userID).Select("boards.id", "boards.title", "boards.chat_revision").
			Where("boards.id = ?", identity.boardID).
			Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "boards"}}).
			Take(&board).Error
		if err != nil {
			return err
		}
		row = store.ChatMessage{BoardID: board.ID, UserID: identity.userID, Message: text, Sequence: board.ChatRevision + 1}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := tx.Model(&store.Board{}).Where("id = ?", board.ID).UpdateColumn("chat_revision", row.Sequence).Error; err != nil {
			return err
		}
		return notify.RecordChat(tx, board, identity.userID, identity.username)
	})
	if err != nil {
		return chatMessage{}, err
	}
	return chatMessage{
		ID: row.ID, BoardID: row.BoardID, UserID: row.UserID, Username: identity.username,
		Message: row.Message, Timestamp: row.CreatedAt.UTC(), Sequence: row.Sequence,
	}, nil
}

func (a *API) publishChat(ctx context.Context, message chatMessage) error {
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	encoded, err := json.Marshal(message)
	if err != nil {
		return err
	}
	priorRevision := message.Sequence - 1
	oldKey := chatHistoryKey(message.BoardID, priorRevision)
	cacheCtx, stopRead := context.WithTimeout(ctx, 150*time.Millisecond)
	messages, warm := a.cachedChatHistory(cacheCtx, message.BoardID, priorRevision)
	stopRead()

	_, err = a.redis.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Publish(ctx, chatTopicPrefix+message.BoardID.String(), encoded)
		if warm || priorRevision == 0 {
			if len(messages) == chatHistoryLimit {
				messages = messages[1:]
			}
			if payload, marshalErr := json.Marshal(append(messages, message)); marshalErr == nil {
				pipe.Set(ctx, chatHistoryKey(message.BoardID, message.Sequence), payload, chatHistoryTTL)
			}
		}
		pipe.Del(ctx, oldKey)
		return nil
	})
	return err
}
