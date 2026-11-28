package api

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

type roleAccount struct {
	ID       uuid.UUID      `json:"id"`
	Username string         `json:"username"`
	Role     store.UserRole `json:"role"`
}

func checkAdministrator(db *gorm.DB, id uuid.UUID) error {
	var user store.User
	err := db.Select("role").Take(&user, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if user.Role != store.RoleAdministrator {
		return fiber.ErrForbidden
	}
	return nil
}

func lookupRoleAccount(db *gorm.DB, username string) (roleAccount, error) {
	var account roleAccount
	username = strings.ToLower(strings.TrimSpace(username))
	if !usernamePattern.MatchString(username) {
		return account, badRequest("invalid username")
	}
	err := db.Model(&store.User{}).Select("id", "username", "role").Take(&account, "username = ?", username).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return account, fiber.NewError(fiber.StatusNotFound, "account not found")
	}
	return account, err
}

func (a *API) findRoleAccount(c fiber.Ctx) error {
	db := a.db.WithContext(c.Context())
	if err := checkAdministrator(db, principal(c)); err != nil {
		return err
	}
	account, err := lookupRoleAccount(db, c.Params("username"))
	if err != nil {
		return err
	}
	return c.JSON(account)
}

func (a *API) setAccountRole(c fiber.Ctx) error {
	var account roleAccount
	err := a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialize authorization and demotions so two administrators cannot demote each other at once.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(412006795332)).Error; err != nil {
			return err
		}
		actor := principal(c)
		if err := checkAdministrator(tx, actor); err != nil {
			return err
		}
		var input struct {
			Role store.UserRole `json:"role"`
		}
		if err := bind(c, &input); err != nil {
			return err
		}
		if input.Role != store.RoleUser && input.Role != store.RoleAdministrator {
			return badRequest("role must be user or administrator")
		}
		var err error
		account, err = lookupRoleAccount(tx, c.Params("username"))
		if err != nil {
			return err
		}
		if account.ID == actor {
			return fiber.NewError(fiber.StatusForbidden, "you cannot change your own role")
		}
		if err := tx.Model(&store.User{}).Where("id = ?", account.ID).Update("role", input.Role).Error; err != nil {
			return err
		}
		account.Role = input.Role
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(account)
}
