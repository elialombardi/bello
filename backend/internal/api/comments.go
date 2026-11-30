package api

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"mime/multipart"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/commentimages"
	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

const commentPageSize = 25

var mentionPattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.+@-])@([a-z0-9][a-z0-9_-]*)`)

func (a *API) SetCommentImages(storage commentimages.Storage) { a.commentImages = storage }

type commentImageView struct {
	ID       uuid.UUID `json:"id"`
	Filename string    `json:"filename"`
}

type commentView struct {
	ID             uuid.UUID          `json:"id"`
	Author         member             `json:"author"`
	Body           string             `json:"body"`
	Mentions       []string           `json:"mentions"`
	Images         []commentImageView `json:"images"`
	CreatedAt      time.Time          `json:"created_at"`
	EditedAt       *time.Time         `json:"edited_at,omitempty"`
	ImportedAuthor string             `json:"imported_author,omitempty"`
}

func makeCommentView(comment store.CardComment) commentView {
	view := commentView{
		ID: comment.ID, Author: member{ID: comment.AuthorID, Username: comment.Author.Username},
		Body: comment.Body, Mentions: comment.Mentions, Images: make([]commentImageView, 0, len(comment.Images)),
		CreatedAt: comment.CreatedAt, EditedAt: comment.EditedAt, ImportedAuthor: comment.ImportedAuthor,
	}
	for _, file := range comment.Images {
		view.Images = append(view.Images, commentImageView{ID: file.ID, Filename: file.Filename})
	}
	return view
}

func withCommentDetails(db *gorm.DB) *gorm.DB {
	return db.Preload("Author", func(q *gorm.DB) *gorm.DB { return q.Select("id", "username") }).
		Preload("Images", func(q *gorm.DB) *gorm.DB {
			return q.Select("id", "card_comment_id", "filename").Order("id")
		})
}

func (a *API) commentCard(c fiber.Ctx) (uuid.UUID, uuid.UUID, error) {
	boardID, err := pathID(c, "boardId")
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	cardID, err := pathID(c, "cardId")
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	var card store.Card
	err = a.db.WithContext(c.Context()).Model(&store.Card{}).Select("cards.id").
		Joins("JOIN lists ON lists.id = cards.list_id").
		Joins("JOIN board_members ON board_members.board_id = lists.board_id").
		Where("cards.id = ? AND lists.board_id = ? AND board_members.user_id = ?", cardID, boardID, principal(c)).
		Take(&card).Error
	return boardID, cardID, err
}

func (a *API) listComments(c fiber.Ctx) error {
	_, cardID, err := a.commentCard(c)
	if err != nil {
		return err
	}
	db := a.db.WithContext(c.Context())
	query := db.Where("card_id = ?", cardID)
	if raw := c.Query("before"); raw != "" {
		before, err := uuid.Parse(raw)
		if err != nil || before == uuid.Nil {
			return badRequest("before must be a comment ID")
		}
		var anchor store.CardComment
		if err := db.Select("id", "created_at").Take(&anchor, "id = ? AND card_id = ?", before, cardID).Error; err != nil {
			return err
		}
		query = query.Where("(created_at, id) < (?, ?)", anchor.CreatedAt, anchor.ID)
	}
	var rows []store.CardComment
	if err := withCommentDetails(query).Order("created_at DESC, id DESC").Limit(commentPageSize + 1).Find(&rows).Error; err != nil {
		return err
	}
	page := struct {
		Comments      []commentView `json:"comments"`
		Before        *uuid.UUID    `json:"before,omitempty"`
		ImagesEnabled bool          `json:"images_enabled"`
	}{Comments: make([]commentView, 0, min(len(rows), commentPageSize)), ImagesEnabled: a.commentImages != nil}
	if len(rows) > commentPageSize {
		rows = rows[:commentPageSize]
		page.Before = &rows[len(rows)-1].ID
	}
	for _, row := range rows {
		page.Comments = append(page.Comments, makeCommentView(row))
	}
	return c.JSON(page)
}

func (a *API) createComment(c fiber.Ctx) error {
	boardID, cardID, err := a.commentCard(c)
	if err != nil {
		return err
	}
	mediaType, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	if err != nil || mediaType != "multipart/form-data" {
		return fiber.NewError(fiber.StatusUnsupportedMediaType, "expected multipart/form-data")
	}
	form, err := c.MultipartForm()
	if err != nil {
		return badRequest("invalid comment form")
	}
	var rawBody string
	if values := form.Value["body"]; len(values) == 1 {
		rawBody = values[0]
	} else if len(values) > 1 {
		return badRequest("send one comment body")
	}
	body, err := validateCommentBody(rawBody)
	if err != nil {
		return err
	}
	headers := form.File["images"]
	if body == "" && len(headers) == 0 {
		return badRequest("write a comment or attach an image")
	}
	if len(headers) > commentimages.MaxFiles {
		return badRequest("attach up to 3 images per comment")
	}
	if len(headers) > 0 && a.commentImages == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "comment image storage is not configured")
	}

	comment := store.CardComment{ID: uuid.New(), CardID: cardID, AuthorID: principal(c), Body: body, Mentions: []string{}}
	db := a.db.WithContext(c.Context())
	images := make([]imageUpload, 0, len(headers))
	for _, header := range headers {
		file, err := prepareImage(header)
		if err != nil {
			return err
		}
		file.meta.CardCommentID = comment.ID
		images = append(images, file)
	}
	keys := make([]string, 0, len(images))
	for _, file := range images {
		keys = append(keys, file.meta.ObjectKey)
	}
	if len(keys) > 0 {
		// Record cleanup before uploading so interrupted or rejected writes cannot strand S3 objects.
		jobs := make([]store.CommentImageGarbage, 0, len(keys))
		for _, key := range keys {
			jobs = append(jobs, store.CommentImageGarbage{ObjectKey: key, AvailableAt: time.Now().Add(15 * time.Minute)})
		}
		if err := db.Create(&jobs).Error; err != nil {
			return err
		}
	}
	for _, file := range images {
		if err := a.commentImages.Put(c.Context(), file.meta.ObjectKey, file.meta.ContentType, file.data); err != nil {
			return fiber.NewError(fiber.StatusBadGateway, "could not store the image; try again")
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		var author store.User
		if err := tx.Select("id", "username").Take(&author, "id = ?", comment.AuthorID).Error; err != nil {
			return err
		}
		comment.Author = &author
		recipients, err := resolveMentions(tx, boardID, &comment)
		if err != nil {
			return err
		}
		if err := tx.Omit("Author", "Images").Create(&comment).Error; err != nil {
			return err
		}
		if err := notify.RecordCommentMentions(tx, boardID, cardID, author.Username, recipients); err != nil {
			return err
		}
		for _, file := range images {
			comment.Images = append(comment.Images, file.meta)
		}
		if len(keys) == 0 {
			return nil
		}
		if err := tx.Create(&comment.Images).Error; err != nil {
			return err
		}
		return tx.Delete(&store.CommentImageGarbage{}, "object_key IN ?", keys).Error
	}); err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(makeCommentView(comment))
}

func validateCommentBody(raw string) (string, error) {
	body := strings.TrimSpace(raw)
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) || utf8.RuneCountInString(body) > 4000 {
		return "", badRequest("comment must be at most 4000 characters and cannot contain NUL")
	}
	return body, nil
}

func (a *API) editComment(c fiber.Ctx) error {
	boardID, cardID, err := a.commentCard(c)
	if err != nil {
		return err
	}
	commentID, err := pathID(c, "commentId")
	if err != nil {
		return err
	}
	var comment store.CardComment
	err = a.db.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := withCommentDetails(tx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Take(&comment, "id = ? AND card_id = ?", commentID, cardID).Error; err != nil {
			return err
		}
		if comment.AuthorID != principal(c) {
			return fiber.NewError(fiber.StatusForbidden, "only the author can edit this comment")
		}
		var input struct {
			Body *string `json:"body"`
		}
		if err := bind(c, &input); err != nil {
			return err
		}
		if input.Body == nil {
			return badRequest("comment body is required")
		}
		body, err := validateCommentBody(*input.Body)
		if err != nil {
			return err
		}
		if body == "" && len(comment.Images) == 0 {
			return badRequest("a comment without images cannot be empty")
		}
		if body == comment.Body {
			return nil
		}
		editedAt := time.Now().UTC()
		comment.Body, comment.EditedAt = body, &editedAt
		recipients, err := resolveMentions(tx, boardID, &comment)
		if err != nil {
			return err
		}
		if err := tx.Model(&comment).Select("body", "mentions", "edited_at").Updates(&comment).Error; err != nil {
			return err
		}
		return notify.RecordCommentMentions(tx, boardID, cardID, comment.Author.Username, recipients)
	})
	if err != nil {
		return err
	}
	return c.JSON(makeCommentView(comment))
}

func resolveMentions(db *gorm.DB, boardID uuid.UUID, comment *store.CardComment) ([]uuid.UUID, error) {
	previous := comment.Mentions
	comment.Mentions = []string{}
	seen := make(map[string]bool)
	var names []string
	for _, match := range mentionPattern.FindAllStringSubmatch(comment.Body, -1) {
		name := strings.ToLower(match[1])
		if !seen[name] && usernamePattern.MatchString(name) {
			seen[name] = true
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	var mentions []member
	if err := db.Model(&store.User{}).Select("users.id, users.username").
		Joins("JOIN board_members ON board_members.user_id = users.id").
		Where("board_members.board_id = ? AND users.username IN ?", boardID, names).
		Order("users.username").Find(&mentions).Error; err != nil {
		return nil, err
	}
	var recipients []uuid.UUID
	for _, mention := range mentions {
		comment.Mentions = append(comment.Mentions, mention.Username)
		if !slices.Contains(previous, mention.Username) {
			recipients = append(recipients, mention.ID)
		}
	}
	return recipients, nil
}

type imageUpload struct {
	meta store.CardCommentImage
	data []byte
}

func prepareImage(header *multipart.FileHeader) (imageUpload, error) {
	var upload imageUpload
	if header.Size > commentimages.MaxFileSize {
		return upload, fiber.NewError(fiber.StatusRequestEntityTooLarge, "each image must be 4 MiB or smaller")
	}
	file, err := header.Open()
	if err != nil {
		return upload, badRequest("could not read attached image")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, commentimages.MaxFileSize+1))
	if err != nil {
		return upload, badRequest("could not read attached image")
	}
	if len(data) > commentimages.MaxFileSize {
		return upload, fiber.NewError(fiber.StatusRequestEntityTooLarge, "each image must be 4 MiB or smaller")
	}
	config, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (kind != "png" && kind != "jpeg" && kind != "gif") {
		return upload, badRequest("attach PNG, JPEG or GIF images only")
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width) > 16000000/int64(config.Height) {
		return upload, badRequest("images must not exceed 16 megapixels")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return upload, badRequest("attached image is invalid")
	}
	name := path.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "Image"
	}
	runes := []rune(name)
	id := uuid.New()
	upload.meta = store.CardCommentImage{
		ID: id, ObjectKey: "card-comments/" + id.String(), Filename: string(runes[:min(len(runes), 120)]),
		ContentType: "image/" + kind, ByteSize: len(data),
	}
	upload.data = data
	return upload, nil
}

func (a *API) getCommentImage(c fiber.Ctx) error {
	_, cardID, err := a.commentCard(c)
	if err != nil {
		return err
	}
	commentID, err := pathID(c, "commentId")
	if err != nil {
		return err
	}
	imageID, err := pathID(c, "imageId")
	if err != nil {
		return err
	}
	var file store.CardCommentImage
	err = a.db.WithContext(c.Context()).Model(&store.CardCommentImage{}).
		Joins("JOIN card_comments ON card_comments.id = card_comment_images.card_comment_id").
		Where("card_comment_images.id = ? AND card_comments.id = ? AND card_comments.card_id = ?", imageID, commentID, cardID).
		Take(&file).Error
	if err != nil {
		return err
	}
	if a.commentImages == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "comment image storage is not configured")
	}
	data, err := a.commentImages.Get(c.Context(), file.ObjectKey, file.ByteSize)
	if err != nil {
		return fiber.NewError(fiber.StatusBadGateway, "could not load the image")
	}
	if len(data) != file.ByteSize {
		return errors.New("comment image size does not match stored metadata")
	}
	c.Set(fiber.HeaderContentType, file.ContentType)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cross-Origin-Resource-Policy", "same-origin")
	return c.Send(data)
}
