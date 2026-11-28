package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"trello.local/backend/internal/store"
)

const (
	chatMessageLimit = 2000
	chatFrameLimit   = 16 * 1024
	chatPingInterval = 25 * time.Second
	chatReadTimeout  = 60 * time.Second
	chatWriteTimeout = 4 * time.Second
	chatSendInterval = 200 * time.Millisecond
	chatBurst        = 4
)

type chatIdentity struct {
	session
	boardID  uuid.UUID
	username string
}

type chatIdentityKey struct{}

type chatRequest struct {
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
}

type chatControl struct {
	Type      string       `json:"type"`
	RequestID string       `json:"requestId,omitempty"`
	Message   string       `json:"message,omitempty"`
	Event     *chatMessage `json:"event,omitempty"`
}

type chatHub struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	closed bool
	rooms  map[uuid.UUID]map[*chatPeer]struct{}
}

type chatPeer struct {
	conn *websocket.Conn
	send chan []byte
	done chan struct{}
	once sync.Once
}

type chatRateLimiter struct {
	next time.Time
}

func (r *chatRateLimiter) allow(now time.Time) bool {
	if r.next.After(now.Add((chatBurst - 1) * chatSendInterval)) {
		return false
	}
	if r.next.Before(now) {
		r.next = now
	}
	r.next = r.next.Add(chatSendInterval)
	return true
}

func (a *API) StartChat(parent context.Context) error {
	if a.redis == nil || a.chat != nil {
		return errors.New("chat requires one Redis subscriber per backend")
	}
	ctx, cancel := context.WithCancel(parent)
	connectCtx, stopConnect := context.WithTimeout(ctx, 5*time.Second)
	defer stopConnect()
	sub := a.redis.PSubscribe(connectCtx, chatTopicPrefix+"*")
	if _, err := sub.Receive(connectCtx); err != nil {
		_ = sub.Close()
		cancel()
		return err
	}
	hub := &chatHub{
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		rooms: make(map[uuid.UUID]map[*chatPeer]struct{}),
	}
	a.chat = hub
	go hub.listen(sub)
	return nil
}

func (a *API) CloseChat() {
	if a.chat != nil {
		a.chat.stop()
		<-a.chat.done
	}
}

func (a *API) registerChatSocket(app *fiber.App) {
	app.Get("/ws/chat/:boardId", a.chatHandshake, websocket.New(a.serveChat, websocket.Config{
		Origins: []string{a.origin}, HandshakeTimeout: 4 * time.Second,
	}))
	if a.chat != nil {
		app.Hooks().OnPreShutdown(func() error {
			a.chat.stop()
			return nil
		})
		app.Hooks().OnPostShutdown(func(error) error {
			<-a.chat.done
			return nil
		})
	}
}

func (a *API) chatHandshake(c fiber.Ctx) error {
	if !websocket.IsWebSocketUpgrade(c) {
		return fiber.ErrUpgradeRequired
	}
	if c.Get(fiber.HeaderOrigin) != a.origin {
		return fiber.NewError(fiber.StatusForbidden, "untrusted origin")
	}
	userSession, err := a.authenticate(c.Cookies(sessionCookie))
	if err != nil {
		return err
	}
	id, err := pathID(c, "boardId")
	if err != nil {
		return err
	}
	if a.chat == nil || a.chat.ctx.Err() != nil {
		return fiber.ErrServiceUnavailable
	}
	ctx, cancel := context.WithTimeout(a.chat.ctx, 3*time.Second)
	defer cancel()
	db := a.db.WithContext(ctx)
	if _, err := chatBoard(db, id, userSession.userID); err != nil {
		return err
	}
	var user store.User
	if err := db.Select("username").Where("id = ?", userSession.userID).Take(&user).Error; err != nil {
		return err
	}
	c.Locals(chatIdentityKey{}, chatIdentity{session: userSession, boardID: id, username: user.Username})
	return c.Next()
}

