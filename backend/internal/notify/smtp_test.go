package notify

import (
	"bytes"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"trello.local/backend/internal/store"
)

func TestAssignmentEmailEscapesUserContent(t *testing.T) {
	mailer, err := NewMailer(SMTPConfig{Host: "localhost", Port: "1025", From: "workspace@localhost"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := mailer.render("assignee@example.test", store.Notification{
		Event: EventAssignment, CardTitle: "<img src=x>", BoardTitle: "Research & development",
	}, "https://workspace.example.test/boards/example")
	if err != nil {
		t.Fatal(err)
	}
	sender, catcher := net.Pipe()
	defer sender.Close()
	deadline := time.Now().Add(3 * time.Second)
	_ = sender.SetDeadline(deadline)
	_ = catcher.SetDeadline(deadline)
	result := make(chan struct {
		data []byte
		err  error
	}, 1)
	go func() {
		defer catcher.Close()
		captured, err := receiveTestEmail(textproto.NewConn(catcher))
		result <- struct {
			data []byte
			err  error
		}{captured, err}
	}()
	err = mailer.transmit(sender, "assignee@example.test", data, nil)
	captured := <-result
	if captured.err != nil || err != nil {
		t.Fatalf("SMTP sender error: %v; catcher error: %v", err, captured.err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(captured.data))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if msg.Header.Get("Subject") != "You were assigned a card" || strings.Contains(html, "<img") ||
		!strings.Contains(html, "&lt;img src=x&gt;") || !strings.Contains(html, "Research &amp; development") ||
		!strings.Contains(html, `href="https://workspace.example.test/boards/example"`) {
		t.Fatalf("unexpected assignment email: %s", html)
	}
}

func receiveTestEmail(conn *textproto.Conn) ([]byte, error) {
	if err := conn.PrintfLine("220 localhost SMTP ready"); err != nil {
		return nil, err
	}
	for _, step := range []struct{ request, response string }{
		{"EHLO localhost", "250 localhost"},
		{"MAIL FROM:<workspace@localhost>", "250 OK"},
		{"RCPT TO:<assignee@example.test>", "250 OK"},
		{"DATA", "354 End with a dot"},
	} {
		line, err := conn.ReadLine()
		if err != nil {
			return nil, err
		}
		if line != step.request {
			return nil, fmt.Errorf("got %q, want %q", line, step.request)
		}
		if err := conn.PrintfLine("%s", step.response); err != nil {
			return nil, err
		}
	}
	data, err := conn.ReadDotBytes()
	if err != nil {
		return nil, err
	}
	if err := conn.PrintfLine("250 Message received"); err != nil {
		return nil, err
	}
	line, err := conn.ReadLine()
	if err != nil {
		return nil, err
	}
	if line != "QUIT" {
		return nil, fmt.Errorf("got %q, want QUIT", line)
	}
	return data, conn.PrintfLine("221 Closing connection")
}
