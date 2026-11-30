package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/mymmrac/telego"
	"gorm.io/gorm"

	"trello.local/backend/internal/notify"
	"trello.local/backend/internal/store"
)

func TestNotificationInbox(t *testing.T) {
	app, _, _ := integrationRoutes(t)
	ownerID, owner := registerUser(t, app, "inbox-owner")
	guestID, guest := registerUser(t, app, "inbox-guest")
	_, outsider := registerUser(t, app, "inbox-outsider")
	const inbox = "/api/notifications"
	expect(t, app, 401, "GET", inbox, nil, nil, nil)

	var board store.Board
	var list store.List
	var card store.Card
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Inbox board"}, &board)
	base := "/api/boards/" + board.ID.String()
	for _, status := range []int{201, 409} {
		expect(t, app, status, "POST", base+"/members", owner, fiber.Map{"username": "inbox-guest"}, nil)
	}
	expect(t, app, 201, "POST", base+"/lists", owner, fiber.Map{"title": "List"}, &list)
	cards := base + "/lists/" + list.ID.String() + "/cards"
	expect(t, app, 201, "POST", cards, owner, fiber.Map{"title": "Task", "assignee_id": ownerID}, &card)
	cardPath := cards + "/" + card.ID.String()
	for range 2 {
		expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"assignee_id": guestID}, nil)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("body", "Hi @Inbox-Guest, @inbox-guest and @inbox-outsider."); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	comments := base + "/cards/" + card.ID.String() + "/comments"
	req := httptest.NewRequest("POST", comments, &body)
	req.AddCookie(owner)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Origin", testOrigin)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var comment commentView
	if err := json.NewDecoder(resp.Body).Decode(&comment); err != nil || resp.StatusCode != 201 {
		t.Fatalf("comment POST returned %d: %v", resp.StatusCode, err)
	}
	commentPath := comments + "/" + comment.ID.String()
	expect(t, app, 200, "PATCH", commentPath, owner, fiber.Map{"body": "Still @inbox-guest."}, nil)
	expect(t, app, 200, "PATCH", commentPath, owner, fiber.Map{"body": "Now also @inbox-owner."}, nil)

	var page notificationPage
	expect(t, app, 200, "GET", inbox, guest, nil, &page)
	if page.Unseen != 3 || len(page.Notifications) != 3 ||
		page.Notifications[0].Event != notify.EventCommentMention || page.Notifications[0].SenderName != "inbox-owner" ||
		page.Notifications[1].Event != notify.EventAssignment ||
		page.Notifications[2].Event != notify.EventBoardSubscription {
		t.Fatalf("unexpected guest inbox: %+v", page)
	}
	mention := page.Notifications[0]
	if mention.BoardID != board.ID || mention.CardID == nil || *mention.CardID != card.ID {
		t.Fatalf("unexpected notification target: %+v", mention)
	}
	expect(t, app, 200, "GET", inbox, owner, nil, &page)
	if page.Unseen != 2 || page.Notifications[0].Event != notify.EventCommentMention {
		t.Fatalf("new mention on edit did not notify the owner: %+v", page)
	}
	expect(t, app, 200, "GET", inbox, outsider, nil, &page)
	if page.Unseen != 0 || len(page.Notifications) != 0 {
		t.Fatalf("outsider received a notification: %+v", page)
	}
	seenPath := inbox + "/" + mention.ID.String()
	expect(t, app, 404, "PATCH", seenPath, owner, fiber.Map{"seen": true}, nil)
	expect(t, app, 400, "PATCH", seenPath, guest, fiber.Map{"seen": nil}, nil)
	for _, seen := range []bool{true, false} {
		expect(t, app, 204, "PATCH", seenPath, guest, fiber.Map{"seen": seen}, nil)
		expect(t, app, 200, "GET", inbox, guest, nil, &page)
		if page.Notifications[0].Seen != seen || (seen && page.Unseen != 2) || (!seen && page.Unseen != 3) {
			t.Fatalf("seen toggle was not persisted: %+v", page)
		}
	}
}

