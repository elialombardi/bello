package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"trello.local/backend/internal/commentimages"
	"trello.local/backend/internal/store"
)

func TestCardCommentsAndImages(t *testing.T) {
	files, err := commentimages.OpenFilesystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, db, _ := integrationRoutes(t, func(a *API) { a.SetCommentImages(files) })
	ownerID, owner := registerUser(t, app, "comment-owner")
	_, guest := registerUser(t, app, "comment-guest")
	_, outsider := registerUser(t, app, "comment-outsider")
	var board store.Board
	var source, target store.List
	var card store.Card
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Comments"}, &board)
	boardPath := "/api/boards/" + board.ID.String()
	expect(t, app, 201, "POST", boardPath+"/members", owner, fiber.Map{"username": "comment-guest"}, nil)
	expect(t, app, 201, "POST", boardPath+"/lists", owner, fiber.Map{"title": "Source"}, &source)
	expect(t, app, 201, "POST", boardPath+"/lists", owner, fiber.Map{"title": "Target"}, &target)
	cards := boardPath + "/lists/" + source.ID.String() + "/cards"
	expect(t, app, 201, "POST", cards, owner, fiber.Map{"title": "Card", "assignee_id": ownerID}, &card)
	endpoint := boardPath + "/cards/" + card.ID.String() + "/comments"

	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	post := func(status int, session *http.Cookie, origin, text string, imageBytes []byte) *http.Response {
		t.Helper()
		var data bytes.Buffer
		writer := multipart.NewWriter(&data)
		if err := writer.WriteField("body", text); err != nil {
			t.Fatal(err)
		}
		if imageBytes != nil {
			part, err := writer.CreateFormFile("images", "screenshot.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(imageBytes); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", endpoint, &data)
		req.AddCookie(session)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Origin", origin)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != status {
			message, _ := io.ReadAll(resp.Body)
			t.Fatalf("comment POST returned %d, want %d: %s", resp.StatusCode, status, message)
		}
		return resp
	}

	post(404, outsider, testOrigin, "private", pngData.Bytes())
	post(403, guest, "https://other.example.test", "wrong origin", nil)
	post(400, guest, testOrigin, "", nil)
	post(400, guest, testOrigin, "", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"))
	var created, imageOnly commentView
	resp := post(201, guest, testOrigin, "Hi @Comment-Owner, not @comment-outsider or test@comment-guest.", pngData.Bytes())
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Author.Username != "comment-guest" || len(created.Mentions) != 1 || created.Mentions[0] != "comment-owner" ||
		len(created.Images) != 1 || created.Images[0].Filename != "screenshot.png" {
		t.Fatalf("unexpected comment: %+v", created)
	}
	resp = post(201, owner, testOrigin, "", pngData.Bytes())
	if err := json.NewDecoder(resp.Body).Decode(&imageOnly); err != nil {
		t.Fatal(err)
	}
	editURL := endpoint + "/" + created.ID.String()
	change := fiber.Map{"body": "**Updated** comment"}
	if err := db.Model(&store.User{}).Where("id = ?", ownerID).Update("role", store.RoleAdministrator).Error; err != nil {
		t.Fatal(err)
	}
	expect(t, app, 401, "PATCH", editURL, nil, change, nil)
	expect(t, app, 404, "PATCH", editURL, outsider, change, nil)
	expect(t, app, 403, "PATCH", editURL, owner, change, nil)
	expect(t, app, 400, "PATCH", editURL, guest, fiber.Map{}, nil)
	expect(t, app, 400, "PATCH", editURL, guest, fiber.Map{"body": strings.Repeat("x", 4001)}, nil)
	var edited commentView
	expect(t, app, 200, "PATCH", editURL, guest, change, &edited)
	if edited.Body != "**Updated** comment" || edited.EditedAt == nil || !edited.CreatedAt.Equal(created.CreatedAt) ||
		edited.Author != created.Author || len(edited.Mentions) != 0 || len(edited.Images) != 1 || edited.Images[0] != created.Images[0] {
		t.Fatalf("unexpected edited comment: %+v", edited)
	}
	url := endpoint + "/" + created.ID.String() + "/images/" + created.Images[0].ID.String()
	expect(t, app, 404, "GET", endpoint, outsider, nil, nil)
	expect(t, app, 404, "GET", url, outsider, nil, nil)
	expect(t, app, 404, "GET", endpoint+"/"+imageOnly.ID.String()+"/images/"+created.Images[0].ID.String(), owner, nil, nil)

	expect(t, app, 200, "PATCH", cards+"/"+card.ID.String(), owner, fiber.Map{"list_id": target.ID}, nil)
	var page struct {
		Comments []commentView
	}
	expect(t, app, 200, "GET", endpoint, guest, nil, &page)
	if len(page.Comments) != 2 || page.Comments[0].ID != imageOnly.ID || page.Comments[1].ID != created.ID ||
		page.Comments[1].Body != edited.Body || page.Comments[1].EditedAt == nil || len(page.Comments[1].Mentions) != 0 {
		t.Fatalf("thread was not preserved after moving the card: %+v", page)
	}
	var cleared commentView
	expect(t, app, 200, "PATCH", editURL, guest, fiber.Map{"body": " "}, &cleared)
	if cleared.Body != "" || len(cleared.Images) != 1 {
		t.Fatalf("clearing text must preserve attachments: %+v", cleared)
	}
	img, err := request(app, "GET", url, "", guest, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(img.Body)
	_ = img.Body.Close()
	if err != nil || img.StatusCode != 200 || img.Header.Get("Content-Type") != "image/png" ||
		!bytes.Equal(data, pngData.Bytes()) || img.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("authorized read did not return the original image with safe headers")
	}

	var jobs int64
	if err := db.Model(&store.CommentImageGarbage{}).Count(&jobs).Error; err != nil || jobs != 0 {
		t.Fatalf("committed images should not be queued for cleanup: %d (%v)", jobs, err)
	}
	expect(t, app, 204, "DELETE", boardPath+"/lists/"+target.ID.String()+"/cards/"+card.ID.String(), owner, nil, nil)
	expect(t, app, 404, "GET", url, guest, nil, nil)
	if err := db.Model(&store.CommentImageGarbage{}).Count(&jobs).Error; err != nil || jobs != 2 {
		t.Fatalf("card deletion did not schedule image cleanup: %d (%v)", jobs, err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); commentimages.Cleanup(ctx, db, files) }()
	defer func() { stop(); <-done }()
	eventually(t, func() bool { return db.Model(&store.CommentImageGarbage{}).Count(&jobs).Error == nil && jobs == 0 })
	if _, err := files.Get(t.Context(), "card-comments/"+created.Images[0].ID.String(), pngData.Len()); err == nil {
		t.Fatal("cleaned image remains on disk")
	}
}

func TestCardCommentPagination(t *testing.T) {
	app, db, _ := integrationRoutes(t)
	user, cookie := registerUser(t, app, "comment-reader")
	var board store.Board
	var list store.List
	var card store.Card
	expect(t, app, 201, "POST", "/api/boards", cookie, fiber.Map{"title": "Board"}, &board)
	base := "/api/boards/" + board.ID.String()
	expect(t, app, 201, "POST", base+"/lists", cookie, fiber.Map{"title": "List"}, &list)
	expect(t, app, 201, "POST", base+"/lists/"+list.ID.String()+"/cards", cookie, fiber.Map{"title": "Card", "assignee_id": user}, &card)
	rows := make([]store.CardComment, commentPageSize+1)
	for i := range rows {
		rows[i] = store.CardComment{CardID: card.ID, AuthorID: user, Body: "Comment", Mentions: []string{}}
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	var page struct {
		Comments []commentView
		Before   *uuid.UUID
	}
	url := base + "/cards/" + card.ID.String() + "/comments"
	expect(t, app, 400, "PATCH", url+"/"+rows[0].ID.String(), cookie, fiber.Map{"body": ""}, nil)
	expect(t, app, 200, "GET", url, cookie, nil, &page)
	if len(page.Comments) != commentPageSize || page.Before == nil || *page.Before != page.Comments[commentPageSize-1].ID {
		t.Fatalf("unexpected first comment page: %d results, cursor %v", len(page.Comments), page.Before)
	}
	before := page.Before.String()
	seen := map[uuid.UUID]bool{}
	for _, comment := range page.Comments {
		seen[comment.ID] = true
	}
	page.Comments, page.Before = nil, nil
	expect(t, app, 200, "GET", url+"?before="+before, cookie, nil, &page)
	if len(page.Comments) != 1 || seen[page.Comments[0].ID] || page.Before != nil {
		t.Fatal("comment pagination duplicated or omitted a comment")
	}
}
