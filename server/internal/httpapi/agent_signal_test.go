package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// signalFake is a store.AgentStore whose doorbell answers go stale on demand, so the hold
// path can be exercised without PostgreSQL.
type signalFake struct {
	fakeAgent
	reasons   atomic.Value // []string, swapped by the test while a hold is in flight
	calls     int
	uploadErr error
	uploaded  []store.AgentEvent
	watermark int64
}

func (f *signalFake) SignalReasons(_ context.Context, _, _ string, cur store.Cursor) ([]string, store.Cursor, error) {
	f.calls++
	reasons, _ := f.reasons.Load().([]string)
	var next store.Cursor
	if len(reasons) > 0 {
		next = store.Cursor{SignalSeq: cur.SignalSeq + 5, PolicyVersion: 2, GroupID: "grp-9"}
	} else {
		next = store.Cursor{SignalSeq: 1, PolicyVersion: 1, GroupID: "grp-9"}
	}
	return reasons, next, nil
}

func (f *signalFake) UploadEvents(_ context.Context, _, _ string, events []store.AgentEvent, _ time.Time) ([]store.EventResult, int64, error) {
	if f.uploadErr != nil {
		return nil, 0, f.uploadErr
	}
	f.uploaded = append(f.uploaded, events...)
	out := make([]store.EventResult, 0, len(events))
	for _, e := range events {
		out = append(out, store.EventResult{ClientEventID: e.ClientEventID, Disposition: store.EventAccepted})
	}
	return out, f.watermark, nil
}

func signalHandler(t *testing.T, ag *signalFake) http.Handler {
	t.Helper()
	return New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
}

func signalPost(h http.Handler, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/signal", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAgentSignalAnswersImmediatelyWhenTheCursorIsStale(t *testing.T) {
	ag := &signalFake{}
	ag.reasons.Store([]string{store.ReasonNewCommands})
	rr := signalPost(signalHandler(t, ag), `{"cursor":"","hold_seconds":270}`, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out signalResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reasons) != 1 || out.Reasons[0] != store.ReasonNewCommands {
		t.Fatalf("reasons=%v", out.Reasons)
	}
	if out.Cursor == "" {
		t.Fatal("the answer must carry the next cursor")
	}
	if out.HoldSeconds != 0 {
		t.Fatalf("a stale cursor must not hold; hold=%d", out.HoldSeconds)
	}
}

func TestAgentSignalHoldsUntilTheHubWakes(t *testing.T) {
	// The hub needs a reachable database for a quiet LISTEN loop; with an unreachable one
	// the reconnect path deliberately wakes everyone, which would end the hold early.
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("database URL not set")
	}
	ag := &signalFake{}
	hub := store.NewSignalHub(context.Background(), url)
	defer hub.Close()
	// Wait for the first LISTEN so the connect-time wake-all cannot end the hold early.
	select {
	case <-hub.Ready():
	case <-time.After(5 * time.Second):
		t.Skip("listen did not come up in time")
	}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now, Signals: hub})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- signalPost(h, `{"cursor":"","hold_seconds":120}`, "raw-token")
	}()
	time.Sleep(300 * time.Millisecond)
	ag.reasons.Store([]string{store.ReasonPolicyChanged})
	hub.Wake("00000000-0000-0000-0000-000000000011", "dev-1")
	select {
	case rr := <-done:
		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
		}
		var out signalResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Reasons) != 1 || out.Reasons[0] != store.ReasonPolicyChanged {
			t.Fatalf("reasons=%v", out.Reasons)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wake did not return the held request in time")
	}
}

// A real server's WriteTimeout (10 s in production) must not cut a longer hold: the reply
// would be dropped and the agent would see EOF instead of its cursor.
func TestAgentSignalHoldOutlivesTheServerWriteTimeout(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("database URL not set")
	}
	ag := &signalFake{}
	hub := store.NewSignalHub(context.Background(), url)
	defer hub.Close()
	select {
	case <-hub.Ready():
	case <-time.After(5 * time.Second):
		t.Skip("listen did not come up in time")
	}
	srv := httptest.NewUnstartedServer(New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now, Signals: hub}))
	srv.Config.WriteTimeout = time.Second
	srv.Start()
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/agent/signal", strings.NewReader(`{"cursor":"","hold_seconds":3}`))
	req.Header.Set("Authorization", "Bearer raw-token")
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("held request failed after %s: %v (write deadline not extended)", time.Since(start).Round(time.Millisecond), err)
	}
	defer resp.Body.Close()
	var out signalResponse
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Cursor == "" {
		t.Fatalf("status=%d cursor=%q", resp.StatusCode, out.Cursor)
	}
	if out.HoldSeconds != 3 || time.Since(start) < 2500*time.Millisecond {
		t.Fatalf("hold=%d after %s, want the full 3 s hold", out.HoldSeconds, time.Since(start))
	}
}

func TestAgentSignalHoldElapsesWithNoReasons(t *testing.T) {
	ag := &signalFake{}
	// A nil hub never holds: the handler must fall through to the timeout answer (and the
	// zero hold keeps the test fast).
	rr := signalPost(signalHandler(t, ag), `{"cursor":"b2xk","hold_seconds":0}`, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out signalResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reasons) != 0 {
		t.Fatalf("reasons=%v, want empty", out.Reasons)
	}
	if out.Cursor == "" {
		t.Fatal("the answer must always carry the next cursor")
	}
}