func TestNotificationEventsAndPreferences(t *testing.T) {
	app, db, cache := integrationRoutes(t)
	ownerID, owner := registerUser(t, app, "alert-owner")
	memberID, member := registerUser(t, app, "alert-member")
	_, outsider := registerUser(t, app, "alert-outsider")
	const settings = "/api/settings/notifications"
	expect(t, app, 401, "GET", settings, nil, nil, nil)
	expect(t, app, 400, "PATCH", settings, member, fiber.Map{"email_enabled": nil}, nil)
	expect(t, app, 409, "PATCH", settings, member, fiber.Map{"telegram_chat_alerts": true}, nil)
	for _, cookie := range []*http.Cookie{owner, member, outsider} {
		var preferences notificationSettings
		expect(t, app, 200, "PATCH", settings, cookie, fiber.Map{"email_enabled": true, "email_chat_alerts": true}, &preferences)
		if !preferences.EmailEnabled || !preferences.EmailChatAlerts {
			t.Fatalf("preferences were not saved: %+v", preferences)
		}
	}
	var board store.Board
	var list store.List
	var card store.Card
	expect(t, app, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Alert board"}, &board)
	base := "/api/boards/" + board.ID.String()
	expect(t, app, 201, "POST", base+"/members", owner, fiber.Map{"username": "alert-member"}, nil)
	expect(t, app, 201, "POST", base+"/lists", owner, fiber.Map{"title": "List"}, &list)
	cards := base + "/lists/" + list.ID.String() + "/cards"
	expect(t, app, 201, "POST", cards, owner, fiber.Map{"title": "Initial card", "assignee_id": memberID}, &card)
	cardPath := cards + "/" + card.ID.String()
	expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"title": "Renamed card", "assignee_id": memberID}, nil)
	expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"assignee_id": ownerID}, nil)
	expect(t, app, 200, "PATCH", settings, member, fiber.Map{"email_enabled": false}, nil)
	expect(t, app, 200, "PATCH", cardPath, owner, fiber.Map{"assignee_id": memberID}, nil)
	a, err := New(db, cache, "integration-tests-use-their-own-secret", testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.CloseChat)
	for _, sender := range []chatIdentity{
		{session: session{userID: ownerID}, boardID: board.ID, username: "alert-owner"},
		{session: session{userID: memberID}, boardID: board.ID, username: "alert-member"},
	} {
		if _, err := a.saveChat(t.Context(), sender, "private message"); err != nil {
			t.Fatal(err)
		}
	}
	var jobs []store.Notification
	if err := db.Where("board_id = ?", board.ID).Order("created_at").Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 || jobs[0].UserID != memberID || jobs[0].CardTitle != "Initial card" ||
		jobs[1].UserID != ownerID || jobs[1].CardTitle != "Renamed card" ||
		jobs[2].UserID != ownerID || jobs[2].Event != notify.EventChat || jobs[2].SenderName != "alert-member" {
		t.Fatalf("unexpected notification jobs: %+v", jobs)
	}
	for _, job := range jobs {
		if job.Channel != notify.ChannelEmail || job.Status != "pending" || job.BoardTitle != board.Title {
			t.Fatalf("unexpected notification payload: %+v", job)
		}
	}
}

