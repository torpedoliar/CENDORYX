package updater

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// An MSI that ends while the updater service is still up must be finalized by the running
// updater, not only at its next start.
func TestMSIExitFinalizesRunWithoutRestart(t *testing.T) {
	const failed1603 = "Installation success or error status: 1603.\r\n"
	for name, tc := range map[string]struct {
		log        string
		code       int
		oldReplies int32 // requests answered by 0.3.0 before the server says 0.4.0
		reconcile  bool  // race a second ReconcilePending against the exit
		status     string
		want       string
	}{
		"backup failed": {
			log: "WixQuietExec:  2026-12-25T13:46:00Z FAILED: backups is a file\r\n" +
				"WixQuietExec:  ERROR the update was stopped: the backup before it did not succeed\r\n" + failed1603,
			code: 1603, oldReplies: 1 << 30, status: "rolled_back", want: "[installer: backups is a file]",
		},
		"no status in log": {code: 1620, oldReplies: 1 << 30, status: "rolled_back", want: "status 1620"},
		// 3010 is success that wants a reboot: keep waiting while the new version comes up.
		"reboot required": {
			log:  "Installation success or error status: 3010.\r\n",
			code: 3010, oldReplies: 4, status: "succeeded",
		},
		// The version that answers is the truth, whatever msiexec reported.
		"new version active despite 1603": {log: failed1603, code: 1603, status: "succeeded"},
		"exit races ReconcilePending": {
			log: failed1603, code: 1603, oldReplies: 1 << 30, reconcile: true,
			status: "rolled_back", want: "status 1603",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				v := "0.4.0"
				if requests.Add(1) <= tc.oldReplies {
					v = "0.3.0"
				}
				_, _ = w.Write([]byte(`{"version":"` + v + `"}`))
			}))
			defer srv.Close()

			var wg sync.WaitGroup
			prev := startMSIFn
			defer func() { startMSIFn = prev }()
			startMSIFn = func(_, logPath string, exited func(int)) error {
				if err := os.WriteFile(logPath, []byte(tc.log), 0o600); err != nil {
					return err
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					exited(tc.code)
				}()
				return nil
			}
			e := &Engine{cfg: Config{DataDir: t.TempDir(), ReadyURL: srv.URL, VersionURL: srv.URL}, reconcileTimeout: 20 * time.Second}
			rec := &RunRecord{ID: "run-1", FromVersion: "0.3.0", ToVersion: "0.4.0", StartedAt: time.Now().UTC()}
			if _, err := e.launchWindowsMSI(rec, "x.msi", nil); err != nil {
				t.Fatal(err)
			}
			if tc.reconcile {
				if err := e.ReconcilePending(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			wg.Wait()

			h := e.History()
			if len(h) != 1 || h[0].Status != tc.status || !strings.Contains(h[0].ErrorMessage, tc.want) {
				t.Fatalf("history = %+v, want one %s run with %q", h, tc.status, tc.want)
			}
			if _, err := os.Stat(e.pendingPath()); !os.IsNotExist(err) {
				t.Fatalf("pending file left behind: %v", err)
			}
		})
	}
}
