package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// OfficialUpgrade is the production Upgrader. The bundle is fetched through the installation's
// authenticated, signed release channel (DownloadReleaseBundle verifies the server response and
// the bundle is checked by the updater before anything is applied), the update run is recorded
// first, and only then is the bundle handed to the updater.
type OfficialUpgrade struct {
	ServerURL   func(ctx context.Context) string
	Identity    func() identity.Identity
	Version     func() string
	UpdateStore interface {
		InsertUpdateRun(ctx context.Context, run store.UpdateRun) (store.UpdateRun, error)
		SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error
		FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error
	}
	Updater *updater.Client
	// ApplyFunc overrides the updater call in tests; nil uses Updater.Apply.
	ApplyFunc func(ctx context.Context, p updater.ApplyParams) (updater.RunRecord, error)
	// LicensePayload supplies the signed entitlement the updater checks the bundle against
	// (maintenance window, min version). A read error fails the task closed; (nil, nil) means
	// the installation has no license and the check is skipped. Production always wires it.
	LicensePayload func(ctx context.Context) (*license.Payload, error)
	Now            func() time.Time
	StageDir       string
}

// apply hands the verified bundle to the updater (or the test double).
func (u *OfficialUpgrade) apply(ctx context.Context, p updater.ApplyParams) (updater.RunRecord, error) {
	if u.ApplyFunc != nil {
		return u.ApplyFunc(ctx, p)
	}
	return u.Updater.Apply(ctx, p)
}

func (u *OfficialUpgrade) now() time.Time {
	if u.Now != nil {
		return u.Now().UTC()
	}
	return time.Now().UTC()
}

// releaseID extracts the validated release id from the task params.
func releaseID(task Task) (string, error) {
	var p struct {
		ReleaseID string `json:"release_id"`
	}
	if err := json.Unmarshal(task.Params, &p); err != nil || strings.TrimSpace(p.ReleaseID) == "" {
		return "", errors.New("upgrade task has no release_id")
	}
	return p.ReleaseID, nil
}

// RecordRun persists the update run (status running) before any bundle is applied. The trigger
// is "manual" because public.update_run only accepts manual|scheduled|upload|rollback; the
// central-task origin is carried by triggered_by and the remote task row instead.
func (u *OfficialUpgrade) RecordRun(ctx context.Context, task Task, _ string) (string, error) {
	from := ""
	if u.Version != nil {
		from = u.Version()
	}
	run, err := u.UpdateStore.InsertUpdateRun(ctx, store.UpdateRun{
		Product:     release.ProductCendoryx,
		FromVersion: from,
		Trigger:     "manual",
		Status:      "running",
		TriggeredBy: task.ApprovedBy,
		StartedAt:   u.now(),
	})
	if err != nil {
		return "", err
	}
	return run.ID, nil
}

// Apply downloads the official bundle, refuses an invalid one, and hands it to the updater.
func (u *OfficialUpgrade) Apply(ctx context.Context, task Task, runID string) (UpgradeRun, error) {
	relID, err := releaseID(task)
	if err != nil {
		return UpgradeRun{}, err
	}
	if u.ServerURL == nil || u.Updater == nil {
		return UpgradeRun{}, errors.New("upgrade path is not wired")
	}
	server := u.ServerURL(ctx)
	if server == "" {
		return UpgradeRun{}, errors.New("this installation is not connected to a license server")
	}
	dir := u.StageDir
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.CreateTemp(dir, "cdx-task-upg-*.tar.gz")
	if err != nil {
		return UpgradeRun{}, err
	}
	staged := f.Name()
	_ = f.Close()
	defer os.Remove(staged)

	from := ""
	if u.Version != nil {
		from = u.Version()
	}
	if err := licenseserver.DownloadReleaseBundle(ctx, server, u.Identity(), relID, from, staged, u.now()); err != nil {
		return UpgradeRun{}, fmt.Errorf("bundle download refused: %w", err)
	}
	bundle, err := os.Open(staged)
	if err != nil {
		return UpgradeRun{}, err
	}
	defer bundle.Close()
	return u.applyStagedBundle(ctx, bundle, runID, from)
}

// applyStagedBundle hands an already-downloaded bundle to the updater: it forwards the license
// payload the updater checks entitlement with, persists the updater run id as soon as it is
// known, and never claims the swap finished when the daemon only accepted it.
func (u *OfficialUpgrade) applyStagedBundle(ctx context.Context, bundle io.Reader, runID, from string) (UpgradeRun, error) {
	var lp *license.Payload
	if u.LicensePayload != nil {
		// A license that cannot be read fails the task before anything is applied.
		payload, err := u.LicensePayload(ctx)
		if err != nil {
			return UpgradeRun{}, fmt.Errorf("read license payload: %w", err)
		}
		lp = payload
	}
	run, err := u.apply(ctx, updater.ApplyParams{
		Filename:       "cendoryx-update.tar.gz",
		Bundle:         bundle,
		Trigger:        "manual",
		CurrentVersion: from,
		LicensePayload: lp,
		Async:          true,
	})
	if err != nil {
		return UpgradeRun{}, err
	}
	// Persist the updater's run id immediately: the async swap continues after this function
	// returns, and the reconciliation needs the id to match the row to the updater's record.
	if run.ID != "" || run.ToVersion != "" {
		if err := u.UpdateStore.SetUpdaterRunID(ctx, runID, run.ID, run.ToVersion); err != nil {
			return UpgradeRun{}, fmt.Errorf("record updater run id: %w", err)
		}
	}
	return UpgradeRun{ID: run.ID, ToVersion: run.ToVersion, Applied: run.Status == "succeeded"}, nil
}

// FailRun marks the recorded run failed when the bundle never reached apply.
func (u *OfficialUpgrade) FailRun(ctx context.Context, runID, reason string) error {
	if runID == "" {
		return nil
	}
	msg := reason
	if len(msg) > 500 {
		msg = msg[:500]
	}
	return u.UpdateStore.FinishUpdateRun(ctx, runID, "failed", "", "", "", msg, u.now())
}

var _ = license.KeyRing{}
