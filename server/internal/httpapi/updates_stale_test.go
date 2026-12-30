package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// A "running" record the updater is not working on must never refuse updates forever.
func TestStaleRunningRecordNeverLocksUpdates(t *testing.T) {
	for name, tc := range map[string]struct {
		ages []time.Duration // of the updater's records, newest first; negative = succeeded
		busy bool
		want int
	}{
		"older than a success":      {ages: []time.Duration{-time.Hour, 2 * time.Hour}, want: http.StatusAccepted},
		"newest but long abandoned": {ages: []time.Duration{4 * time.Hour}, want: http.StatusAccepted},
		"newest and fresh":          {ages: []time.Duration{time.Minute}, want: http.StatusConflict},
		"long but updater busy":     {ages: []time.Duration{4 * time.Hour}, busy: true, want: http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuided(t, true)
			g.up.busy = tc.busy
			for i, age := range tc.ages {
				r := updater.RunRecord{ID: "r" + string(rune('0'+i)), Product: "cendoryx", ToVersion: "0.5.5", Status: "running", StartedAt: g.now.Add(-age)}
				if age < 0 {
					done := g.now.Add(age)
					r.Status, r.StartedAt, r.FinishedAt = "succeeded", done, &done
				}
				g.up.history = append(g.up.history, r)
			}
			var page struct {
				Run *runProgressDTO `json:"run"`
			}
			_ = json.Unmarshal(g.do(http.MethodGet, "/v1/instance/updates", "").Body.Bytes(), &page)
			if (page.Run != nil) != (tc.want == http.StatusConflict) {
				t.Errorf("page run = %+v", page.Run)
			}
			if rr := g.approve("now"); rr.Code != tc.want {
				t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}

// The run is still open at the first tick after a rollback: its report must not wait an hour.
func TestFailureReportGoesOutSoonAfterTheRun(t *testing.T) {
	g := newGuided(t, true)
	run := func(id string, finished *time.Time) store.UpdateRun {
		status := "running"
		if finished != nil {
			status = "rolled_back"
		}
		return store.UpdateRun{ID: id, Product: "cendoryx", FromVersion: "0.5.5", ToVersion: "0.6.0", Trigger: "manual",
			Status: status, StartedAt: g.now.Add(-time.Minute), FinishedAt: finished}
	}
	var last time.Time
	send := func(step time.Duration) {
		g.now = g.now.Add(step)
		sendUpdateReports(context.Background(), g.opts, &last)
	}
	g.st.runs = []store.UpdateRun{run("00000000-0000-0000-0000-0000000000a1", nil)}
	send(0)
	done := g.now.Add(10 * time.Second)
	g.st.runs[0] = run(g.st.runs[0].ID, &done)
	send(30 * time.Second)
	if len(g.ls.reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(g.ls.reports))
	}

	// Unreachable: one try, then an hour's pause; a run that finishes later still gets its own try.
	g.ls.reportsDown = true
	done = g.now
	g.st.runs = []store.UpdateRun{run("00000000-0000-0000-0000-0000000000a2", &done)}
	send(30 * time.Second)
	send(30 * time.Second)
	if n := g.st.runs[0].ReportAttempts; n != 1 {
		t.Fatalf("attempts = %d, want 1", n)
	}
	later := g.now.Add(10 * time.Second)
	g.st.runs = append([]store.UpdateRun{run("00000000-0000-0000-0000-0000000000a3", &later)}, g.st.runs...)
	send(30 * time.Second)
	if g.st.runs[0].ReportAttempts != 1 || g.st.runs[1].ReportAttempts != 1 {
		t.Fatalf("attempts = %d and %d, want 1 and 1", g.st.runs[0].ReportAttempts, g.st.runs[1].ReportAttempts)
	}
	send(time.Hour)
	if g.st.runs[0].ReportAttempts != 2 || g.st.runs[1].ReportAttempts != 2 {
		t.Fatalf("attempts after an hour = %d and %d", g.st.runs[0].ReportAttempts, g.st.runs[1].ReportAttempts)
	}
}

// Closing a record a later attempt replaced is housekeeping: no result message, no report.
func TestSupersededRecordIsClosedQuietly(t *testing.T) {
	var ns fakeNotifySender
	smtp, from, to := "smtp.example:587", "noreply@example.com", "ops@example.com"
	key, _ := secretbox.NewKey()
	box, _ := secretbox.New(key)
	svc := settings.New(&settingsBackend{rows: map[string][]byte{}}, box, settings.Defaults())
	if _, err := svc.Apply(context.Background(), settings.Patch{SMTPAddr: &smtp, SMTPFrom: &from, AlertEmailTo: &to}, "admin", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	g := newGuided(t, true, func(o *Options) { o.Notify, o.InstanceSettings = &ns, svc })
	started, ended := g.now.Add(-2*time.Hour), g.now.Add(-time.Hour)
	g.st.runs = []store.UpdateRun{{ID: "00000000-0000-0000-0000-0000000000b1", Product: "cendoryx", FromVersion: "0.5.0", ToVersion: "0.5.5",
		Trigger: "manual", Status: "running", UpdaterRunID: "cut", StartedAt: started}}
	g.up.history = []updater.RunRecord{{ID: "cut", Product: "cendoryx", ToVersion: "0.5.5", Trigger: "manual", Status: "failed",
		StartedAt: started, FinishedAt: &ended, Detail: &updater.RunDetail{Superseded: true}}}
	reconcileUpdateRuns(context.Background(), g.opts)
	var last time.Time
	sendUpdateReports(context.Background(), g.opts, &last)
	if r := g.st.runs[0]; r.Status != "failed" || r.NotifiedAt == nil || reportable(r) {
		t.Fatalf("run = %+v", r)
	}
	if len(ns.msgs) != 0 || len(g.ls.reports) != 0 {
		t.Fatalf("messages %d reports %d", len(ns.msgs), len(g.ls.reports))
	}
}

// Short of space, every answer names the folder by a fixed code.
func TestShortDiskNamesTheFolder(t *testing.T) {
	g := newGuided(t, true)
	g.up.disk = updater.DiskReport{FreeBytes: 1, NeedBytes: 2, Folder: "temp"}
	rr := g.do(http.MethodGet, "/v1/instance/updates/checks?source=server", "")
	if !strings.Contains(rr.Body.String(), `"folder":"temp"`) {
		t.Fatalf("checks = %s", rr.Body.String())
	}
	finished := g.now.Add(-time.Minute)
	g.st.runs = []store.UpdateRun{{ID: "00000000-0000-0000-0000-0000000000d1", Product: "cendoryx", ToVersion: "0.6.0", Trigger: "manual",
		Status: "failed", StartedAt: finished, FinishedAt: &finished,
		UpdateRunEvidence: store.UpdateRunEvidence{ReasonCode: "disk_low", Detail: json.RawMessage(`{"disk_folder":"program"}`)}}}
	rr = g.do(http.MethodGet, "/v1/instance/updates", "")
	if !strings.Contains(rr.Body.String(), `"disk_folder":"program"`) {
		t.Fatalf("page = %s", rr.Body.String())
	}

	old := stagingDiskUsage
	defer func() { stagingDiskUsage = old }()
	stagingDiskUsage = func(string) (uint64, uint64, error) { return 10 << 30, 1 << 30, nil }
	if rr := g.upload(g.bundle(g.signer, "0.6.0")); !strings.Contains(rr.Body.String(), `"folder":"data"`) {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
}
