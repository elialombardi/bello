package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

func TestHealthEndpoints(t *testing.T) {
	for _, tc := range []struct {
		path    string
		healthy bool
		want    int
	}{
		{"/api/healthz", false, http.StatusOK},
		{readyPath, false, http.StatusServiceUnavailable},
		{readyPath, true, http.StatusOK},
	} {
		app := newApp(func(context.Context) error {
			if !tc.healthy {
				return errors.New("dependency unavailable")
			}
			return nil
		})

		res, err := app.Test(httptest.NewRequest(http.MethodGet, tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s (dependencies healthy: %t) returned %d, want %d", tc.path, tc.healthy, res.StatusCode, tc.want)
		}
	}
}

func TestRegisterFrontend(t *testing.T) {
	dir := t.TempDir()
	app := newApp(func(context.Context) error { return nil })
	if err := registerFrontend(app, dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("register frontend without index: got %v, want file not found", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	const index = "<!doctype html><title>Bello</title>"
	const script = "console.log('Bello');"
	for name, body := range map[string]string{"index.html": index, "assets/app.js": script} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := registerFrontend(app, dir); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/", http.StatusOK, index},
		{http.MethodGet, "/boards/example", http.StatusOK, index},
		{http.MethodHead, "/boards/example", http.StatusOK, ""},
		{http.MethodGet, "/assets/app.js", http.StatusOK, script},
		{http.MethodGet, "/assets/missing.js", http.StatusNotFound, ""},
		{http.MethodGet, "/API/missing", http.StatusNotFound, ""},
		{http.MethodGet, "/ws/missing", http.StatusNotFound, ""},
		{http.MethodGet, readyPath, http.StatusOK, "OK"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			res, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || (tc.status == http.StatusOK && string(body) != tc.body) {
				t.Errorf("got %d %q, want %d %q", res.StatusCode, body, tc.status, tc.body)
			}
		})
	}
}

func TestFiberWebSocketCompatibility(t *testing.T) {
	app := newApp(func(context.Context) error { return nil })
	app.Get("/ws/chat/:boardId", func(c fiber.Ctx) error {
		if !websocket.IsWebSocketUpgrade(c) {
			return fiber.ErrUpgradeRequired
		}
		return c.Next()
	}, websocket.New(func(c *websocket.Conn) {
		defer c.Close()
		_ = c.WriteMessage(websocket.TextMessage, []byte(c.Params("boardId")))
	}))

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/ws/chat/example", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("ordinary request returned %d, want 426", res.StatusCode)
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- app.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Fiber listener did not exit")
		}
	})

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	request := strings.Join([]string{
		"GET /ws/chat/example HTTP/1.1",
		"Host: " + listener.Addr().String(),
		"Upgrade: websocket",
		"Connection: Upgrade",
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==",
		"Sec-WebSocket-Version: 13",
		"", "",
	}, "\r\n")
	if _, err := fmt.Fprint(conn, request); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade returned %s, want 101", response.Status)
	}
	frame, err := reader.Peek(len("\x81\x07example"))
	if err != nil {
		t.Fatal(err)
	}
	if string(frame) != "\x81\x07example" {
		t.Fatalf("unexpected WebSocket frame: %q", frame)
	}
}
