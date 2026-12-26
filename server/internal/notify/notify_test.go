package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramPostsTheMessageAndNeverLeaksTheToken(t *testing.T) {
	var gotPath, gotChat, gotText, gotTokenHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var body struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotChat, gotText = body.ChatID, body.Text
		gotTokenHeader = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := Telegram{Token: "secret-token", BaseURL: srv.URL, Client: srv.Client()}
	if err := tg.Send(context.Background(), Message{
		Channel: "telegram", Destination: "12345", Subject: "[Cendoryx] warning: operator.unknown", Body: "refused",
	}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/botsecret-token/sendMessage" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotChat != "12345" || !strings.Contains(gotText, "operator.unknown") {
		t.Fatalf("chat=%q text=%q", gotChat, gotText)
	}
	if gotTokenHeader != "" {
		t.Fatal("the token must travel in the URL only, not an extra header")
	}
}

func TestTelegramFailureReportsStatusNotTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	tg := Telegram{Token: "secret-token", BaseURL: srv.URL, Client: srv.Client()}
	err := tg.Send(context.Background(), Message{Channel: "telegram", Destination: "1", Subject: "s", Body: "b"})
	if err == nil {
		t.Fatal("a 401 must fail the delivery")
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaked the token: %v", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("error should name the status: %v", err)
	}
}

func TestTelegramRefusesWithoutConfiguration(t *testing.T) {
	if err := (Telegram{}).Send(context.Background(), Message{Channel: "telegram"}); err == nil {
		t.Fatal("an unconfigured channel must fail, not silently succeed")
	}
}

func TestEmailRendersHeadersAndStripsInjection(t *testing.T) {
	raw := string(buildEmail("ops@example.test", "oncall@example.test",
		"subject\r\nBcc: evil@example.test", "body line"))
	if strings.Contains(raw, "\r\nBcc:") {
		t.Fatalf("header injection survived: %q", raw)
	}
	for _, want := range []string{
		"From: ops@example.test\r\n",
		"To: oncall@example.test\r\n",
		"MIME-Version: 1.0\r\n",
		"body line",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("email missing %q: %q", want, raw)
		}
	}
	if err := (Email{}).Send(context.Background(), Message{Channel: "email"}); err == nil {
		t.Fatal("an unconfigured SMTP channel must fail")
	}
}

// fakeSMTP is a minimal relay: enough of the protocol for net/smtp, recording the envelope
// so the test can assert what the sender actually transmitted.
func fakeSMTP(t *testing.T) (addr string, got chan string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got = make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		write := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
		write("220 fake ESMTP")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				write("250 fake")
			case strings.HasPrefix(line, "MAIL FROM:"):
				got <- line
				write("250 OK")
			case strings.HasPrefix(line, "RCPT TO:"):
				got <- line
				write("250 OK")
			case line == "DATA":
				write("354 go ahead")
				var body strings.Builder
				for {
					l, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					body.WriteString(l)
				}
				got <- body.String()
				write("250 queued")
			case line == "QUIT":
				write("221 bye")
				return
			default:
				write("250 OK")
			}
		}
	}()
	return ln.Addr().String(), got, func() { ln.Close(); <-done }
}

func TestEmailDeliversThroughSMTP(t *testing.T) {
	addr, got, stop := fakeSMTP(t)
	defer stop()
	sender := Email{Addr: addr, From: "cendoryx@example.test"}
	if err := sender.Send(context.Background(), Message{
		Channel: "email", Destination: "oncall@example.test", Subject: "[Cendoryx] warning: operator.unknown", Body: "refused",
	}); err != nil {
		t.Fatalf("send: %v", err)
	}
	mail := <-got
	rcpt := <-got
	data := <-got
	if !strings.Contains(mail, "cendoryx@example.test") || !strings.Contains(rcpt, "oncall@example.test") {
		t.Fatalf("envelope = %q / %q", mail, rcpt)
	}
	for _, want := range []string{"Subject: [Cendoryx] warning: operator.unknown", "refused"} {
		if !strings.Contains(data, want) {
			t.Fatalf("message missing %q: %q", want, data)
		}
	}
}

// A relay that accepts the connection and then goes silent must fail within the caller's
// deadline, not leak a goroutine forever (the reason bare smtp.SendMail was replaced).
func TestEmailTimesOutOnASilentRelay(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			select {} // stay silent until the client gives up
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = Email{Addr: ln.Addr().String(), From: "cendoryx@example.test"}.Send(ctx, Message{
		Channel: "email", Destination: "oncall@example.test", Subject: "s", Body: "b",
	})
	if err == nil {
		t.Fatal("a silent relay must fail")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("send blocked for %v; the deadline was not applied", elapsed)
	}
}

// The live sender reads its configuration per message: switching the relay applies to the
// very next delivery, with no new sender and no restart (pilot plan Task 1).
func TestLiveSenderUsesTheCurrentRelayForEachMessage(t *testing.T) {
	addrA, gotA, stopA := fakeSMTP(t)
	defer stopA()
	addrB, gotB, stopB := fakeSMTP(t)
	defer stopB()
	cfg := Transports{SMTPAddr: addrA, SMTPFrom: "cdx@example.test"}
	sender := Live(func() Transports { return cfg })
	msg := Message{Channel: "email", Destination: "oncall@example.test", Subject: "s", Body: "b"}
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("send via A: %v", err)
	}
	if from := <-gotA; !strings.Contains(from, "cdx@example.test") {
		t.Fatalf("relay A got %q", from)
	}
	cfg.SMTPAddr = addrB
	if err := sender.Send(context.Background(), msg); err != nil {
		t.Fatalf("send via B: %v", err)
	}
	if from := <-gotB; !strings.Contains(from, "cdx@example.test") {
		t.Fatalf("relay B got %q", from)
	}
	cfg = Transports{}
	if err := sender.Send(context.Background(), msg); err == nil {
		t.Fatal("an unconfigured channel must fail the row")
	}
}

type fakeSender struct{ got []Message }

func (f *fakeSender) Send(_ context.Context, m Message) error {
	f.got = append(f.got, m)
	return nil
}

func TestMultiRoutesByChannelAndRefusesUnknown(t *testing.T) {
	email := &fakeSender{}
	m := NewMulti(map[string]Sender{"email": email})
	if err := m.Send(context.Background(), Message{Channel: "email", Destination: "a@b"}); err != nil {
		t.Fatalf("routed send: %v", err)
	}
	if len(email.got) != 1 || email.got[0].Destination != "a@b" {
		t.Fatalf("email got %+v", email.got)
	}
	if err := m.Send(context.Background(), Message{Channel: "telegram"}); err == nil {
		t.Fatal("an unknown channel must fail the row, not vanish")
	}
}

// A handset or organisation name may hold anything: the subject stays one encoded header.
func TestBuildEmailSubjectIsOneEncodedHeader(t *testing.T) {
	msg := string(buildEmail("a@example.test", "b@example.test", "HP Gudang é\r\nBcc: x@evil.test", "isi"))
	head, _, _ := strings.Cut(msg, "\r\n\r\n")
	if strings.Contains(head, "\r\nBcc") || !strings.Contains(head, "Subject: =?utf-8?q?HP_Gudang_=C3=A9") {
		t.Fatalf("headers:\n%s", head)
	}
}