func TestAgentSignalUnreadableCursorAnswersWithoutHold(t *testing.T) {
	ag := &signalFake{}
	rr := signalPost(signalHandler(t, ag), `{"cursor":"!!!not base64!!!","hold_seconds":100}`, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var out signalResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out.HoldSeconds != 0 {
		t.Fatalf("an unreadable cursor must not hold; hold=%d", out.HoldSeconds)
	}
}

func TestAgentUploadEventsEnforcesTheBatchEnvelope(t *testing.T) {
	ag := &signalFake{}
	h := signalHandler(t, ag)
	if rr := eventsPost(h, `{"events":[]}`, "raw-token"); rr.Code != http.StatusBadRequest {
		t.Fatalf("empty batch status=%d", rr.Code)
	}
	var many strings.Builder
	many.WriteString(`{"events":[`)
	for i := 0; i < 101; i++ {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"client_event_id":"00000000-0000-0000-0000-000000000001","kind":"agent_lifecycle","sequence":1,"payload":{"event":"started"}}`)
	}
	many.WriteString(`]}`)
	if rr := eventsPost(h, many.String(), "raw-token"); rr.Code != http.StatusBadRequest {
		t.Fatalf("oversize batch status=%d", rr.Code)
	}
	if rr := eventsPost(h, `{"events":[{"client_event_id":"x","kind":"agent_lifecycle","sequence":1,"occurred_at":"not-a-time","payload":{}}]}`, "raw-token"); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad timestamp status=%d", rr.Code)
	}
}

// agent-v1 §8: a batch is oldest sequence first, strictly increasing. A descending or
// duplicated sequence is not a real agent batch — refuse the WHOLE batch with 400 and
// land nothing, rather than wedging the queue behind out_of_order retries.
func TestAgentUploadEventsRejectsNonMonotonicBatch(t *testing.T) {
	ag := &signalFake{}
	h := signalHandler(t, ag)
	descending := `{"events":[
		{"client_event_id":"11111111-1111-4111-8111-111111111111","kind":"agent_lifecycle","sequence":3,"occurred_at":"2026-11-04T01:00:00Z","payload":{"event":"started"}},
		{"client_event_id":"22222222-2222-4222-8222-222222222222","kind":"agent_lifecycle","sequence":2,"occurred_at":"2026-11-04T01:00:01Z","payload":{"event":"started"}}]}`
	if rr := eventsPost(h, descending, "raw-token"); rr.Code != http.StatusBadRequest {
		t.Fatalf("descending batch status=%d body=%s", rr.Code, rr.Body.String())
	}
	duplicated := `{"events":[
		{"client_event_id":"11111111-1111-4111-8111-111111111111","kind":"agent_lifecycle","sequence":3,"occurred_at":"2026-11-04T01:00:00Z","payload":{"event":"started"}},
		{"client_event_id":"22222222-2222-4222-8222-222222222222","kind":"agent_lifecycle","sequence":3,"occurred_at":"2026-11-04T01:00:01Z","payload":{"event":"started"}}]}`
	if rr := eventsPost(h, duplicated, "raw-token"); rr.Code != http.StatusBadRequest {
		t.Fatalf("duplicated sequence status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(ag.uploaded) != 0 {
		t.Fatalf("a refused batch must land nothing, store saw %d events", len(ag.uploaded))
	}
	ordered := `{"events":[
		{"client_event_id":"11111111-1111-4111-8111-111111111111","kind":"agent_lifecycle","sequence":2,"occurred_at":"2026-11-04T01:00:00Z","payload":{"event":"started"}},
		{"client_event_id":"22222222-2222-4222-8222-222222222222","kind":"agent_lifecycle","sequence":3,"occurred_at":"2026-11-04T01:00:01Z","payload":{"event":"started"}}]}`
	if rr := eventsPost(h, ordered, "raw-token"); rr.Code != http.StatusOK {
		t.Fatalf("ordered batch status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(ag.uploaded) != 2 {
		t.Fatalf("an ordered batch must land: %d", len(ag.uploaded))
	}
}

func TestAgentUploadEventsPassesStoreResultsThrough(t *testing.T) {
	ag := &signalFake{}
	body := `{"events":[{"client_event_id":"11111111-1111-1111-1111-111111111111","kind":"policy_applied","sequence":4,` +
		`"occurred_at":"2026-11-04T01:00:00Z","payload":{"version":3,"state":"applied"}}]}`
	rr := eventsPost(signalHandler(t, ag), body, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(ag.uploaded) != 1 || ag.uploaded[0].Kind != "policy_applied" || ag.uploaded[0].Sequence != 4 {
		t.Fatalf("uploaded=%+v", ag.uploaded)
	}
	if !strings.Contains(rr.Body.String(), "ACCEPTED") {
		t.Fatalf("body=%s", rr.Body.String())
	}
}

// The upload response carries the device's event-sequence watermark so an agent whose
// counter fell behind can renumber its unseen events (agent-v1 §8 recovery).
func TestAgentUploadEventsCarriesTheWatermark(t *testing.T) {
	ag := &signalFake{}
	ag.watermark = 7
	body := `{"events":[{"client_event_id":"11111111-1111-1111-1111-111111111111","kind":"policy_applied","sequence":4,` +
		`"occurred_at":"2026-11-04T01:00:00Z","payload":{"version":3,"state":"applied"}}]}`
	rr := eventsPost(signalHandler(t, ag), body, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out eventsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Watermark != 7 {
		t.Fatalf("watermark=%d, want 7", out.Watermark)
	}
}

func eventsPost(h http.Handler, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/events", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}
