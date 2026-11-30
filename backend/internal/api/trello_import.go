package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

type trelloMember struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	FullName string `json:"fullName"`
}

type trelloList struct {
	ID, Name string
	Closed   bool
	Pos      float64
}

type trelloCard struct {
	ID, IDList, Name, Desc string
	Closed                 bool
	Pos                    float64
	Due                    *time.Time
	IDMembers              []string
	Attachments            []store.AttachmentLink
}

type trelloAction struct {
	Type, IDMemberCreator string
	Date                  time.Time
	MemberCreator         trelloMember
	Data                  struct {
		Text string
		Card struct{ ID string }
	}
}

type trelloBoard struct {
	ID, Name string
	Lists    []trelloList
	Cards    []trelloCard
	Members  []trelloMember
	Actions  []trelloAction
}

type trelloPreview struct {
	Name         string         `json:"name"`
	Lists        int            `json:"lists"`
	Cards        int            `json:"cards"`
	Comments     int            `json:"comments"`
	Attachments  int            `json:"attachments"`
	SkippedLinks int            `json:"skipped_links"`
	Members      []trelloMember `json:"members"`
}

type trelloImport struct {
	preview   trelloPreview
	lists     []store.List
	cards     []store.Card
	assignees [][]string
	comments  []store.CardComment
}

type trelloInput struct {
	Board     json.RawMessage   `json:"board"`
	MemberMap map[string]string `json:"member_map,omitempty"`
}

func trelloTitle(name string, archived bool) (string, error) {
	title, err := cleanTitle(name)
	if err != nil || !archived {
		return title, err
	}
	return cleanTitle("[Archived] " + title)
}

func planTrelloImport(raw json.RawMessage) (trelloImport, error) {
	var board trelloBoard
	var plan trelloImport
	if err := json.Unmarshal(raw, &board); err != nil || board.ID == "" || board.Lists == nil || board.Cards == nil {
		return plan, badRequest("choose a valid Trello board JSON export")
	}
	if len(board.Lists) > 500 || len(board.Cards) > 2000 || len(board.Members) > 500 || len(board.Actions) > 10000 {
		return plan, badRequest("Trello board exceeds import limits (500 lists, 2000 cards, 500 members or 10000 actions)")
	}
	name, err := cleanTitle(board.Name)
	if err != nil {
		return plan, badRequest("invalid Trello board title: " + err.Error())
	}
	plan.preview = trelloPreview{Name: name, Lists: len(board.Lists), Cards: len(board.Cards), Members: []trelloMember{}}
	members := make(map[string]trelloMember)
	for _, member := range board.Members {
		if member.ID == "" {
			continue
		}
		members[member.ID] = member
	}
	sort.SliceStable(board.Lists, func(i, j int) bool { return board.Lists[i].Pos < board.Lists[j].Pos })
	sort.SliceStable(board.Cards, func(i, j int) bool { return board.Cards[i].Pos < board.Cards[j].Pos })
	lists := make(map[string]uuid.UUID)
	for position, source := range board.Lists {
		if _, exists := lists[source.ID]; source.ID == "" || exists {
			return plan, badRequest("Trello export contains a missing or duplicate list ID")
		}
		title, err := trelloTitle(source.Name, source.Closed)
		if err != nil {
			return plan, badRequest(fmt.Sprintf("Trello list %d: %s", position+1, err))
		}
		id := uuid.New()
		lists[source.ID] = id
		plan.lists = append(plan.lists, store.List{ID: id, Title: title, Position: position})
	}
	cards := make(map[string]uuid.UUID)
	positions := make(map[uuid.UUID]int)
	for index, source := range board.Cards {
		if _, exists := cards[source.ID]; source.ID == "" || exists {
			return plan, badRequest("Trello export contains a missing or duplicate card ID")
		}
		listID, exists := lists[source.IDList]
		if !exists {
			return plan, badRequest(fmt.Sprintf("Trello card %d references a list missing from the export", index+1))
		}
		title, err := trelloTitle(source.Name, source.Closed)
		if err != nil {
			return plan, badRequest(fmt.Sprintf("Trello card %d: %s", index+1, err))
		}
		if utf8.RuneCountInString(source.Desc) > 10000 || strings.ContainsRune(source.Desc, 0) {
			return plan, badRequest(fmt.Sprintf("Trello card %d has a description over 10000 characters or containing NUL", index+1))
		}
		card := store.Card{ID: uuid.New(), ListID: listID, Title: title, Description: source.Desc, DueDate: source.Due, Position: positions[listID]}
		cards[source.ID] = card.ID
		positions[listID]++
		for _, attachment := range source.Attachments {
			link, err := url.Parse(attachment.URL)
			if err != nil || link.Hostname() == "" || link.User != nil || (link.Scheme != "https" && link.Scheme != "http") ||
				strings.ContainsRune(attachment.Name, 0) {
				plan.preview.SkippedLinks++
				continue
			}
			if strings.TrimSpace(attachment.Name) == "" {
				attachment.Name = link.Hostname()
			}
			card.AttachmentLinks = append(card.AttachmentLinks, attachment)
			plan.preview.Attachments++
		}
		for _, id := range source.IDMembers {
			if _, found := members[id]; id != "" && !found {
				members[id] = trelloMember{ID: id}
			}
		}
		plan.cards = append(plan.cards, card)
		plan.assignees = append(plan.assignees, source.IDMembers)
	}
	if len(members) > 500 {
		return plan, badRequest("Trello board exceeds the 500-member import limit")
	}
	for _, member := range members {
		plan.preview.Members = append(plan.preview.Members, member)
	}
	sort.Slice(plan.preview.Members, func(i, j int) bool {
		a, b := plan.preview.Members[i], plan.preview.Members[j]
		if a.Username != b.Username {
			return a.Username < b.Username
		}
		return a.ID < b.ID
	})
	for _, action := range board.Actions {
		cardID, exists := cards[action.Data.Card.ID]
		if action.Type != "commentCard" || !exists {
			continue
		}
		body, err := validateCommentBody(action.Data.Text)
		if err != nil || body == "" || action.Date.IsZero() {
			return plan, badRequest("Trello export contains an invalid comment (required text and date; maximum 4000 characters)")
		}
		author := action.MemberCreator
		fallback := members[action.IDMemberCreator]
		attribution := "Unknown Trello member"
		for _, candidate := range []string{author.Username, fallback.Username, author.FullName, fallback.FullName} {
			if strings.TrimSpace(candidate) != "" && !strings.ContainsRune(candidate, 0) {
				attribution = strings.TrimSpace(candidate)
				break
			}
		}
		plan.comments = append(plan.comments, store.CardComment{
			CardID: cardID, Body: body, Mentions: []string{}, CreatedAt: action.Date, ImportedAuthor: attribution,
		})
	}
	plan.preview.Comments = len(plan.comments)
	return plan, nil
}

