// Package notify delivers alert notifications (ADR 0010). It is the only place that talks
// to an SMTP server or the Telegram API; the store hands it a claimed row and never sees a
// token, and errors never carry the token back to a log or a database row.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	var auth smtp.Auth
	if e.User != "" {
		auth = smtp.PlainAuth("", e.User, e.Pass, hostOf(e.Addr))
	}
	raw := buildEmail(e.From, msg.Destination, msg.Subject, msg.Body)
	// net/smtp has no context support; run it under the caller's deadline and let the
	// goroutine finish on its own if the context expires.
	done := make(chan error, 1)
	go func() {
		done <- smtp.SendMail(e.Addr, auth, e.From, []string{msg.Destination}, raw)
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("smtp delivery failed: %w", err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("smtp delivery timed out")
	}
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
	b.WriteString("Subject: " + headerSafe(subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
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
