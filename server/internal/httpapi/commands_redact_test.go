package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// ADR 0054: the reset_password value is write-only — no admin read returns it, even while
// the command is still queued and the row holds it for the agent.
func TestResetPasswordPayloadIsNeverReturned(t *testing.T) {
	dto := toCommandDTO(store.Command{ID: "c", Type: store.CommandResetPassword, Payload: map[string]any{"password": "4821"},
		CreatedAt: time.Now(), ExpiresAt: time.Now()})
	raw, _ := json.Marshal(dto)
	if strings.Contains(string(raw), "4821") || len(dto.Payload) != 0 {
		t.Fatalf("dto leaked the password: %s", raw)
	}
	msg := toCommandDTO(store.Command{ID: "m", Type: store.CommandMessage, Payload: map[string]any{"text": "hi"},
		CreatedAt: time.Now(), ExpiresAt: time.Now()})
	if msg.Payload["text"] != "hi" {
		t.Fatalf("other payloads must stay visible: %v", msg.Payload)
	}
}