func (a *API) previewTrello(c fiber.Ctx) error {
	var input trelloInput
	if err := bind(c, &input); err != nil {
		return err
	}
	plan, err := planTrelloImport(input.Board)
	if err != nil {
		return err
	}
	return c.JSON(plan.preview)
}

func (a *API) importTrello(c fiber.Ctx) error {
	var input trelloInput
	if err := bind(c, &input); err != nil {
		return err
	}
	plan, err := planTrelloImport(input.Board)
	if err != nil {
		return err
	}
	board := store.Board{ID: uuid.New(), Title: plan.preview.Name, OwnerID: principal(c)}
	err = a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		mapped := make(map[string]uuid.UUID, len(input.MemberMap))
		membership := map[uuid.UUID]bool{board.OwnerID: true}
		for id, username := range input.MemberMap {
			if !slices.ContainsFunc(plan.preview.Members, func(member trelloMember) bool { return member.ID == id }) {
				return badRequest("a member mapping references an unknown Trello member")
			}
			username = strings.ToLower(strings.TrimSpace(username))
			if !usernamePattern.MatchString(username) {
				return badRequest("member mappings must use registered Bello usernames")
			}
			var user store.User
			err := tx.Select("id").Take(&user, "username = ?", username).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return badRequest(fmt.Sprintf("Bello user %q does not exist", username))
			}
			if err != nil {
				return err
			}
			mapped[id] = user.ID
			membership[user.ID] = true
		}
		if err := tx.Create(&board).Error; err != nil {
			return err
		}
		members := make([]store.BoardMember, 0, len(membership))
		var added []uuid.UUID
		for id := range membership {
			members = append(members, store.BoardMember{BoardID: board.ID, UserID: id})
			if id != board.OwnerID {
				added = append(added, id)
			}
		}
		if err := tx.CreateInBatches(members, 100).Error; err != nil {
			return err
		}
		if err := notify.RecordBoardSubscriptions(tx, board, added...); err != nil {
			return err
		}
		for i := range plan.lists {
			plan.lists[i].BoardID = board.ID
		}
		for i := range plan.cards {
			plan.cards[i].AssigneeID = board.OwnerID
			for _, id := range plan.assignees[i] {
				if assignee, ok := mapped[id]; ok {
					plan.cards[i].AssigneeID = assignee
					break
				}
			}
		}
		for i := range plan.comments {
			plan.comments[i].AuthorID = board.OwnerID
		}
		if len(plan.lists) > 0 {
			if err := tx.CreateInBatches(plan.lists, 100).Error; err != nil {
				return err
			}
		}
		if len(plan.cards) > 0 {
			if err := tx.CreateInBatches(plan.cards, 100).Error; err != nil {
				return err
			}
			if err := notify.RecordImportedAssignments(tx, board, plan.cards); err != nil {
				return err
			}
		}
		if len(plan.comments) > 0 {
			return tx.CreateInBatches(plan.comments, 100).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(board)
}
