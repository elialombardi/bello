package api

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/store"
)

type positionScope func() *gorm.DB

func listPositions(tx *gorm.DB, boardID uuid.UUID) positionScope {
	return func() *gorm.DB {
		return tx.Model(&store.List{}).Where("board_id = ?", boardID)
	}
}

func (scope positionScope) length() (int, error) {
	var count int64
	err := scope().Count(&count).Error
	return int(count), err
}

func (scope positionScope) closeGap(position int) error {
	return scope().Where("position > ?", position).
		UpdateColumn("position", gorm.Expr("position - 1")).Error
}

func (scope positionScope) openGap(position int) error {
	return scope().Where("position >= ?", position).
		UpdateColumn("position", gorm.Expr("position + 1")).Error
}

func (scope positionScope) reorder(from, to int) error {
	if from == to {
		return nil
	}
	count, err := scope.length()
	if err != nil {
		return err
	}
	if to < 0 || to >= count {
		return badRequest("position is out of range")
	}
	if from < to {
		return scope().Where("position > ? AND position <= ?", from, to).
			UpdateColumn("position", gorm.Expr("position - 1")).Error
	}
	return scope().Where("position >= ? AND position < ?", to, from).
		UpdateColumn("position", gorm.Expr("position + 1")).Error
}

func (a *API) listLists(c fiber.Ctx) error {
	board, err := a.readBoard(c)
	if err != nil {
		return err
	}
	return c.JSON(board.Lists)
}

func (a *API) readList(c fiber.Ctx) (listView, error) {
	id, err := pathID(c, "listId")
	if err != nil {
		return listView{}, err
	}
	board, err := a.readBoard(c)
	if err != nil {
		return listView{}, err
	}
	for _, list := range board.Lists {
		if list.ID == id {
			return list, nil
		}
	}
	return listView{}, gorm.ErrRecordNotFound
}

func (a *API) getList(c fiber.Ctx) error {
	list, err := a.readList(c)
	if err != nil {
		return err
	}
	return c.JSON(list)
}

func (a *API) createList(c fiber.Ctx) error {
	var input titleInput
	if err := bind(c, &input); err != nil {
		return err
	}
	title, err := cleanTitle(input.Title)
	if err != nil {
		return err
	}
	var list store.List
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		position, err := listPositions(tx, board.ID).length()
		if err != nil {
			return err
		}
		list = store.List{BoardID: board.ID, Title: title, Position: position}
		return tx.Create(&list).Error
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(listView{List: list, Cards: make([]store.Card, 0)})
}

func (a *API) updateList(c fiber.Ctx) error {
	id, err := pathID(c, "listId")
	if err != nil {
		return err
	}
	var input struct {
		Title    optional[string] `json:"title"`
		Position optional[int]    `json:"position"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	updates := make(map[string]any)
	if input.Title.present {
		if input.Title.value == nil {
			return badRequest("title cannot be null")
		}
		title, err := cleanTitle(*input.Title.value)
		if err != nil {
			return err
		}
		updates["title"] = title
	}
	if input.Position.present && input.Position.value == nil {
		return badRequest("position cannot be null")
	}
	if len(updates) == 0 && !input.Position.present {
		return badRequest("no list changes supplied")
	}

	var list store.List
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		scope := listPositions(tx, board.ID)
		if err := scope().Where("id = ?", id).Take(&list).Error; err != nil {
			return err
		}
		if input.Position.present && *input.Position.value != list.Position {
			position := *input.Position.value
			if err := scope.reorder(list.Position, position); err != nil {
				return err
			}
			updates["position"] = position
		}
		if len(updates) == 0 {
			return nil
		}
		return tx.Model(&list).Clauses(clause.Returning{}).Updates(updates).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(list)
}

func (a *API) deleteList(c fiber.Ctx) error {
	id, err := pathID(c, "listId")
	if err != nil {
		return err
	}
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		scope := listPositions(tx, board.ID)
		var list store.List
		if err := scope().Where("id = ?", id).Take(&list).Error; err != nil {
			return err
		}
		if err := tx.Delete(&list).Error; err != nil {
			return err
		}
		return scope.closeGap(list.Position)
	})
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
