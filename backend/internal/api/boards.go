package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

const boardCacheTTL = 5 * time.Minute

type member struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
}

type listView struct {
	store.List
	Cards []store.Card `json:"cards"`
}

type boardView struct {
	store.Board
	Members []member   `json:"members"`
	Lists   []listView `json:"lists"`
}

func boardScope(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	return db.Model(&store.Board{}).
		Joins("JOIN board_members AS membership ON membership.board_id = boards.id").
		Where("membership.user_id = ?", userID)
}

func loadBoard(db *gorm.DB, boardID, userID uuid.UUID) (store.Board, error) {
	var board store.Board
	err := boardScope(db, userID).Where("boards.id = ?", boardID).Take(&board).Error
	return board, err
}

func (a *API) listBoards(c fiber.Ctx) error {
	boards := make([]store.Board, 0)
	if err := boardScope(a.db.WithContext(c.Context()), principal(c)).
		Order("boards.created_at, boards.id").Find(&boards).Error; err != nil {
		return err
	}
	return c.JSON(boards)
}

type titleInput struct {
	Title string `json:"title"`
}

func cleanTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 120 || strings.ContainsRune(title, 0) {
		return "", badRequest("title must contain 1 to 120 characters")
	}
	return title, nil
}

func (a *API) createBoard(c fiber.Ctx) error {
	var input titleInput
	if err := bind(c, &input); err != nil {
		return err
	}
	title, err := cleanTitle(input.Title)
	if err != nil {
		return err
	}
	board := store.Board{Title: title, OwnerID: principal(c)}
	err = a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&board).Error; err != nil {
			return err
		}
		return tx.Create(&store.BoardMember{BoardID: board.ID, UserID: board.OwnerID}).Error
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(board)
}

func (a *API) getBoard(c fiber.Ctx) error {
	view, err := a.readBoard(c)
	if err != nil {
		return err
	}
	return c.JSON(view)
}

func (a *API) listMembers(c fiber.Ctx) error {
	view, err := a.readBoard(c)
	if err != nil {
		return err
	}
	return c.JSON(view.Members)
}

func (a *API) readBoard(c fiber.Ctx) (boardView, error) {
	boardID, err := pathID(c, "boardId")
	if err != nil {
		return boardView{}, err
	}
	userID := principal(c)
	db := a.db.WithContext(c.Context())
	board, err := loadBoard(db, boardID, userID)
	if err != nil {
		return boardView{}, err
	}

	var view boardView
	if a.redis != nil {
		ctx, cancel := context.WithTimeout(c.Context(), 200*time.Millisecond)
		cached, err := a.redis.Get(ctx, boardKey(board)).Bytes()
		cancel()
		if err == nil && json.Unmarshal(cached, &view) == nil && view.ID == boardID {
			return view, nil
		}
	}

	// Cache a single database snapshot so its contents always match its revision key.
	view = boardView{}
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		board, err = loadBoard(tx, boardID, userID)
		if err != nil {
			return err
		}
		view, err = loadBoardView(tx, board)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return boardView{}, err
	}
	if a.redis != nil {
		if payload, err := json.Marshal(view); err == nil {
			ctx, cancel := context.WithTimeout(c.Context(), 200*time.Millisecond)
			_ = a.redis.Set(ctx, boardKey(board), payload, boardCacheTTL).Err()
			cancel()
		}
	}
	return view, nil
}

func loadBoardView(tx *gorm.DB, board store.Board) (boardView, error) {
	view := boardView{Board: board, Members: make([]member, 0), Lists: make([]listView, 0)}
	if err := tx.Model(&store.User{}).Select("users.id, users.username").
		Joins("JOIN board_members ON board_members.user_id = users.id").
		Where("board_members.board_id = ?", board.ID).Order("users.username").Find(&view.Members).Error; err != nil {
		return boardView{}, err
	}

	var lists []store.List
	if err := tx.Where("board_id = ?", board.ID).Order("position, id").Find(&lists).Error; err != nil {
		return boardView{}, err
	}
	if len(lists) == 0 {
		return view, nil
	}
	listIndexes := make(map[uuid.UUID]int, len(lists))
	for _, list := range lists {
		listIndexes[list.ID] = len(view.Lists)
		view.Lists = append(view.Lists, listView{List: list, Cards: make([]store.Card, 0)})
	}
	var cards []store.Card
	if err := tx.Model(&store.Card{}).Joins("JOIN lists ON lists.id = cards.list_id").
		Where("lists.board_id = ?", board.ID).Order("cards.position, cards.id").Find(&cards).Error; err != nil {
		return boardView{}, err
	}
	for _, card := range cards {
		i := listIndexes[card.ListID]
		view.Lists[i].Cards = append(view.Lists[i].Cards, card)
	}
	return view, nil
}