func (a *API) serveChat(conn *websocket.Conn) {
	identity, ok := conn.Locals(chatIdentityKey{}).(chatIdentity)
	if !ok {
		_ = conn.Close()
		return
	}
	peer := &chatPeer{conn: conn, send: make(chan []byte, 64), done: make(chan struct{})}
	defer peer.close()
	peer.control(chatControl{Type: "ready"})
	if !a.chat.join(identity.boardID, peer) {
		return
	}
	defer a.chat.leave(identity.boardID, peer)

	ctx, cancel := context.WithDeadline(a.chat.ctx, identity.expiresAt)
	defer cancel()
	conn.SetReadLimit(chatFrameLimit)
	_ = conn.SetReadDeadline(time.Now().Add(chatReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(chatReadTimeout))
	})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		peer.writeLoop(ctx)
	}()
	defer func() {
		peer.close()
		<-writerDone
	}()

	var rate chatRateLimiter
	for ctx.Err() == nil {
		kind, frame, err := conn.ReadMessage()
		if err != nil {
			return
		}
		now := time.Now()
		var input chatRequest
		if kind != websocket.TextMessage || !utf8.Valid(frame) || DecodeJSON(frame, &input) != nil || len(input.RequestID) > 64 {
			peer.control(chatControl{Type: "error", Message: "Expected a JSON chat message."})
			continue
		}
		if !rate.allow(now) {
			peer.control(chatControl{Type: "error", RequestID: input.RequestID, Message: "You are sending messages too quickly."})
			continue
		}
		text := strings.TrimSpace(input.Message)
		if text == "" || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) > chatMessageLimit {
			peer.control(chatControl{Type: "error", RequestID: input.RequestID, Message: "Enter 1 to 2000 characters."})
			continue
		}
		message, err := a.saveChat(ctx, identity, text)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "board unavailable"), time.Now().Add(time.Second))
			return
		}
		if err != nil {
			peer.control(chatControl{Type: "error", RequestID: input.RequestID, Message: "The message could not be saved."})
			continue
		}
		if input.RequestID != "" {
			peer.control(chatControl{Type: "sent", RequestID: input.RequestID, Event: &message})
		}
		if err := a.publishChat(a.chat.ctx, message); err != nil && a.chat.ctx.Err() == nil {
			log.Printf("chat publish failed (%T); the message is available in history", err)
			if payload, marshalErr := json.Marshal(message); marshalErr == nil {
				a.chat.broadcast(message.BoardID, payload)
			}
		}
	}
}

func (h *chatHub) listen(sub *redis.PubSub) {
	defer close(h.done)
	defer h.stop()
	defer sub.Close()
	incoming := sub.ChannelWithSubscriptions(redis.WithChannelSize(256))
	for {
		select {
		case <-h.ctx.Done():
			return
		case event, ok := <-incoming:
			if !ok {
				return
			}
			switch event := event.(type) {
			case *redis.Message:
				id, err := uuid.Parse(strings.TrimPrefix(event.Channel, chatTopicPrefix))
				if err == nil {
					h.broadcast(id, []byte(event.Payload))
				}
			case *redis.Subscription:
				if event.Kind == "psubscribe" {
					// Redis Pub/Sub does not replay events missed during reconnection.
					h.disconnect(false)
				}
			}
		}
	}
}

func (h *chatHub) join(boardID uuid.UUID, peer *chatPeer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil {
		return false
	}
	if h.rooms[boardID] == nil {
		h.rooms[boardID] = make(map[*chatPeer]struct{})
	}
	h.rooms[boardID][peer] = struct{}{}
	return true
}

func (h *chatHub) leave(boardID uuid.UUID, peer *chatPeer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.rooms[boardID], peer)
	if len(h.rooms[boardID]) == 0 {
		delete(h.rooms, boardID)
	}
}

func (h *chatHub) broadcast(boardID uuid.UUID, payload []byte) {
	h.mu.Lock()
	peers := make([]*chatPeer, 0, len(h.rooms[boardID]))
	for peer := range h.rooms[boardID] {
		peers = append(peers, peer)
	}
	h.mu.Unlock()
	for _, peer := range peers {
		peer.enqueue(payload)
	}
}

func (h *chatHub) stop() {
	h.cancel()
	h.disconnect(true)
}

func (h *chatHub) disconnect(closing bool) {
	h.mu.Lock()
	h.closed = h.closed || closing
	rooms := h.rooms
	h.rooms = make(map[uuid.UUID]map[*chatPeer]struct{})
	h.mu.Unlock()
	for _, peers := range rooms {
		for peer := range peers {
			peer.close()
		}
	}
}

func (p *chatPeer) close() {
	p.once.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
}

func (p *chatPeer) enqueue(payload []byte) {
	select {
	case <-p.done:
	case p.send <- payload:
	default:
		p.close()
	}
}

func (p *chatPeer) control(frame chatControl) {
	if payload, err := json.Marshal(frame); err == nil {
		p.enqueue(payload)
	}
}

func (p *chatPeer) writeLoop(ctx context.Context) {
	ticker := time.NewTicker(chatPingInterval)
	defer ticker.Stop()
	defer p.close()
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			_ = p.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "session expired"), time.Now().Add(time.Second))
		}
	}()
	for ctx.Err() == nil {
		select {
		case <-p.done:
			return
		case <-ctx.Done():
			return
		case payload := <-p.send:
			if ctx.Err() != nil {
				return
			}
			_ = p.conn.SetWriteDeadline(time.Now().Add(chatWriteTimeout))
			if p.conn.WriteMessage(websocket.TextMessage, payload) != nil {
				return
			}
		case <-ticker.C:
			if p.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(chatWriteTimeout)) != nil {
				return
			}
		}
	}
}
