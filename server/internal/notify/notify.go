// Package notify delivers alert notifications (ADR 0010). It is the only place that talks
// to an SMTP server or the Telegram API; the store hands it a claimed row and never sees a
// token, and errors never carry the token back to a log or a database row.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"time"
)

// Message is one delivery attempt.
type Message struct {
	Channel     string
	Destination string
	Subject     string
	Body        string
}

// Sender sends one message. Implementations must respect ctx and must not put the token
// into an error.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// Email sends through SMTP. Auth is optional (dev relays usually need none); STARTTLS is
// used when the server advertises it.
type Email struct {
	Addr string // host:port
	From string
	User string
	Pass string
}

func (e Email) Send(ctx context.Context, msg Message) error {
	if e.Addr == "" || e.From == "" {
		return fmt.Errorf("email channel is not configured")
	}
	// smtp.SendMail has no timeouts, so a hung relay would leak a goroutine forever. Do the
	// exchange on this goroutine with a hard deadline on the connection: connect bounded at
	// 10 s, and the whole conversation bounded by the caller's deadline (or 30 s).
	deadline := time.Now().Add(30 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	host := hostOf(e.Addr)
	conn, err := net.DialTimeout("tcp", e.Addr, 10*time.Second)
	if err != nil {
		return fmt.Errorf("smtp connect failed: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("smtp handshake failed: %w", err)
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return fmt.Errorf("smtp starttls failed: %w", err)
		}
	}
	if e.User != "" {
		// PlainAuth refuses to send credentials over a cleartext connection that is not
		// loopback, so a misconfigured relay fails loudly instead of leaking the password.
		if err := client.Auth(smtp.PlainAuth("", e.User, e.Pass, host)); err != nil {
			return fmt.Errorf("smtp auth failed: %w", err)
		}
	}
	if err := client.Mail(e.From); err != nil {
		return fmt.Errorf("smtp mail-from failed: %w", err)
	}
	if err := client.Rcpt(msg.Destination); err != nil {
		return fmt.Errorf("smtp rcpt failed: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data failed: %w", err)
	}
	if _, err := writer.Write(buildEmail(e.From, msg.Destination, msg.Subject, msg.Body)); err != nil {
		return fmt.Errorf("smtp write failed: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("smtp message close failed: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp quit failed: %w", err)
	}
	return nil
}

func hostOf(addr string) string {
	if i := strings.LastIndex(addr, ":"); i > 0 {
		return addr[:i]
	}
	return addr
}

// buildEmail renders one plain-text message; header values are stripped of newlines so a
// crafted summary can never inject a header.
func buildEmail(from, to, subject, body string) []byte {
	var b bytes.Buffer
	b.WriteString("From: " + headerSafe(from) + "\r\n")
	b.WriteString("To: " + headerSafe(to) + "\r\n")
	// Names in the subject may not be ASCII; an ASCII subject passes through unchanged.
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", headerSafe(subject)) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(body)
	return b.Bytes()
}

func headerSafe(v string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(v)
}

// Telegram posts to the Bot API. The token lives only in the URL and is never included in
// an error: a failed delivery stores the HTTP status, not the request. BaseURL exists so
// tests can point at a local server; production leaves it empty.
type Telegram struct {
	Token   string
	Client  *http.Client
	BaseURL string
}

func (t Telegram) Send(ctx context.Context, msg Message) error {
	if t.Token == "" {
		return fmt.Errorf("telegram channel is not configured")
	}
	client := t.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	payload, err := json.Marshal(map[string]any{
		"chat_id": msg.Destination,
		"text":    msg.Subject + "\n\n" + msg.Body,
	})
	if err != nil {
		return fmt.Errorf("encode telegram message: %w", err)
	}
	baseURL := t.BaseURL
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	url := baseURL + "/bot" + t.Token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("telegram answered HTTP %d", resp.StatusCode)
	}
	return nil
}

// Transports is the live delivery configuration (pilot plan Task 1: edited in the
// dashboard, applied without a restart).
type Transports struct {
	SMTPAddr, SMTPFrom, SMTPUser, SMTPPass string
	TelegramBotToken                       string
}

// Live returns a sender that reads the configuration for every message, so a changed SMTP
// relay or bot token applies to the very next delivery. A channel whose transport is not
// configured fails that row (the worker retries it with backoff) instead of vanishing.
func Live(current func() Transports) Sender { return liveSender{current: current} }

type liveSender struct{ current func() Transports }

func (l liveSender) Send(ctx context.Context, msg Message) error {
	t := l.current()
	switch msg.Channel {
	case "email":
		return Email{Addr: t.SMTPAddr, From: t.SMTPFrom, User: t.SMTPUser, Pass: t.SMTPPass}.Send(ctx, msg)
	case "telegram":
		return Telegram{Token: t.TelegramBotToken}.Send(ctx, msg)
	}
	return fmt.Errorf("no sender configured for channel %q", msg.Channel)
}

// Multi routes a message to the sender for its channel. A channel with no configured
// sender fails that row instead of silently succeeding.
type Multi struct {
	senders map[string]Sender
}

func NewMulti(senders map[string]Sender) Multi { return Multi{senders: senders} }

func (m Multi) Send(ctx context.Context, msg Message) error {
	s, ok := m.senders[msg.Channel]
	if !ok {
		return fmt.Errorf("no sender configured for channel %q", msg.Channel)
	}
	return s.Send(ctx, msg)
}
