package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html/template"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"trello.local/backend/internal/store"
)

type SMTPConfig struct {
	Host, Port, User, Password, From string
}

type Mailer struct {
	config SMTPConfig
	from   *mail.Address
}

func NewMailer(config SMTPConfig) (*Mailer, error) {
	if config.Host == "" {
		return nil, nil
	}
	port, err := strconv.Atoi(config.Port)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("SMTP_PORT must be a valid TCP port")
	}
	from, err := mail.ParseAddress(config.From)
	if err != nil || strings.ContainsAny(config.From, "\r\n") {
		return nil, errors.New("SMTP_FROM must be a valid email address")
	}
	if (config.User == "") != (config.Password == "") || (port == 1025 && config.User != "") {
		return nil, errors.New("SMTP authentication requires both credentials and a TLS port")
	}
	config.Port = strconv.Itoa(port)
	return &Mailer{config: config, from: from}, nil
}

var emailBody = template.Must(template.New("notification").Parse(
	`<!doctype html><html lang="en"><body>
{{if .CardTitle}}<p>You were assigned to card <strong>{{.CardTitle}}</strong> in board <strong>{{.BoardTitle}}</strong>.</p>
{{else}}<p><strong>{{.SenderName}}</strong> posted a new chat message in board <strong>{{.BoardTitle}}</strong>.</p>{{end}}
<p><a href="{{.Link}}">Open the board</a></p></body></html>`))

func (m *Mailer) render(recipient string, job store.Notification, link string) ([]byte, error) {
	to, err := mail.ParseAddress(recipient)
	if err != nil || to.Address != recipient || strings.ContainsAny(recipient, "\r\n") {
		return nil, errors.New("invalid recipient address")
	}
	subject := "New board chat message"
	if job.Event == EventAssignment {
		subject = "You were assigned a card"
	}
	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", m.from, to, subject)
	encoded := quotedprintable.NewWriter(&message)
	if err := emailBody.Execute(encoded, struct {
		CardTitle, BoardTitle, SenderName, Link string
	}{job.CardTitle, job.BoardTitle, job.SenderName, link}); err != nil {
		return nil, err
	}
	if err := encoded.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}

func (m *Mailer) send(ctx context.Context, recipient string, job store.Notification, link string) error {
	message, err := m.render(recipient, job, link)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(m.config.Host, m.config.Port)
	tlsConfig := &tls.Config{ServerName: m.config.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if m.config.Port == "465" {
		conn, err = (&tls.Dialer{Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	return m.transmit(conn, recipient, message, tlsConfig)
}

func (m *Mailer) transmit(conn net.Conn, recipient string, message []byte, tlsConfig *tls.Config) error {
	client, err := smtp.NewClient(conn, m.config.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if m.config.Port != "465" && m.config.Port != "1025" {
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if m.config.User != "" {
		if err := client.Auth(smtp.PlainAuth("", m.config.User, m.config.Password, m.config.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(m.from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(recipient); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(message); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}

func smtpOutcome(err error) outcome {
	if err == nil {
		return outcome{}
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return outcome{message: fmt.Sprintf("SMTP response %d", reply.Code), permanent: reply.Code >= 500}
	}
	return outcome{message: "SMTP request failed"}
}