func boardKey(board store.Board) string {
	return fmt.Sprintf("trello:board:v1:%s:%d", board.ID, board.Revision)
}

type boardChange int

const (
	memberChange boardChange = iota
	ownerChange
	ownerDelete
)

func (a *API) changeBoard(c fiber.Ctx, permission boardChange, fn func(*gorm.DB, *store.Board) error) error {
	id, err := pathID(c, "boardId")
	if err != nil {
		return err
	}
	userID := principal(c)
	var board store.Board
	err = a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// A board row lock serializes membership, ordering, and revision changes.
		if err := boardScope(tx, userID).Where("boards.id = ?", id).
			Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "boards"}}).
			Take(&board).Error; err != nil {
			return err
		}
		if permission != memberChange && board.OwnerID != userID {
			return fiber.NewError(fiber.StatusForbidden, "only the board owner can do that")
		}
		if err := fn(tx, &board); err != nil {
			return err
		}
		if permission == ownerDelete {
			return nil
		}
		return tx.Model(&store.Board{}).Where("id = ?", id).
			UpdateColumn("revision", gorm.Expr("revision + 1")).Error
	})
	if err != nil {
		return err
	}
	if a.redis != nil {
		ctx, cancel := context.WithTimeout(c.Context(), 200*time.Millisecond)
		defer cancel()
		_ = a.redis.Del(ctx, boardKey(board)).Err()
	}
	return nil
}

func (a *API) updateBoard(c fiber.Ctx) error {
	var input titleInput
	if err := bind(c, &input); err != nil {
		return err
	}
	title, err := cleanTitle(input.Title)
	if err != nil {
		return err
	}
	var updated store.Board
	err = a.changeBoard(c, ownerChange, func(tx *gorm.DB, board *store.Board) error {
		if err := tx.Model(board).Update("title", title).Error; err != nil {
			return err
		}
		updated = *board
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(updated)
}

func (a *API) deleteBoard(c fiber.Ctx) error {
	err := a.changeBoard(c, ownerDelete, func(tx *gorm.DB, board *store.Board) error {
		return tx.Delete(board).Error
	})
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (a *API) inviteCandidates(c fiber.Ctx) error {
	boardID, err := pathID(c, "boardId")
	if err != nil {
		return err
	}
	userID := principal(c)
	db := a.db.WithContext(c.Context())
	board, err := loadBoard(db, boardID, userID)
	if err != nil {
		return err
	}
	if board.OwnerID != userID {
		return fiber.NewError(fiber.StatusForbidden, "only the board owner can do that")
	}
	prefix := strings.ToLower(strings.TrimSpace(c.Query("q")))
	if len(prefix) < 2 || len(prefix) > 32 {
		return badRequest("enter 2 to 32 characters to search by username")
	}
	candidates := make([]member, 0)
	if err := db.Model(&store.User{}).Select("users.id, users.username").
		Where("starts_with(users.username, ?)", prefix).
		Where("NOT EXISTS (SELECT 1 FROM board_members WHERE board_id = ? AND user_id = users.id)", board.ID).
		Order("users.username").Limit(10).Find(&candidates).Error; err != nil {
		return err
	}
	return c.JSON(candidates)
}

func (a *API) inviteMember(c fiber.Ctx) error {
	var input struct {
		Username string `json:"username"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !usernamePattern.MatchString(username) {
		return badRequest("valid username required")
	}
	var invited member
	err := a.changeBoard(c, ownerChange, func(tx *gorm.DB, board *store.Board) error {
		var user store.User
		if err := tx.Select("id", "username").Where("username = ?", username).Take(&user).Error; err != nil {
			return err
		}
		err := tx.Create(&store.BoardMember{BoardID: board.ID, UserID: user.ID}).Error
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fiber.NewError(fiber.StatusConflict, "user is already a board member")
		}
		if err != nil {
			return err
		}
		invited = member{ID: user.ID, Username: user.Username}
		return notify.RecordBoardSubscriptions(tx, *board, user.ID)
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(invited)
}
