package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// smallPool stands in for the database pool that devices and the dashboard share.
type smallPool chan struct{}

func (p smallPool) use(ctx context.Context, hold <-chan struct{}) error {
	select {
	case p <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p }()
	if hold != nil {
		<-hold
	}
	return nil
}

// stormAgent's heartbeats keep their connection until stuck is closed.
type stormAgent struct {
	fakeAgent
	pool    smallPool
	entered chan struct{}
	stuck   chan struct{}
}

func (a *stormAgent) RecordHeartbeat(ctx context.Context, _, _ string, _ store.Heartbeat, _ time.Time) error {
	a.entered <- struct{}{}
	return a.pool.use(context.WithoutCancel(ctx), a.stuck)
}

type pooledReader struct {
	fakeReader
	pool smallPool
}

func (r *pooledReader) ListDevices(ctx context.Context, _ string, _ store.Filter, _ int, _ string) (store.PageResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return store.PageResult{}, r.pool.use(ctx, nil)
}

func deviceDo(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer raw-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// Every phone checking in at once must not make the dashboard queue behind them.
func TestCheckInStormLeavesTheDashboardServed(t *testing.T) {
	defer func(d time.Duration) { agentQueueWait = d }(agentQueueWait)
	agentQueueWait = 300 * time.Millisecond
	pool := make(smallPool, 2)
	const phones = 6
	ag := &stormAgent{pool: pool, entered: make(chan struct{}, phones+1), stuck: make(chan struct{})}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Devices: &pooledReader{pool: pool}, TenantID: "t",
		Now: time.Now, AgentSlots: 1})

	beats := make(chan *httptest.ResponseRecorder, phones)
	for range phones {
		go func() { beats <- deviceDo(h, http.MethodPost, "/v1/agent/heartbeat", `{}`) }()
	}
	<-ag.entered
	time.Sleep(50 * time.Millisecond) // let the others reach the pool or the queue

	start := time.Now()
	if rr := deviceDo(h, http.MethodGet, "/v1/devices", ""); rr.Code != http.StatusOK || time.Since(start) > time.Second {
		t.Fatalf("dashboard during the storm: %d after %s", rr.Code, time.Since(start))
	}

	// The phones that found no slot are told to come back; nothing of theirs was processed.
	for range phones - 1 {
		select {
		case rr := <-beats:
			if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
				t.Fatalf("queued phone: %d %q", rr.Code, rr.Header().Get("Retry-After"))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("a queued phone was left waiting")
		}
	}
	if extra := len(ag.entered); extra != 0 {
		t.Fatalf("%d refused heartbeats reached the store", extra)
	}

	// A command result is never refused: the Windows agent does not keep it, so the server
	// would send the command again and the PC would run it twice.
	if rr := deviceDo(h, http.MethodPost, "/v1/agent/commands/c-1/ack", `{"result":"succeeded"}`); rr.Code != http.StatusOK {
		t.Fatalf("ack with every slot taken: %d %s", rr.Code, rr.Body)
	}

	close(ag.stuck)
	if rr := <-beats; rr.Code >= 300 {
		t.Fatalf("the heartbeat that had the slot: %d", rr.Code)
	}
	if rr := deviceDo(h, http.MethodPost, "/v1/agent/heartbeat", `{}`); rr.Code >= 300 {
		t.Fatalf("slot not given back: %d %s", rr.Code, rr.Body)
	}
}

// holdingAgent's heartbeat keeps its slot until stuck is closed.
type holdingAgent struct {
	signalFake
	entered chan struct{}
	stuck   chan struct{}
}

func (a *holdingAgent) RecordHeartbeat(context.Context, string, string, store.Heartbeat, time.Time) error {
	a.entered <- struct{}{}
	<-a.stuck
	return nil
}

// A phone that only waits for the doorbell holds no slot, and its re-check is never refused.
func TestWaitingLongPollHoldsNoSlot(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("database URL not set")
	}
	defer func(d time.Duration) { agentQueueWait = d }(agentQueueWait)
	agentQueueWait = 300 * time.Millisecond
	hub := store.NewSignalHub(context.Background(), url)
	defer hub.Close()
	select {
	case <-hub.Ready():
	case <-time.After(5 * time.Second):
		t.Skip("listen did not come up in time")
	}
	ag := &holdingAgent{entered: make(chan struct{}, 1), stuck: make(chan struct{})}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Signals: hub, Now: time.Now, AgentSlots: 1})

	held := make(chan *httptest.ResponseRecorder, 1)
	go func() { held <- deviceDo(h, http.MethodPost, "/v1/agent/signal", `{"cursor":"","hold_seconds":30}`) }()
	time.Sleep(200 * time.Millisecond) // into the hold
	beat := make(chan *httptest.ResponseRecorder, 1)
	go func() { beat <- deviceDo(h, http.MethodPost, "/v1/agent/heartbeat", `{}`) }()
	select {
	case <-ag.entered:
	case rr := <-beat:
		t.Fatalf("a held long-poll kept the only slot: %d", rr.Code)
	}

	hub.Wake("00000000-0000-0000-0000-000000000011", "dev-1")
	select {
	case rr := <-held:
		if rr.Code != http.StatusOK {
			t.Fatalf("woken long-poll with every slot taken: %d %s", rr.Code, rr.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the woken long-poll never answered")
	}
	close(ag.stuck)
	<-beat
}

// stalledWriter is a phone on a slow link: the first byte of the body never leaves.
type stalledWriter struct {
	*httptest.ResponseRecorder
	writing, release chan struct{}
}

func (w stalledWriter) Write(p []byte) (int, error) {
	close(w.writing)
	<-w.release
	return 0, io.ErrClosedPipe
}

// A download lasts as long as the link needs, so it holds no slot either.
func TestDownloadHoldsNoSlot(t *testing.T) {
	dir, tenant, sha := t.TempDir(), "00000000-0000-0000-0000-000000000011", strings.Repeat("a", 64)
	path := filepath.Join(dir, "files", tenant, sha+".bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, APKDir: dir, Now: time.Now, AgentSlots: 1})
	w := stalledWriter{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	req := httptest.NewRequest(http.MethodGet, "/v1/agent/files/"+sha, nil)
	req.Header.Set("Authorization", "Bearer raw-token")
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(w, req) }()
	<-w.writing
	if rr := deviceDo(h, http.MethodPost, "/v1/agent/heartbeat", `{}`); rr.Code >= 300 {
		t.Fatalf("heartbeat while a download is running: %d %s", rr.Code, rr.Body)
	}
	close(w.release)
	<-done
}
