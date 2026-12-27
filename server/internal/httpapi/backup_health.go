package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// BackupRunner triggers and inspects installation backups (pilot plan Task 9).
type BackupRunner interface {
	Running() bool
	DefaultDestination() string
	RestoreInfo() backup.RestoreInfo
	RunNow(ctx context.Context, trigger, triggeredBy string) (store.BackupRun, error)
}

// backupAnswerWait is how long POST .../backups/run waits before answering 202; it must stay
// below the server's WriteTimeout (10 s).
var backupAnswerWait = 5 * time.Second

// backupMaxDuration only stops a hung pg_dump from holding the runner forever.
const backupMaxDuration = 2 * time.Hour

// BackupStore reads backup run history.
type BackupStore interface {
	ListBackupRuns(ctx context.Context, limit int) ([]store.BackupRun, error)
}

// HealthReader aggregates DB, notification queue, device and agent-version health metrics.
type HealthReader interface {
	InstanceHealthMetrics(ctx context.Context, now time.Time) (store.InstanceHealthMetrics, error)
}

type backupsListResponse struct {
	Runs       []store.BackupRun `json:"runs"`
	Running    bool              `json:"running"`
	DefaultDir string            `json:"default_dir"`
	// Restore is nil without a runner.
	Restore *backup.RestoreInfo `json:"restore,omitempty"`
}

