package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

type slowBackupRunner struct {
	fakeBackupRunner
	release chan struct{}
	done    chan error
	left    time.Duration
}

func (r *slowBackupRunner) RunNow(ctx context.Context, _, _ string) (store.BackupRun, error) {
	deadline, _ := ctx.Deadline()
	r.left = time.Until(deadline)
	select {
	case <-r.release:
	case <-ctx.Done():
	}
	r.done <- ctx.Err()
	return store.BackupRun{ID: "slow", Status: "succeeded"}, nil
}

// A backup that outlives the server WriteTimeout must not turn into a dropped connection
// (502 behind a proxy), and must keep running after the answer.
func TestBackupRunOutlivesTheServerWriteTimeout(t *testing.T) {
	defer func(d time.Duration) { backupAnswerWait = d }(backupAnswerWait)
	backupAnswerWait = 100 * time.Millisecond
	runner := &slowBackupRunner{release: make(chan struct{}), done: make(chan error, 1)}
	h, c, _ := instanceSettingsServerWith(t, true, func(o *Options) { o.BackupRunner = runner })
	srv := httptest.NewUnstartedServer(h)
	srv.Config.WriteTimeout = time.Second
	srv.Start()
	defer srv.Close()
	// Without the fix the handler sits on the backup until past the WriteTimeout.
	timer := time.AfterFunc(2*time.Second, func() { close(runner.release) })
	defer timer.Stop()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/instance/backups/run", nil)
	req.AddCookie(c)
	req.Header.Set("Origin", "http://localhost:5173")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("answer lost: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(string(body), `"running"`) {
		t.Fatalf("status=%d body=%s, want 202 running", resp.StatusCode, body)
	}
	select {
	case err := <-runner.done:
		if err != nil {
			t.Fatalf("backup context ended with the request: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backup never finished")
	}
	if runner.left <= 30*time.Minute {
		t.Fatalf("backup deadline %s: too short for a large database", runner.left)
	}
}
