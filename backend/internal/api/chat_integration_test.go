package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	clientws "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

type runningChat struct {
	api  *API
	app  *fiber.App
	addr string
	stop context.CancelFunc
}

func startTestChat(t *testing.T, db *gorm.DB, cache *redis.Client) runningChat {
	t.Helper()
	routes, err := New(db, cache, "integration-tests-use-their-own-secret", testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	if err := routes.StartChat(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(routes.CloseChat)
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler, JSONDecoder: DecodeJSON})
	routes.Register(app)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- app.Listener(listener, fiber.ListenConfig{
			DisableStartupMessage: true, GracefulContext: ctx, ShutdownTimeout: 3 * time.Second,
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			_ = listener.Close()
			t.Error("chat server did not stop")
		}
	})
	return runningChat{api: routes, app: app, addr: listener.Addr().String(), stop: cancel}
}

func dialChat(server runningChat, board uuid.UUID, origin string, cookie *http.Cookie) (*clientws.Conn, *http.Response, error) {
	headers := make(http.Header)
	if origin != "" {
		headers.Set("Origin", origin)
	}
	if cookie != nil {
		headers.Set("Cookie", cookie.String())
	}
	dialer := clientws.Dialer{HandshakeTimeout: 3 * time.Second}
	return dialer.Dial("ws://"+server.addr+"/ws/chat/"+board.String(), headers)
}

