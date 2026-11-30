package api

import (
	"encoding/json"
	"testing"
	"time"

	"trello.local/backend/internal/notify"
)

func TestTrelloImport(t *testing.T) {
	app, _, _ := integrationRoutes(t)
	importerID, importer := registerUser(t, app, "trello-importer")
	assigneeID, assignee := registerUser(t, app, "trello-assignee")
	_, outsider := registerUser(t, app, "trello-outsider")
	raw := json.RawMessage(`{
		"id":"source","name":"Imported board","members":[{"id":"alice","username":"source-alice"}],
		"lists":[{"id":"archive","name":"Done","closed":true,"pos":20},{"id":"todo","name":"Todo","pos":10}],
		"cards":[
			{"id":"older","idList":"todo","name":"Older","pos":20},
			{"id":"active","idList":"todo","name":"Active","pos":10,"desc":"Some details","idMembers":["unmapped","alice"],
			 "due":"2026-10-29T10:00:00Z","attachments":[{"name":"Document","url":"https://example.test/document"},
			 {"name":"Invalid link","url":"javascript:alert(1)"}]},
			{"id":"done","idList":"archive","name":"Finished","closed":true,"pos":10}
		],
		"actions":[{"type":"commentCard","date":"2026-10-28T10:00:00Z","idMemberCreator":"alice",
			"data":{"card":{"id":"active"},"text":"**Imported text**"}}],
		"ignoredTrelloField":true
	}`)
	payload := trelloInput{Board: raw}
	const endpoint = "/api/import/trello"
	expect(t, app, 401, "POST", endpoint, nil, payload, nil)
	expect(t, app, 400, "POST", endpoint+"/preview", importer, trelloInput{Board: json.RawMessage(`{}`)}, nil)
	var preview trelloPreview
	expect(t, app, 200, "POST", endpoint+"/preview", importer, payload, &preview)
	if preview.Name != "Imported board" || preview.Lists != 2 || preview.Cards != 3 || preview.Comments != 1 ||
		preview.Attachments != 1 || preview.SkippedLinks != 1 || len(preview.Members) != 2 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	payload.MemberMap = map[string]string{"alice": "does-not-exist"}
	expect(t, app, 400, "POST", endpoint, importer, payload, nil)
	var boards []boardView
	expect(t, app, 200, "GET", "/api/boards", importer, nil, &boards)
	if len(boards) != 0 {
		t.Fatal("preview or failed import created a board")
	}
	payload.MemberMap["alice"] = "trello-assignee"
	var board boardView
	expect(t, app, 201, "POST", endpoint, importer, payload, &board)
	boardPath := "/api/boards/" + board.ID.String()
	expect(t, app, 404, "GET", boardPath, outsider, nil, nil)
	expect(t, app, 200, "GET", boardPath, assignee, nil, &board)
	if board.OwnerID != importerID || len(board.Members) != 2 || len(board.Lists) != 2 ||
		board.Lists[0].Title != "Todo" || board.Lists[1].Title != "[Archived] Done" ||
		len(board.Lists[0].Cards) != 2 || len(board.Lists[1].Cards) != 1 || board.Lists[1].Cards[0].Title != "[Archived] Finished" {
		t.Fatalf("unexpected imported board: %+v", board)
	}
	active, older := board.Lists[0].Cards[0], board.Lists[0].Cards[1]
	if active.Title != "Active" || active.Description != "Some details" || active.DueDate == nil ||
		!active.DueDate.Equal(time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)) || active.AssigneeID != assigneeID ||
		older.Title != "Older" || older.AssigneeID != importerID ||
		len(active.AttachmentLinks) != 1 || active.AttachmentLinks[0].URL != "https://example.test/document" {
		t.Fatalf("unexpected imported cards: %+v, %+v", active, older)
	}
	var inbox notificationPage
	expect(t, app, 200, "GET", "/api/notifications", assignee, nil, &inbox)
	if inbox.Unseen != 2 || len(inbox.Notifications) != 2 ||
		inbox.Notifications[0].Event != notify.EventAssignment || inbox.Notifications[1].Event != notify.EventBoardSubscription {
		t.Fatalf("unexpected inbox for mapped member: %+v", inbox)
	}
	var thread struct{ Comments []commentView }
	expect(t, app, 200, "GET", boardPath+"/cards/"+active.ID.String()+"/comments", assignee, nil, &thread)
	if len(thread.Comments) != 1 || thread.Comments[0].ImportedAuthor != "source-alice" ||
		thread.Comments[0].Author.ID != importerID || thread.Comments[0].Body != "**Imported text**" ||
		!thread.Comments[0].CreatedAt.Equal(time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected imported comments: %+v", thread.Comments)
	}
}