type healthDatabaseDTO struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type healthDiskDTO struct {
	Path       string `json:"path"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	Error      string `json:"error,omitempty"`
}

type healthCertificatesDTO struct {
	ManagedPKI       bool    `json:"managed_pki"`
	ServerCANotAfter *string `json:"server_ca_not_after,omitempty"`
	DeviceCANotAfter *string `json:"device_ca_not_after,omitempty"`
	LeafNotAfter     *string `json:"leaf_not_after,omitempty"`
}

type instanceHealthResponse struct {
	Build         buildinfo.Info            `json:"build"`
	Identity      *identity.Public          `json:"identity,omitempty"`
	Database      healthDatabaseDTO         `json:"database"`
	Disk          healthDiskDTO             `json:"disk"`
	Certificates  healthCertificatesDTO     `json:"certificates"`
	Notifications store.NotificationHealth  `json:"notifications"`
	Devices       store.DeviceHealthSummary `json:"devices"`
	AgentVersions []store.AgentVersionCount `json:"agent_versions"`
	LastBackup    *store.BackupRun          `json:"last_backup,omitempty"`
	Provisioning  enrollmentConfigResponse  `json:"provisioning"`
	CheckedAt     string                    `json:"checked_at"`
}

func effectiveBuildInfo(opts Options) buildinfo.Info {
	if opts.BuildInfo != nil {
		v := strings.TrimSpace(opts.BuildInfo.Version)
		if v == "" {
			v = "dev"
		}
		return buildinfo.Info{
			Version: v,
			Commit:  strings.TrimSpace(opts.BuildInfo.Commit),
			BuiltAt: strings.TrimSpace(opts.BuildInfo.BuiltAt),
		}
	}
	return buildinfo.Current()
}

func registerBackupHealthRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil {
		return
	}
	if opts.BackupStore != nil || opts.BackupRunner != nil {
		mux.Handle("GET /v1/instance/backups", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			handleListBackups(w, r, opts)
		}))
		mux.Handle("POST /v1/instance/backups/run", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleRunBackupNow(w, r, opts, s)
		}), opts))
	}
	if opts.HealthReader != nil {
		mux.Handle("GET /v1/instance/health", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			handleInstanceHealth(w, r, opts)
		}))
	}
}

func handleListBackups(w http.ResponseWriter, r *http.Request, opts Options) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	out := backupsListResponse{Runs: []store.BackupRun{}}
	if opts.BackupRunner != nil {
		out.Running = opts.BackupRunner.Running()
		out.DefaultDir = opts.BackupRunner.DefaultDestination()
		info := opts.BackupRunner.RestoreInfo()
		out.Restore = &info
	}
	if opts.BackupStore != nil {
		runs, err := opts.BackupStore.ListBackupRuns(ctx, 30)
		if err != nil {
			writeStoreError(w, "list backups", err)
			return
		}
		if runs != nil {
			out.Runs = runs
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func handleRunBackupNow(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if opts.BackupRunner == nil {
		writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_configured", Reason: "backup runner is not configured"})
		return
	}
	// The backup runs on its own clock: a large database outlives both the server's write
	// deadline and any browser wait, so a slow one answers 202 and is followed in the list.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), backupMaxDuration)
	var run store.BackupRun
	var err error
	done := make(chan struct{})
	go func() {
		defer cancel()
		defer close(done)
		run, err = opts.BackupRunner.RunNow(ctx, "manual", "admin:"+s.Email)
		if err != nil && !errors.Is(err, backup.ErrAlreadyRunning) {
			slog.Warn("manual backup failed", "error", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(backupAnswerWait):
		writeJSON(w, http.StatusAccepted, statusResponse{Status: "running"})
		return
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, struct {
			Run store.BackupRun `json:"run"`
		}{Run: run})
	case errors.Is(err, backup.ErrAlreadyRunning):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: err.Error()})
	default:
		writeJSON(w, http.StatusBadGateway, struct {
			Status string          `json:"status"`
			Reason string          `json:"reason"`
			Run    store.BackupRun `json:"run"`
		}{Status: "backup_failed", Reason: err.Error(), Run: run})
	}
}

func handleInstanceHealth(w http.ResponseWriter, r *http.Request, opts Options) {
	now := opts.Now().UTC()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	out := instanceHealthResponse{
		Build:         effectiveBuildInfo(opts),
		AgentVersions: []store.AgentVersionCount{},
		CheckedAt:     now.Format(time.RFC3339),
	}
	if opts.Identity != nil {
		cur := opts.Identity.Current()
		if cur.ID == "" && opts.EnsureIdentity != nil && (opts.Setup == nil || !opts.Setup.Pending(r.Context())) {
			if ensured, err := opts.EnsureIdentity(ctx, "server:health-sync"); err == nil {
				cur = ensured
			}
		}
		if cur.ID != "" {
			pub := cur.Public()
			out.Identity = &pub
		}
	}

	if opts.HealthReader != nil {
		metrics, err := opts.HealthReader.InstanceHealthMetrics(ctx, now)
		if err != nil {
			out.Database.OK = false
			out.Database.Error = err.Error()
		} else {
			out.Database.OK = metrics.DatabaseOK
			out.Database.LatencyMS = metrics.DatabaseLatencyMS
			out.Notifications = metrics.Notifications
			out.Devices = metrics.Devices
			if metrics.AgentVersions != nil {
				out.AgentVersions = metrics.AgentVersions
			}
			out.LastBackup = metrics.LastBackup
		}
	}

	diskPath := opts.DiskPath
	if opts.InstanceSettings != nil {
		if bd := strings.TrimSpace(opts.InstanceSettings.Current().BackupDir); bd != "" {
			diskPath = bd
		}
	}
	out.Disk.Path = diskPath
	if diskPath != "" {
		total, free, err := backup.DiskUsage(diskPath)
		if err != nil {
			out.Disk.Error = err.Error()
		} else {
			out.Disk.TotalBytes = total
			out.Disk.FreeBytes = free
			if total >= free {
				out.Disk.UsedBytes = total - free
			}
		}
	}

	var serverCA, deviceCA, leaf *time.Time
	if opts.NetworkStatus != nil {
		st := opts.NetworkStatus()
		out.Certificates.ManagedPKI = st.ManagedPKI
		serverCA = st.ServerCANotAfter
		deviceCA = st.DeviceCANotAfter
		leaf = st.LeafNotAfter
	}
	if leaf == nil {
		leaf = opts.ServerTLSNotAfter
	}
	if deviceCA == nil {
		deviceCA = opts.DeviceCANotAfter
	}
	out.Certificates.ServerCANotAfter = formatOptionalRFC3339(serverCA)
	out.Certificates.DeviceCANotAfter = formatOptionalRFC3339(deviceCA)
	out.Certificates.LeafNotAfter = formatOptionalRFC3339(leaf)
	out.Provisioning = buildEnrollmentConfig(r, opts)

	writeJSON(w, http.StatusOK, out)
}

func formatOptionalRFC3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
