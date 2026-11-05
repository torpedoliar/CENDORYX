package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