func openTestChat(t *testing.T, server runningChat, board uuid.UUID, cookie *http.Cookie) *clientws.Conn {
	t.Helper()
	conn, response, err := dialChat(server, board, testOrigin, cookie)
	if response != nil {
		defer response.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if ready := readChatFrame[chatControl](t, conn); ready.Type != "ready" {
		t.Fatalf("first socket frame = %+v, want ready", ready)
	}
	return conn
}

func readChatFrame[T any](t *testing.T, conn *clientws.Conn) T {
	t.Helper()
	var frame T
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestChatAcrossInstances(t *testing.T) {
	bootstrap, db, cache := integrationRoutes(t)
	ownerID, owner := registerUser(t, bootstrap, "chat-owner")
	memberID, invited := registerUser(t, bootstrap, "chat-member")
	_, outsider := registerUser(t, bootstrap, "chat-stranger")
	var board, other store.Board
	expect(t, bootstrap, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Active chat"}, &board)
	expect(t, bootstrap, 201, "POST", "/api/boards", owner, fiber.Map{"title": "Separate chat"}, &other)
	expect(t, bootstrap, 201, "POST", "/api/boards/"+board.ID.String()+"/members", owner, fiber.Map{"username": "chat-member"}, nil)

	first := startTestChat(t, db, cache)
	second := startTestChat(t, db, cache)
	historyPath := "/api/boards/" + board.ID.String() + "/chat/messages"
	expect(t, first.app, 426, "GET", "/ws/chat/"+board.ID.String(), owner, nil, nil)
	for _, tc := range []struct {
		origin string
		cookie *http.Cookie
		status int
	}{
		{testOrigin, nil, 401},
		{"https://untrusted.test", owner, 403},
		{"", owner, 403},
		{testOrigin, outsider, 404},
	} {
		conn, response, err := dialChat(first, board.ID, tc.origin, tc.cookie)
		if conn != nil {
			_ = conn.Close()
		}
		if response != nil {
			response.Body.Close()
		}
		if err == nil || response == nil || response.StatusCode != tc.status {
			t.Fatalf("handshake returned %v, %v; want %d", response, err, tc.status)
		}
	}

	ownerConn := openTestChat(t, first, board.ID, owner)
	memberConn := openTestChat(t, second, board.ID, invited)
	otherConn := openTestChat(t, second, other.ID, owner)
	if err := ownerConn.WriteJSON(fiber.Map{"message": "forged", "userId": memberID}); err != nil {
		t.Fatal(err)
	}
	if rejected := readChatFrame[chatControl](t, ownerConn); rejected.Type != "error" {
		t.Fatalf("spoofed payload not rejected: %+v", rejected)
	}
	if err := ownerConn.WriteJSON(chatRequest{Message: "  Hello from instance one!  ", RequestID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
	ack := readChatFrame[chatControl](t, ownerConn)
	if ack.Type != "sent" || ack.RequestID != "owner-1" || ack.Event == nil {
		t.Fatalf("invalid acknowledgement: %+v", ack)
	}
	event := readChatFrame[chatMessage](t, memberConn)
	if event.ID != ack.Event.ID || event.ID == uuid.Nil || event.Sequence != 1 || event.BoardID != board.ID ||
		event.UserID != ownerID || event.Username != "chat-owner" || event.Message != "Hello from instance one!" || event.Timestamp.IsZero() {
		t.Fatalf("invalid cross-instance event: %+v", event)
	}
	var persisted store.ChatMessage
	if err := db.Where("id = ?", event.ID).Take(&persisted).Error; err != nil || persisted.Message != event.Message {
		t.Fatalf("broadcast was not persisted: %+v, %v", persisted, err)
	}
	if delivered := readChatFrame[chatMessage](t, ownerConn); delivered.ID != event.ID {
		t.Fatalf("sender missed the live broadcast: %+v", delivered)
	}

	if err := memberConn.WriteJSON(chatRequest{Message: "Hello back!"}); err != nil {
		t.Fatal(err)
	}
	reply := readChatFrame[chatMessage](t, ownerConn)
	if reply.Sequence != 2 || reply.UserID != memberID || reply.Message != "Hello back!" {
		t.Fatalf("other instance did not deliver the reply: %+v", reply)
	}

	_ = otherConn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := otherConn.ReadMessage(); err == nil {
		t.Fatal("another board received an unrelated chat message")
	} else {
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("isolated connection unexpectedly broke: %v", err)
		}
	}

	var history []chatMessage
	expect(t, second.app, 200, "GET", historyPath, invited, nil, &history)
	if len(history) != 2 || history[0].ID != event.ID || history[1].ID != reply.ID {
		t.Fatalf("invalid history: %+v", history)
	}
	expect(t, second.app, 404, "GET", historyPath, outsider, nil, nil)
	identity := chatIdentity{session: session{userID: ownerID}, username: "chat-owner", boardID: board.ID}
	for i := 3; i <= chatHistoryLimit+2; i++ {
		message, err := first.api.saveChat(t.Context(), identity, fmt.Sprintf("history %d", i))
		if err != nil {
			t.Fatal(err)
		}
		if err := first.api.publishChat(t.Context(), message); err != nil {
			t.Fatal(err)
		}
	}
	revision := int64(chatHistoryLimit + 2)
	historyKey := chatHistoryKey(board.ID, revision)
	if cached, ok := second.api.cachedChatHistory(t.Context(), board.ID, revision); !ok || len(cached) != 50 ||
		cached[0].Sequence != 3 || cached[49].Sequence != revision {
		t.Fatalf("chat cache does not hold the newest 50 messages: length=%d cache hit=%t", len(cached), ok)
	}
	if err := cache.Del(t.Context(), historyKey).Err(); err != nil {
		t.Fatal(err)
	}

	first.stop()
	_ = ownerConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, err := ownerConn.ReadMessage(); err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				t.Fatal("backend shutdown did not close its chat connection")
			}
			break
		}
	}
	expect(t, second.app, 200, "GET", historyPath, owner, nil, &history)
	if len(history) != 50 || history[0].Sequence != 3 || history[49].Sequence != revision {
		t.Fatalf("PostgreSQL recovery returned incorrect history: len=%d", len(history))
	}
	if _, ok := second.api.cachedChatHistory(t.Context(), board.ID, revision); !ok {
		t.Fatal("PostgreSQL fallback did not repopulate the cache")
	}
}
