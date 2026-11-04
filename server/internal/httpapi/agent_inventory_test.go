package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Application inventory: the agent replaces its snapshot, the server validates the shape
// and bounds before touching the store (roadmap Fase 1).
func TestAgentInventoryReplacesTheSnapshot(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	body := `{"apps":[{"package":"com.example.a","version_name":"1.0","version_code":10,"system":true},` +
		`{"package":"com.example.b","version_name":"2.0","version_code":20,"system":false}]}`
	rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", body, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out inventoryResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Stored != 2 || len(ag.apps) != 2 || ag.apps[0].Package != "com.example.a" || !ag.apps[0].System {
		t.Fatalf("stored=%d apps=%+v", out.Stored, ag.apps)
	}

	// A blank/spacey package and oversized metadata are refused before the store.
	for _, bad := range []string{
		`{"apps":[{"package":" ","version_code":1}]}`,
		`{"apps":[{"package":"a b","version_code":1}]}`,
		`{"apps":[{"package":"` + strings.Repeat("x", 201) + `","version_code":1}]}`,
		`{"apps":[{"package":"ok","version_code":-1}]}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", bad, "cred"); rr.Code != http.StatusBadRequest {
			t.Fatalf("bad inventory accepted: %d %s", rr.Code, rr.Body.String())
		}
	}
	// More than 500 packages is a refusal, not a truncated snapshot.
	var many strings.Builder
	many.WriteString(`{"apps":[`)
	for i := 0; i < 501; i++ {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"package":"com.example.p` + strings.Repeat("0", 3) + `","version_code":1}`)
	}
	many.WriteString(`]}`)
	if rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", many.String(), "cred"); rr.Code != http.StatusBadRequest {
		t.Fatalf("oversize inventory accepted: %d", rr.Code)
	}
}
