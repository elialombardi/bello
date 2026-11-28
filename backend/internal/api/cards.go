package api

import (
	"errors"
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

func cardPositions(tx *gorm.DB, listID uuid.UUID) positionScope {
	return func() *gorm.DB {
		return tx.Model(&store.Card{}).Where("list_id = ?", listID)
	}
}

func checkList(tx *gorm.DB, boardID, listID uuid.UUID) error {
	var list store.List
	return tx.Select("id").Where("id = ? AND board_id = ?", listID, boardID).Take(&list).Error
}

func (a *API) listCards(c fiber.Ctx) error {
	list, err := a.readList(c)
	if err != nil {
		return err
	}
	return c.JSON(list.Cards)
}

func (a *API) getCard(c fiber.Ctx) error {
	id, err := pathID(c, "cardId")
	if err != nil {
		return err
	}
	list, err := a.readList(c)
	if err != nil {
		return err
	}
	for _, card := range list.Cards {
		if card.ID == id {
			return c.JSON(card)
		}
	}
	return gorm.ErrRecordNotFound
}

func validDescription(value string) bool {
	return utf8.RuneCountInString(value) <= 10000 && !strings.ContainsRune(value, 0)
}

func validateAssignee(tx *gorm.DB, boardID, assigneeID uuid.UUID) error {
	var membership store.BoardMember
	err := tx.Select("user_id").Where("board_id = ? AND user_id = ?", boardID, assigneeID).Take(&membership).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return badRequest("assignee must be a board member")
	}
	return err
}

func (a *API) createCard(c fiber.Ctx) error {
	listID, err := pathID(c, "listId")
	if err != nil {
		return err
	}
	var input struct {
		Title       string     `json:"title"`
		Description string     `json:"description"`
		AssigneeID  uuid.UUID  `json:"assignee_id"`
		DueDate     *time.Time `json:"due_date"`
	}
	if err := bind(c, &input); err != nil {
		return err
	}
	title, err := cleanTitle(input.Title)
	if err != nil {
		return err
	}
	if input.AssigneeID == uuid.Nil {
		return badRequest("assignee_id is required")
	}
	if !validDescription(input.Description) {
		return badRequest("description must be at most 10000 characters and cannot contain NUL")
	}

	var card store.Card
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		if err := checkList(tx, board.ID, listID); err != nil {
			return err
		}
		if err := validateAssignee(tx, board.ID, input.AssigneeID); err != nil {
			return err
		}
		position, err := cardPositions(tx, listID).length()
		if err != nil {
			return err
		}
		card = store.Card{
			Title: title, Description: input.Description, AssigneeID: input.AssigneeID,
			DueDate: input.DueDate, ListID: listID, Position: position,
		}
		if err := tx.Create(&card).Error; err != nil {
			return err
		}
		return notify.RecordAssignment(tx, *board, card)
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(card)
}

type cardPatch struct {
	Title       optional[string]    `json:"title"`
	Description optional[string]    `json:"description"`
	AssigneeID  optional[uuid.UUID] `json:"assignee_id"`
	DueDate     optional[time.Time] `json:"due_date"`
	ListID      optional[uuid.UUID] `json:"list_id"`
	Position    optional[int]       `json:"position"`
}

func (p cardPatch) fields() (map[string]any, error) {
	fields := make(map[string]any)
	if p.Title.present {
		if p.Title.value == nil {
			return nil, badRequest("title cannot be null")
		}
		title, err := cleanTitle(*p.Title.value)
		if err != nil {
			return nil, err
		}
		fields["title"] = title
	}
	if p.Description.present {
		if p.Description.value == nil || !validDescription(*p.Description.value) {
			return nil, badRequest("description must be a string of at most 10000 characters and cannot contain NUL")
		}
		fields["description"] = *p.Description.value
	}
	if p.AssigneeID.present && (p.AssigneeID.value == nil || *p.AssigneeID.value == uuid.Nil) {
		return nil, badRequest("assignee_id cannot be cleared")
	}
	if p.DueDate.present {
		fields["due_date"] = p.DueDate.value
	}
	if p.ListID.present && (p.ListID.value == nil || *p.ListID.value == uuid.Nil) {
		return nil, badRequest("list_id cannot be cleared")
	}
	if p.Position.present && (p.Position.value == nil || *p.Position.value < 0) {
		return nil, badRequest("position must be a nonnegative integer")
	}
	if len(fields) == 0 && !p.AssigneeID.present && !p.ListID.present && !p.Position.present {
		return nil, badRequest("no card changes supplied")
	}
	return fields, nil
}

func (a *API) updateCard(c fiber.Ctx) error {
	listID, err := pathID(c, "listId")
	if err != nil {
		return err
	}
	id, err := pathID(c, "cardId")
	if err != nil {
		return err
	}
	var input cardPatch
	if err := bind(c, &input); err != nil {
		return err
	}
	fields, err := input.fields()
	if err != nil {
		return err
	}

	var card store.Card
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		if err := checkList(tx, board.ID, listID); err != nil {
			return err
		}
		if err := cardPositions(tx, listID)().Where("id = ?", id).Take(&card).Error; err != nil {
			return err
		}
		priorAssignee := card.AssigneeID
		if input.AssigneeID.present {
			assigneeID := *input.AssigneeID.value
			if err := validateAssignee(tx, board.ID, assigneeID); err != nil {
				return err
			}
			fields["assignee_id"] = assigneeID
		}
		if err := input.move(tx, board.ID, card, fields); err != nil {
			return err
		}
		if len(fields) == 0 {
			return nil
		}
		if err := tx.Model(&card).Clauses(clause.Returning{}).Updates(fields).Error; err != nil {
			return err
		}
		if card.AssigneeID != priorAssignee {
			return notify.RecordAssignment(tx, *board, card)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(card)
}

func (p cardPatch) move(tx *gorm.DB, boardID uuid.UUID, card store.Card, fields map[string]any) error {
	source := cardPositions(tx, card.ListID)
	if p.ListID.present && *p.ListID.value != card.ListID {
		listID := *p.ListID.value
		if err := checkList(tx, boardID, listID); err != nil {
			return err
		}
		target := cardPositions(tx, listID)
		count, err := target.length()
		if err != nil {
			return err
		}
		position := count
		if p.Position.present {
			position = *p.Position.value
		}
		if position > count {
			return badRequest("position is out of range")
		}
		if err := source.closeGap(card.Position); err != nil {
			return err
		}
		if err := target.openGap(position); err != nil {
			return err
		}
		fields["list_id"] = listID
		fields["position"] = position
	} else if p.Position.present && *p.Position.value != card.Position {
		position := *p.Position.value
		if err := source.reorder(card.Position, position); err != nil {
			return err
		}
		fields["position"] = position
	}
	return nil
}

func (a *API) deleteCard(c fiber.Ctx) error {
	listID, err := pathID(c, "listId")
	if err != nil {
		return err
	}
	id, err := pathID(c, "cardId")
	if err != nil {
		return err
	}
	err = a.changeBoard(c, memberChange, func(tx *gorm.DB, board *store.Board) error {
		if err := checkList(tx, board.ID, listID); err != nil {
			return err
		}
		scope := cardPositions(tx, listID)
		var card store.Card
		if err := scope().Where("id = ?", id).Take(&card).Error; err != nil {
			return err
		}
		if err := tx.Delete(&card).Error; err != nil {
			return err
		}
		return scope.closeGap(card.Position)
	})
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