func TestTelegramVerificationAndDelivery(t *testing.T) {
	_, db, cache := integrationRoutes(t)
	var update atomic.Pointer[telego.Update]
	var sequence, tests atomic.Int32
	var firstSend atomic.Int64
	var retryTooSoon atomic.Bool
	botID := int64(time.Now().UnixNano() >> 10)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path.Base(r.URL.Path) {
		case "getMe":
			fmt.Fprintf(w, `{"ok":true,"result":{"id":%d,"is_bot":true,"first_name":"Mock","username":"workspace_test_bot"}}`, botID)
		case "getUpdates":
			var updates []telego.Update
			if next := update.Swap(nil); next != nil {
				updates = append(updates, *next)
			} else {
				updates = []telego.Update{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": updates})
		case "sendMessage":
			var body struct {
				ChatID int64  `json:"chat_id"`
				Text   string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("invalid Telegram sendMessage body: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			if strings.Contains(body.Text, "Bello test notification") {
				if body.ChatID != 4591 {
					t.Error("test notification went to the wrong Telegram chat")
				}
				if tests.Add(1) == 1 {
					firstSend.Store(time.Now().UnixNano())
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":2}}`)
					return
				}
				if time.Since(time.Unix(0, firstSend.Load())) < 2*time.Second {
					retryTooSoon.Store(true)
				}
			}
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":4591,"type":"private"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mock.Close)
	bot, err := notify.NewTelegramClient("123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", telego.WithAPIServer(mock.URL))
	if err != nil {
		t.Fatal(err)
	}
	service := notify.New(db, cache, testOrigin, nil, bot)
	service.Start(t.Context())
	t.Cleanup(func() { service.Stop(); service.Wait() })
	a, err := New(db, cache, "integration-tests-use-their-own-secret", testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.CloseChat)
	a.SetNotifications(service)
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler, JSONDecoder: DecodeJSON})
	a.Register(app)
	ownerID, owner := registerUser(t, app, "telegram-owner")
	otherID, other := registerUser(t, app, "telegram-other")
	const settings = "/api/settings/notifications"
	const links = "/api/settings/telegram/link"
	const testPath = "/api/settings/telegram/test"
	eventually(t, func() bool { return service.TelegramUsername() != "" })
	expect(t, app, 409, "POST", testPath, owner, nil, nil)
	linkToken := func(cookie *http.Cookie) string {
		t.Helper()
		var link struct{ URL string }
		expect(t, app, 201, "POST", links, cookie, nil, &link)
		parsed, err := url.Parse(link.URL)
		if err != nil || parsed.Host != "t.me" || parsed.Scheme != "https" || parsed.Query().Get("start") == "" {
			t.Fatal("expected a Telegram deep link")
		}
		return parsed.Query().Get("start")
	}
	sendStart := func(token, chatType string, chatID, fromID int64) {
		t.Helper()
		id := int(sequence.Add(1))
		update.Store(&telego.Update{UpdateID: id, Message: &telego.Message{
			Chat: telego.Chat{ID: chatID, Type: chatType}, From: &telego.User{ID: fromID, Username: "verified_test"},
			Text: "/start " + token,
		}})
		offset := fmt.Sprintf("trello:notifications:telegram:%d:offset", botID)
		eventually(t, func() bool { return cache.Get(t.Context(), offset).Val() == fmt.Sprint(id+1) })
	}
	status := func(cookie *http.Cookie) notificationSettings {
		t.Helper()
		var data notificationSettings
		expect(t, app, 200, "GET", settings, cookie, nil, &data)
		return data
	}
	token := linkToken(owner)
	sendStart(token, telego.ChatTypeGroup, 4591, 4591)
	sendStart(token, telego.ChatTypePrivate, 4591, 4592)
	if status(owner).TelegramLinked {
		t.Fatal("non-private or mismatched Telegram sender linked an account")
	}
	sendStart(token, telego.ChatTypePrivate, 4591, 4591)
	if data := status(owner); !data.TelegramLinked || data.TelegramUsername != "verified_test" {
		t.Fatalf("verified Telegram chat not linked: %+v", data)
	}
	expect(t, app, 409, "POST", links, owner, nil, nil)
	duplicate := linkToken(other)
	sendStart(duplicate, telego.ChatTypePrivate, 4591, 4591)
	if status(other).TelegramLinked {
		t.Fatal("Telegram chat was linked to two accounts")
	}
	if err := db.Model(&store.User{}).Where("id = ?", otherID).
		UpdateColumn("telegram_link_expires", gorm.Expr("clock_timestamp() - interval '1 second'")).Error; err != nil {
		t.Fatal(err)
	}
	sendStart(duplicate, telego.ChatTypePrivate, 4593, 4593)
	if status(other).TelegramLinked {
		t.Fatal("expired Telegram link was accepted")
	}
	var job store.Notification
	expect(t, app, 202, "POST", testPath, owner, nil, &job)
	expect(t, app, 429, "POST", testPath, owner, nil, nil)
	eventually(t, func() bool {
		return db.Take(&job, "id = ?", job.ID).Error == nil && job.Status == "delivered"
	})
	if job.Attempts != 2 || tests.Load() != 2 || retryTooSoon.Load() {
		t.Fatalf("Telegram retry did not honor rate limit: %d attempts, %d requests", job.Attempts, tests.Load())
	}
	expect(t, app, 200, "PATCH", settings, owner, fiber.Map{"telegram_chat_alerts": true}, nil)
	expect(t, app, 204, "DELETE", links, owner, nil, nil)
	sendStart(token, telego.ChatTypePrivate, 4591, 4591)
	if data := status(owner); data.TelegramLinked || data.TelegramChatAlerts {
		t.Fatal("unlink did not clear the destination or invalidate the token")
	}
	sendStart(linkToken(owner), telego.ChatTypePrivate, 4594, 4594)
	oldChat, staleLease := int64(4591), uuid.New()
	abandoned := store.Notification{
		UserID: ownerID, Event: notify.EventTelegramTest, Channel: notify.ChannelTelegram,
		TelegramChatID: &oldChat, Lease: &staleLease, Status: "sending", Attempts: 1,
		AvailableAt: time.Now().Add(-time.Minute),
	}
	if err := db.Create(&abandoned).Error; err != nil {
		t.Fatal(err)
	}
	var recovered store.Notification
	eventually(t, func() bool {
		recovered = store.Notification{}
		return db.Take(&recovered, "id = ?", abandoned.ID).Error == nil && recovered.Status == "canceled"
	})
	if recovered.Attempts != 2 || recovered.Lease != nil || recovered.LastError != "Telegram destination changed" || tests.Load() != 2 {
		t.Fatalf("unexpected recovery: attempts=%d, lease=%v, reason=%q, test sends=%d",
			recovered.Attempts, recovered.Lease, recovered.LastError, tests.Load())
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition was not met within ten seconds")
}
