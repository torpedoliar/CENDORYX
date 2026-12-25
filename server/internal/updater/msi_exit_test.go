package updater

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// An MSI that fails before it stops the updater service must be finalized by the running
// updater, not only at its next start.
func TestMSIExitFinalizesRunWithoutRestart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.3.0"}`))
	}))
	defer srv.Close()

	for name, tc := range map[string]struct {
		log, want string
		code      int
	}{
		"backup failed": {
			log:  "WixQuietExec:  ERROR the update was stopped: the backup before it did not succeed\r\nInstallation success or error status: 1603.\r\n",
			code: 1603,
			want: "pre-update backup failed",
		},
		"no status in log": {log: "", code: 1620, want: "status 1620"},
	} {
		t.Run(name, func(t *testing.T) {
			prev := startMSIFn
			defer func() { startMSIFn = prev }()
			startMSIFn = func(_, logPath string, exited func(int)) error {
				if err := os.WriteFile(logPath, []byte(tc.log), 0o600); err != nil {
					return err
				}
				go exited(tc.code)
				return nil
			}
			e := &Engine{cfg: Config{DataDir: t.TempDir(), ReadyURL: srv.URL, VersionURL: srv.URL}, reconcileTimeout: time.Minute}
			rec := &RunRecord{ID: "run-1", FromVersion: "0.3.0", ToVersion: "0.4.0", StartedAt: time.Now().UTC()}
			if _, err := e.launchWindowsMSI(rec, "x.msi", nil); err != nil {
				t.Fatal(err)
			}

			var got RunRecord
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if h := e.History(); len(h) == 1 && h[0].Status != "running" {
					got = h[0]
					break
				}
			}
			if got.Status != "rolled_back" || !strings.Contains(got.ErrorMessage, tc.want) {
				t.Fatalf("run = %+v, want rolled_back with %q", got, tc.want)
			}
			if _, err := os.Stat(e.pendingPath()); !os.IsNotExist(err) {
				t.Fatalf("pending file left behind: %v", err)
			}
		})
	}
}
