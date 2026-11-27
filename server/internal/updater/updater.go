package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/jackc/pgx/v5/pgxpool"
)

var exitFn = os.Exit
var targetOS = runtime.GOOS

// SetExitFnForTest overrides process exit during self-update tests and returns a restore callback.
func SetExitFnForTest(fn func(int)) func() {
	prev := exitFn
	if fn == nil {
		exitFn = os.Exit
	} else {
		exitFn = fn
	}
	return func() { exitFn = prev }
}

// SetTargetOSForTest overrides OS gating in rollback tests and returns a restore callback.
func SetTargetOSForTest(goos string) func() {
	prev := targetOS
	if goos == "" {
		targetOS = runtime.GOOS
	} else {
		targetOS = goos
	}
	return func() { targetOS = prev }
}

// ServiceController stops and starts the supervised target service or daemon.
type ServiceController interface {
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
}

// DockerRunner pulls verified digest images and updates Compose containers.
type DockerRunner interface {
	Pull(ctx context.Context, imageRef string) error
	ImageDigest(ctx context.Context, imageRef string) (string, error)
	ComposeUp(ctx context.Context, composeFile, serviceName, imageRef string) error
}

type RunRecord struct {
	ID                string     `json:"id"`
	Product           string     `json:"product"`
	FromVersion       string     `json:"from_version"`
	ToVersion         string     `json:"to_version"`
	Channel           string     `json:"channel"`
	Trigger           string     `json:"trigger"`
	Status            string     `json:"status"` // running | succeeded | rolled_back | failed
	MigrationsApplied bool       `json:"migrations_applied"`
	DBRestored        bool       `json:"db_restored"`
	BackupFile        string     `json:"backup_file,omitempty"`
	ErrorMessage      string     `json:"error_message,omitempty"`
	StartedAt         time.Time  `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}

type Engine struct {
	cfg           Config
	keys          license.KeyRing
	svc           ServiceController
	docker        DockerRunner
	skipDBForTest bool

	mu        sync.Mutex
	busy      bool
	lastImage string
	history   []RunRecord
}

func NewEngine(cfg Config, keys license.KeyRing, svc ServiceController) *Engine {
	if svc == nil && cfg.Mode == "native" && cfg.TargetService != "" {
		svc = &OSServiceController{ServiceName: cfg.TargetService}
	}
	e := &Engine{
		cfg:       cfg,
		keys:      keys,
		svc:       svc,
		docker:    &CLIDockerRunner{},
		lastImage: cfg.PrevImage,
	}
	e.loadHistory()
	return e
}

func (e *Engine) SetDockerRunner(d DockerRunner) { e.docker = d }
func (e *Engine) SetSkipDBForTest(v bool)        { e.skipDBForTest = v }

func (e *Engine) History() []RunRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]RunRecord, len(e.history))
	copy(out, e.history)
	return out
}

func (e *Engine) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.busy
}

func (e *Engine) historyPath() string {
	return filepath.Join(e.cfg.DataDir, "updater-history.json")
}

func (e *Engine) loadHistory() {
	raw, err := os.ReadFile(e.historyPath())
	if err != nil {
		return
	}
	var list []RunRecord
	if json.Unmarshal(raw, &list) == nil {
		e.history = list
	}
}

func (e *Engine) saveHistoryLocked() {
	if e.cfg.DataDir == "" {
		return
	}
	_ = os.MkdirAll(e.cfg.DataDir, 0o750)
	if len(e.history) > 50 {
		e.history = e.history[:50]
	}
	b, err := json.MarshalIndent(e.history, "", "  ")
	if err != nil {
		return
	}
	tmp := e.historyPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, e.historyPath())
	}
}

func (e *Engine) recordRun(rec RunRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.history {
		if e.history[i].ID == rec.ID {
			e.history[i] = rec
			e.saveHistoryLocked()
			return
		}
	}
	e.history = append([]RunRecord{rec}, e.history...)
	e.saveHistoryLocked()
}

type preparedBundle struct {
	manifest release.Manifest
	stageDir string
	rec      RunRecord
}

func (e *Engine) prepareBundleLocked(ctx context.Context, r io.ReaderAt, size int64, filename, trigger, currentVersion string, lic *license.Payload) (*preparedBundle, RunRecord, error) {
	now := time.Now().UTC()
	rec := RunRecord{
		ID:          newRunID(),
		Product:     e.cfg.Product,
		FromVersion: currentVersion,
		Trigger:     trigger,
		Status:      "running",
		StartedAt:   now,
	}
	fail := func(err error) (*preparedBundle, RunRecord, error) {
		t := time.Now().UTC()
		rec.Status = "failed"
		rec.FinishedAt = &t
		if err != nil {
			rec.ErrorMessage = err.Error()
		}
		e.recordRun(rec)
		return nil, rec, err
	}

	if e.keys.Len() == 0 {
		return fail(release.ErrNoReleaseKey)
	}
	stageDir, err := os.MkdirTemp("", "cdx-upd-*")
	if err != nil {
		return fail(err)
	}

	// 1. Verify signature & artifact SHA-256s in bundle
	m, err := release.VerifyAndExtractBundle(r, size, filename, stageDir, e.keys)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return fail(err)
	}
	rec.ToVersion = m.Version
	rec.Channel = m.Channel
	if m.Product != e.cfg.Product {
		_ = os.RemoveAll(stageDir)
		return fail(fmt.Errorf("bundle product %q does not match updater product %q", m.Product, e.cfg.Product))
	}
	if err := release.CheckEntitlement(m, currentVersion, lic, now); err != nil {
		_ = os.RemoveAll(stageDir)
		return fail(err)
	}

	// 2. Pre-flight: disk space + DB connectivity
	if e.cfg.DataDir != "" {
		_ = os.MkdirAll(e.cfg.DataDir, 0o750)
		free, err := freeDiskBytes(e.cfg.DataDir)
		if err == nil && e.cfg.MinDiskBytes > 0 && free < e.cfg.MinDiskBytes {
			_ = os.RemoveAll(stageDir)
			return fail(fmt.Errorf("insufficient disk space: %d bytes free, need %d", free, e.cfg.MinDiskBytes))
		}
	}
	if !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		if err := pingDB(ctx, e.cfg.DatabaseURL); err != nil {
			_ = os.RemoveAll(stageDir)
			return fail(fmt.Errorf("database pre-flight failed: %w", err))
		}
	}
	e.recordRun(rec)
	return &preparedBundle{manifest: m, stageDir: stageDir, rec: rec}, rec, nil
}

func (e *Engine) executePrepared(ctx context.Context, p *preparedBundle) (RunRecord, error) {
	defer os.RemoveAll(p.stageDir)
	rec := p.rec
	finish := func(status string, err error) (RunRecord, error) {
		t := time.Now().UTC()
		rec.Status = status
		rec.FinishedAt = &t
		if err != nil {
			rec.ErrorMessage = err.Error()
		}
		e.recordRun(rec)
		return rec, err
	}
	if e.cfg.Mode == "docker" {
		return e.applyDocker(ctx, p.manifest, &rec, finish)
	}
	return e.applyNative(ctx, p.manifest, p.stageDir, &rec, finish)
}

// ApplyBundle executes the verified transactional update from an offline bundle (.zip/.tar.gz).
func (e *Engine) ApplyBundle(ctx context.Context, r io.ReaderAt, size int64, filename, trigger, currentVersion string, lic *license.Payload) (RunRecord, error) {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return RunRecord{}, errors.New("another update is already running")
	}
	e.busy = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.busy = false
		e.mu.Unlock()
	}()

	prep, rec, err := e.prepareBundleLocked(ctx, r, size, filename, trigger, currentVersion, lic)
	if err != nil {
		return rec, err
	}
	return e.executePrepared(ctx, prep)
}

// StartBundleAsync verifies the bundle and pre-flight checks synchronously, then runs swap/restart
// asynchronously so the caller HTTP process can reply cleanly before being stopped.
func (e *Engine) StartBundleAsync(ctx context.Context, r io.ReaderAt, size int64, filename, trigger, currentVersion string, lic *license.Payload) (RunRecord, error) {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return RunRecord{}, errors.New("another update is already running")
	}
	e.busy = true
	e.mu.Unlock()

	prep, rec, err := e.prepareBundleLocked(ctx, r, size, filename, trigger, currentVersion, lic)
	if err != nil {
		e.mu.Lock()
		e.busy = false
		e.mu.Unlock()
		return rec, err
	}
	go func() {
		defer func() {
			e.mu.Lock()
			e.busy = false
			e.mu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, _ = e.executePrepared(bgCtx, prep)
	}()
	return rec, nil
}

// RollbackAvailable reports whether a manual native Linux rollback to the previous version is ready.
func (e *Engine) RollbackAvailable() (bool, string) {
	if e.Busy() {
		return false, ""
	}
	targetVer, _, err := e.checkRollback()
	if err != nil {
		return false, ""
	}
	return true, targetVer
}

// Rollback restores the previous native binaries (.old) without reverting database migrations.
func (e *Engine) Rollback(ctx context.Context, trigger string) (RunRecord, error) {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return RunRecord{Status: "failed"}, errors.New("another update is already running")
	}
	e.busy = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.busy = false
		e.mu.Unlock()
	}()

	rec, err := e.prepareRollback(trigger)
	if err != nil {
		return rec, err
	}
	return e.executeRollback(ctx, rec)
}

// StartRollbackAsync validates rollback eligibility synchronously, then swaps and restarts asynchronously.
func (e *Engine) StartRollbackAsync(ctx context.Context, trigger string) (RunRecord, error) {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return RunRecord{Status: "failed"}, errors.New("another update is already running")
	}
	e.busy = true
	e.mu.Unlock()

	rec, err := e.prepareRollback(trigger)
	if err != nil {
		e.mu.Lock()
		e.busy = false
		e.mu.Unlock()
		return rec, err
	}
	go func() {
		defer func() {
			e.mu.Lock()
			e.busy = false
			e.mu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, _ = e.executeRollback(bgCtx, rec)
	}()
	return rec, nil
}

func (e *Engine) checkRollback() (targetVer, currentVer string, err error) {
	if e.cfg.Mode != "native" || targetOS == "windows" {
		return "", "", errors.New("rollback not supported in this mode")
	}
	if e.cfg.BinDir == "" {
		return "", "", errors.New("updater bin_dir is not configured")
	}
	hist := e.History()
	if len(hist) == 0 {
		return "", "", errors.New("no update history available for rollback")
	}
	last := hist[0]
	if last.Status != "succeeded" || last.FromVersion == "" || last.ToVersion == "" {
		return "", "", errors.New("latest update run is not a succeeded upgrade")
	}
	for _, name := range targetBinaryNames(e.cfg.Product) {
		oldPath := filepath.Join(e.cfg.BinDir, name+".old")
		if st, serr := os.Stat(oldPath); serr != nil || st.IsDir() {
			return "", "", fmt.Errorf("missing backup binary %s.old", name)
		}
	}
	activeVer, verr := fetchActiveVersion(e.cfg.VersionURL)
	if verr != nil {
		return "", "", fmt.Errorf("check active version: %w", verr)
	}
	if strings.TrimPrefix(strings.TrimSpace(activeVer), "v") != strings.TrimPrefix(strings.TrimSpace(last.ToVersion), "v") {
		return "", "", fmt.Errorf("active version %q does not match latest update %q", activeVer, last.ToVersion)
	}
	return last.FromVersion, last.ToVersion, nil
}

func (e *Engine) prepareRollback(trigger string) (RunRecord, error) {
	if strings.TrimSpace(trigger) == "" {
		trigger = "rollback"
	}
	targetVer, currentVer, err := e.checkRollback()
	if err != nil {
		return RunRecord{
			Product:      e.cfg.Product,
			Trigger:      trigger,
			Status:       "failed",
			ErrorMessage: err.Error(),
		}, err
	}
	rec := RunRecord{
		ID:          newRunID(),
		Product:     e.cfg.Product,
		FromVersion: currentVer,
		ToVersion:   targetVer,
		Trigger:     trigger,
		Status:      "running",
		StartedAt:   time.Now().UTC(),
	}
	e.recordRun(rec)
	return rec, nil
}

func (e *Engine) executeRollback(ctx context.Context, rec RunRecord) (RunRecord, error) {
	finish := func(status string, err error) (RunRecord, error) {
		t := time.Now().UTC()
		rec.Status = status
		rec.FinishedAt = &t
		if err != nil {
			rec.ErrorMessage = err.Error()
		}
		e.recordRun(rec)
		return rec, err
	}

	bins := targetBinaryNames(e.cfg.Product)
	if e.svc != nil {
		if err := e.svc.Stop(ctx); err != nil {
			return finish("failed", fmt.Errorf("stop service: %w", err))
		}
	}

	failAndRevert := func(cause error) (RunRecord, error) {
		if e.svc != nil {
			_ = e.svc.Stop(context.Background())
		}
		revertRollbackBinaries(e.cfg.BinDir, bins)
		if e.svc != nil {
			_ = e.svc.Start(context.Background())
			_ = e.waitReady(context.Background(), "")
		}
		return finish("failed", cause)
	}

	if err := swapRollbackBinaries(e.cfg.BinDir, bins); err != nil {
		return failAndRevert(fmt.Errorf("swap rollback binaries: %w", err))
	}
	if e.svc != nil {
		if err := e.svc.Start(ctx); err != nil {
			return failAndRevert(fmt.Errorf("start service: %w", err))
		}
	}
	if err := e.waitReady(ctx, rec.ToVersion); err != nil {
		return failAndRevert(fmt.Errorf("health check failed: %w", err))
	}
	cleanupRollbackTemps(e.cfg.BinDir, bins)
	return finish("succeeded", nil)
}

func fetchActiveVersion(versionURL string) (string, error) {
	if strings.TrimSpace(versionURL) == "" {
		return "", errors.New("version URL is not configured")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(versionURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("version URL returned HTTP %d", resp.StatusCode)
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v); err != nil {
		return "", err
	}
	if strings.TrimSpace(v.Version) == "" {
		return "", errors.New("empty version from target")
	}
	return v.Version, nil
}

func (e *Engine) applyNative(ctx context.Context, m release.Manifest, stageDir string, rec *RunRecord, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	// Extract target OS/arch package from stageDir into pkgStage
	pkgStage := filepath.Join(stageDir, "_pkg")
	if err := e.extractPlatformPackage(m, stageDir, pkgStage); err != nil {
		return finish("failed", err)
	}
	bins, err := findTargetBinaries(e.cfg.Product, pkgStage)
	if err != nil {
		return finish("failed", err)
	}
	newMigDir := findMigrationsDir(e.cfg.Product, pkgStage)

	// 3. Automatic backup (DB dump + snapshot)
	backupDir := filepath.Join(e.cfg.DataDir, "updater-backups")
	_ = os.MkdirAll(backupDir, 0o750)
	dumpPath := filepath.Join(backupDir, fmt.Sprintf("pre-update-%s.dump", rec.StartedAt.Format("20060102T150405Z")))
	if !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		if err := e.pgDump(ctx, dumpPath); err != nil {
			return finish("failed", fmt.Errorf("pre-update backup failed: %w", err))
		}
		rec.BackupFile = filepath.Base(dumpPath)
	}

	// 4. Stop target service
	if e.svc != nil {
		if err := e.svc.Stop(ctx); err != nil {
			return finish("failed", fmt.Errorf("stop service: %w", err))
		}
	}

	swappedBins := false
	swappedMigs := false
	migBackupDir := filepath.Join(backupDir, fmt.Sprintf("mig-old-%s", rec.ID[:8]))
	rollback := func(cause error) (RunRecord, error) {
		slog.Warn("update failed; rolling back", "product", e.cfg.Product, "to", m.Version, "error", cause)
		if e.svc != nil {
			_ = e.svc.Stop(context.Background())
		}
		if swappedBins {
			restoreOldBinaries(e.cfg.BinDir, bins)
		}
		if swappedMigs && newMigDir != "" {
			_ = os.RemoveAll(e.cfg.MigrationsDir)
			_ = copyDir(migBackupDir, e.cfg.MigrationsDir)
		}
		if rec.MigrationsApplied && !e.skipDBForTest && e.cfg.DatabaseURL != "" {
			if rerr := e.pgRestore(context.Background(), dumpPath); rerr == nil {
				rec.DBRestored = true
			} else {
				slog.Error("database restore during rollback failed", "error", rerr)
				cause = fmt.Errorf("%w (also DB restore failed: %v)", cause, rerr)
			}
		}
		if e.svc != nil {
			_ = e.svc.Start(context.Background())
			_ = e.waitReady(context.Background(), "")
		}
		return finish("rolled_back", cause)
	}

	// 5. Swap binaries (keeping .old) + migrations
	if err := swapBinaries(e.cfg.BinDir, bins); err != nil {
		return rollback(fmt.Errorf("swap binaries: %w", err))
	}
	swappedBins = true

	if newMigDir != "" && e.cfg.MigrationsDir != "" {
		_ = os.RemoveAll(migBackupDir)
		if _, err := os.Stat(e.cfg.MigrationsDir); err == nil {
			if err := copyDir(e.cfg.MigrationsDir, migBackupDir); err != nil {
				return rollback(fmt.Errorf("backup migrations: %w", err))
			}
		}
		if err := syncMigrationSQL(newMigDir, e.cfg.MigrationsDir); err != nil {
			return rollback(fmt.Errorf("install migrations: %w", err))
		}
		swappedMigs = true
	}

	// 6. Run migrations
	if !e.skipDBForTest && e.cfg.DatabaseURL != "" && e.cfg.MigrationsDir != "" {
		appliedAny, merr := e.applyMigrations(ctx, pkgStage)
		if appliedAny {
			rec.MigrationsApplied = true
		}
		if merr != nil {
			rec.MigrationsApplied = true // ensure DB is restored to clean pre-update state
			return rollback(fmt.Errorf("migration failed: %w", merr))
		}
	}

	// 7. Start target service
	if e.svc != nil {
		if err := e.svc.Start(ctx); err != nil {
			return rollback(fmt.Errorf("start service: %w", err))
		}
	}

	// 8. Health & version check (/readyz + /v1/version)
	if err := e.waitReady(ctx, m.Version); err != nil {
		return rollback(fmt.Errorf("health check failed: %w", err))
	}

	// 9. Post-success: publish signed Android agent APK to pilot catalog across all active tenants
	if e.cfg.Product == release.ProductCendoryx && m.Android != nil && e.cfg.APKDir != "" && !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		apkName := findAPKArtifactFilename(m)
		if apkName != "" {
			if perr := publishPilotAPKAllTenants(ctx, e.cfg.DatabaseURL, e.cfg.APKDir, filepath.Join(stageDir, apkName)); perr != nil {
				slog.Warn("publish pilot agent APK to tenant catalogs failed", "error", perr)
			}
		}
	}

	// 10. Linux native self-update of cendoryx-updater after target is healthy.
	if runtime.GOOS == "linux" && e.cfg.BinDir != "" {
		if updBin := findFileRecursive(pkgStage, "cendoryx-updater"); updBin != "" {
			var res RunRecord
			var ferr error
			if serr := selfUpdateUpdater(e.cfg.BinDir, updBin, func() {
				res, ferr = finish("succeeded", nil)
			}); serr != nil {
				slog.Warn("self-update cendoryx-updater failed", "error", serr)
			} else {
				return res, ferr
			}
		}
	}

	return finish("succeeded", nil)
}

// SelfUpdateUpdater replaces cendoryx-updater in binDir, keeps .old, runs beforeExit, and exits with code 3.
func SelfUpdateUpdater(binDir, srcBin string, beforeExit func()) error {
	return selfUpdateUpdater(binDir, srcBin, beforeExit)
}

func selfUpdateUpdater(binDir, srcBin string, beforeExit func()) error {
	if binDir == "" || srcBin == "" {
		return nil
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(binDir, "cendoryx-updater")
	newPath := dst + ".new"
	oldPath := dst + ".old"
	if err := copyFileMode(srcBin, newPath, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		_ = os.Remove(oldPath)
		if err := os.Rename(dst, oldPath); err != nil {
			_ = os.Remove(newPath)
			return err
		}
	}
	if err := os.Rename(newPath, dst); err != nil {
		if _, serr := os.Stat(oldPath); serr == nil {
			_ = os.Rename(oldPath, dst)
		}
		_ = os.Remove(newPath)
		return err
	}
	if beforeExit != nil {
		beforeExit()
	}
	exitFn(3)
	return nil
}

func (e *Engine) applyDocker(ctx context.Context, m release.Manifest, rec *RunRecord, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	var dockerArt *release.ArtifactSpec
	for i := range m.Artifacts {
		if m.Artifacts[i].Kind == "docker" {
			dockerArt = &m.Artifacts[i]
			break
		}
	}
	if dockerArt == nil {
		return finish("failed", errors.New("manifest contains no docker digest artifact"))
	}
	if e.docker == nil {
		return finish("failed", errors.New("docker runner unavailable"))
	}
	if err := e.docker.Pull(ctx, dockerArt.Filename); err != nil {
		return finish("failed", fmt.Errorf("docker pull failed: %w", err))
	}
	gotDigest, err := e.docker.ImageDigest(ctx, dockerArt.Filename)
	if err != nil || !strings.EqualFold(strings.TrimSpace(gotDigest), strings.TrimSpace(dockerArt.Digest)) {
		return finish("failed", fmt.Errorf("docker digest mismatch: got %q want %q (%v)", gotDigest, dockerArt.Digest, err))
	}

	backupDir := filepath.Join(e.cfg.DataDir, "updater-backups")
	_ = os.MkdirAll(backupDir, 0o750)
	dumpPath := filepath.Join(backupDir, fmt.Sprintf("pre-update-%s.dump", rec.StartedAt.Format("20060102T150405Z")))
	if !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		if err := e.pgDump(ctx, dumpPath); err != nil {
			return finish("failed", fmt.Errorf("pre-update backup failed: %w", err))
		}
		rec.BackupFile = filepath.Base(dumpPath)
	}

	prevImg := e.lastImage
	if err := e.docker.ComposeUp(ctx, e.cfg.ComposeFile, e.cfg.DockerService, dockerArt.Filename); err != nil {
		if prevImg != "" {
			_ = e.docker.ComposeUp(context.Background(), e.cfg.ComposeFile, e.cfg.DockerService, prevImg)
		}
		return finish("rolled_back", fmt.Errorf("docker compose up failed: %w", err))
	}
	if err := e.waitReady(ctx, m.Version); err != nil {
		if prevImg != "" {
			_ = e.docker.ComposeUp(context.Background(), e.cfg.ComposeFile, e.cfg.DockerService, prevImg)
		}
		if rec.MigrationsApplied && !e.skipDBForTest && e.cfg.DatabaseURL != "" {
			if e.pgRestore(context.Background(), dumpPath) == nil {
				rec.DBRestored = true
			}
		}
		return finish("rolled_back", fmt.Errorf("health check failed: %w", err))
	}
	e.lastImage = dockerArt.Filename
	return finish("succeeded", nil)
}

func (e *Engine) waitReady(ctx context.Context, wantVersion string) error {
	timeout := e.cfg.HealthTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		resp, err := client.Get(e.cfg.ReadyURL)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if wantVersion == "" {
					return nil
				}
				vresp, verr := client.Get(e.cfg.VersionURL)
				if verr == nil {
					var v struct {
						Version string `json:"version"`
					}
					derr := json.NewDecoder(io.LimitReader(vresp.Body, 4096)).Decode(&v)
					_ = vresp.Body.Close()
					if derr == nil && strings.TrimPrefix(strings.TrimSpace(v.Version), "v") == strings.TrimPrefix(strings.TrimSpace(wantVersion), "v") {
						return nil
					}
					lastErr = fmt.Errorf("version mismatch: got %q want %q", v.Version, wantVersion)
				} else {
					lastErr = verr
				}
			} else {
				lastErr = fmt.Errorf("readyz returned HTTP %d", resp.StatusCode)
			}
		} else {
			lastErr = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("timed out waiting for /readyz")
	}
	return lastErr
}

func (e *Engine) pgTool(name string) string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if e.cfg.PgBinDir != "" {
		return filepath.Join(e.cfg.PgBinDir, name+ext)
	}
	return name + ext
}

func pingDB(ctx context.Context, dbURL string) error {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(c, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return pool.Ping(c)
}

func (e *Engine) pgDump(ctx context.Context, outPath string) error {
	cmd := exec.CommandContext(ctx, e.pgTool("pg_dump"), "-Fc", "-f", outPath, "-d", e.cfg.DatabaseURL)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (e *Engine) pgRestore(ctx context.Context, dumpPath string) error {
	// Terminate active sessions & recreate schemas cleanly so partial failed DDL vanishes.
	resetSQL := `
SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid();
DROP SCHEMA IF EXISTS cendoryx_deploy CASCADE;
DROP SCHEMA IF EXISTS public CASCADE;
CREATE SCHEMA public AUTHORIZATION CURRENT_USER;
`
	cmdReset := exec.CommandContext(ctx, e.pgTool("psql"), "-v", "ON_ERROR_STOP=1", "-c", resetSQL, "-d", e.cfg.DatabaseURL)
	if out, err := cmdReset.CombinedOutput(); err != nil {
		return fmt.Errorf("reset schema: %v: %s", err, strings.TrimSpace(string(out)))
	}
	cmdRestore := exec.CommandContext(ctx, e.pgTool("pg_restore"), "--no-owner", "-d", e.cfg.DatabaseURL, dumpPath)
	if out, err := cmdRestore.CombinedOutput(); err != nil {
		return fmt.Errorf("pg_restore: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (e *Engine) applyMigrations(ctx context.Context, pkgStage string) (bool, error) {
	entries, err := os.ReadDir(e.cfg.MigrationsDir)
	if err != nil {
		return false, err
	}
	var sqlFiles []string
	for _, de := range entries {
		if !de.IsDir() && strings.HasSuffix(strings.ToLower(de.Name()), ".sql") {
			sqlFiles = append(sqlFiles, de.Name())
		}
	}
	sort.Strings(sqlFiles)

	pool, err := pgxpool.New(ctx, e.cfg.DatabaseURL)
	if err != nil {
		return false, err
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS cendoryx_deploy;
		CREATE TABLE IF NOT EXISTS cendoryx_deploy.applied_migration (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC;`); err != nil {
		return false, err
	}
	rows, err := pool.Query(ctx, `SELECT name FROM cendoryx_deploy.applied_migration`)
	if err != nil {
		return false, err
	}
	applied := map[string]bool{}
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			applied[name] = true
		}
	}
	rows.Close()

	ranAny := false
	for _, fname := range sqlFiles {
		if applied[fname] {
			continue
		}
		ranAny = true
		fpath := filepath.Join(e.cfg.MigrationsDir, fname)
		cmd := exec.CommandContext(ctx, e.pgTool("psql"), "-v", "ON_ERROR_STOP=1", "-q", "-f", fpath, "-d", e.cfg.DatabaseURL)
		if out, err := cmd.CombinedOutput(); err != nil {
			return true, fmt.Errorf("%s: %v: %s", fname, err, strings.TrimSpace(string(out)))
		}
		if _, err := pool.Exec(ctx, `INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ($1) ON CONFLICT DO NOTHING`, fname); err != nil {
			return true, err
		}
	}
	if ranAny {
		roleSQL := e.cfg.AppRoleSQL
		roleBase := "app-role.sql"
		if e.cfg.Product == release.ProductLicenseServer {
			roleBase = "license-server-role.sql"
		}
		if candidate := findFileRecursive(pkgStage, roleBase); candidate != "" {
			roleSQL = candidate
		}
		if roleSQL != "" {
			if _, serr := os.Stat(roleSQL); serr == nil {
				cmd := exec.CommandContext(ctx, e.pgTool("psql"), "-v", "ON_ERROR_STOP=1", "-q", "-f", roleSQL, "-d", e.cfg.DatabaseURL)
				if out, err := cmd.CombinedOutput(); err != nil {
					return true, fmt.Errorf("%s: %v: %s", roleBase, err, strings.TrimSpace(string(out)))
				}
			}
		}
	}
	return ranAny, nil
}

func (e *Engine) extractPlatformPackage(m release.Manifest, stageDir, pkgStage string) error {
	if err := os.MkdirAll(pkgStage, 0o750); err != nil {
		return err
	}
	var chosen *release.ArtifactSpec
	for i := range m.Artifacts {
		a := &m.Artifacts[i]
		if a.Kind == "apk" || a.Kind == "docker" {
			continue
		}
		if a.OS != runtime.GOOS {
			continue
		}
		if a.OS == "linux" && a.Arch != runtime.GOARCH {
			continue
		}
		p := filepath.Join(stageDir, a.Filename)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		chosen = a
		if a.Variant == "offline" {
			break // prefer offline if both present
		}
	}
	if chosen == nil {
		return fmt.Errorf("bundle has no installable artifact for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	src := filepath.Join(stageDir, chosen.Filename)
	switch chosen.Kind {
	case "tar.gz":
		return unpackTarGzSafe(src, pkgStage)
	case "zip":
		return unpackZipSafe(src, pkgStage)
	case "msi":
		cmd := exec.Command("msiexec.exe", "/a", src, "/qn", "TARGETDIR="+pkgStage)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("msi extract failed: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("unsupported package kind %q", chosen.Kind)
	}
}

func targetBinaryNames(product string) []string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if product == release.ProductLicenseServer {
		return []string{"cendoryx-license-server" + ext}
	}
	return []string{"cendoryx" + ext, "cendoryx-admin" + ext}
}

func findTargetBinaries(product, root string) (map[string]string, error) {
	want := targetBinaryNames(product)
	found := make(map[string]string, len(want))
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		for _, w := range want {
			if strings.EqualFold(d.Name(), w) {
				found[w] = p
			}
		}
		return nil
	})
	for _, w := range want {
		if found[w] == "" {
			return nil, fmt.Errorf("package missing required binary %s", w)
		}
	}
	return found, nil
}

func findMigrationsDir(product, root string) string {
	dirName := "migrations"
	if product == release.ProductLicenseServer {
		dirName = "migrations-central"
	}
	var hit string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if d.Name() == dirName {
			hit = p
			return filepath.SkipAll
		}
		return nil
	})
	return hit
}

func findFileRecursive(root, filename string) string {
	var hit string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == filename {
			hit = p
			return filepath.SkipAll
		}
		return nil
	})
	return hit
}

func swapBinaries(binDir string, newBins map[string]string) error {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	for name, src := range newBins {
		dst := filepath.Join(binDir, name)
		old := dst + ".old"
		_ = os.Remove(old)
		if _, err := os.Stat(dst); err == nil {
			var rerr error
			for i := 0; i < 12; i++ {
				rerr = os.Rename(dst, old)
				if rerr == nil {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if rerr != nil {
				return rerr
			}
		}
		if err := copyFileMode(src, dst, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func restoreOldBinaries(binDir string, bins map[string]string) {
	for name := range bins {
		dst := filepath.Join(binDir, name)
		old := dst + ".old"
		if _, err := os.Stat(old); err == nil {
			_ = os.Remove(dst)
			_ = os.Rename(old, dst)
		}
	}
}

func renameWithRetry(src, dst string) error {
	var rerr error
	for i := 0; i < 12; i++ {
		rerr = os.Rename(src, dst)
		if rerr == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return rerr
}

func swapRollbackBinaries(binDir string, names []string) error {
	for _, name := range names {
		cur := filepath.Join(binDir, name)
		old := cur + ".old"
		bak := cur + ".rb-tmp"
		_ = os.Remove(bak)
		if _, err := os.Stat(cur); err == nil {
			if err := renameWithRetry(cur, bak); err != nil {
				revertRollbackBinaries(binDir, names)
				return err
			}
		}
		if err := renameWithRetry(old, cur); err != nil {
			revertRollbackBinaries(binDir, names)
			return err
		}
	}
	return nil
}

func revertRollbackBinaries(binDir string, names []string) {
	for _, name := range names {
		cur := filepath.Join(binDir, name)
		old := cur + ".old"
		bak := cur + ".rb-tmp"
		if _, err := os.Stat(bak); err == nil {
			if _, cerr := os.Stat(cur); cerr == nil {
				_ = renameWithRetry(cur, old)
			}
			_ = renameWithRetry(bak, cur)
		}
	}
}

func cleanupRollbackTemps(binDir string, names []string) {
	for _, name := range names {
		_ = os.Remove(filepath.Join(binDir, name+".rb-tmp"))
	}
}

func syncMigrationSQL(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".sql") {
			continue
		}
		if err := copyFileMode(filepath.Join(srcDir, de.Name()), filepath.Join(dstDir, de.Name()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func findAPKArtifactFilename(m release.Manifest) string {
	for _, a := range m.Artifacts {
		if a.Kind == "apk" {
			return a.Filename
		}
	}
	return ""
}

func publishPilotAPKAllTenants(ctx context.Context, dbURL, apkBaseDir, apkPath string) error {
	f, err := os.Open(apkPath)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	info, err := apkinfo.Parse(f, st.Size())
	_ = f.Close()
	if err != nil {
		return err
	}
	_, shaHex, err := release.HashFile(apkPath)
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, `SELECT id::text FROM public.tenant`)
	if err != nil {
		return err
	}
	var tenants []string
	for rows.Next() {
		var tid string
		if rows.Scan(&tid) == nil {
			tenants = append(tenants, tid)
		}
	}
	rows.Close()

	for _, tid := range tenants {
		tDir := filepath.Join(apkBaseDir, tid)
		if err := os.MkdirAll(tDir, 0o700); err != nil {
			return err
		}
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		stored := hex.EncodeToString(rnd[:]) + ".apk"
		dst := filepath.Join(tDir, stored)
		if err := copyFileMode(apkPath, dst, 0o600); err != nil {
			return err
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			_ = os.Remove(dst)
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tid); err != nil {
			_ = tx.Rollback(ctx)
			_ = os.Remove(dst)
			return err
		}
		res, err := tx.Exec(ctx, `INSERT INTO public.apk_release
			(id, tenant_id, package, version_name, version_code, sha256, size_bytes, stored_name, channel, created_by_type, created_by_identifier)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3, $4, $5, $6, $7, 'pilot', 'updater', 'cendoryx-updater')
			ON CONFLICT (tenant_id, package, version_code) DO NOTHING`,
			tid, info.Package, info.VersionName, info.VersionCode, shaHex, st.Size(), stored)
		if err != nil {
			_ = tx.Rollback(ctx)
			_ = os.Remove(dst)
			return err
		}
		if res.RowsAffected() == 0 {
			_ = os.Remove(dst)
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, in)
	err2 := out.Close()
	if cerr != nil {
		return cerr
	}
	return err2
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFileMode(p, target, 0o644)
	})
}

func unpackTarGzSafe(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(hdr.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("unsafe path in tar: %s", hdr.Name)
		}
		target := filepath.Join(dstDir, clean)
		if !strings.HasPrefix(target, filepath.Clean(dstDir)+string(filepath.Separator)) && target != filepath.Clean(dstDir) {
			return fmt.Errorf("path escape in tar: %s", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o777)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, io.LimitReader(tr, 256<<20))
		_ = out.Close()
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

func unpackZipSafe(archivePath, dstDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		clean := filepath.Clean(zf.Name)
		if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("unsafe path in zip: %s", zf.Name)
		}
		target := filepath.Join(dstDir, clean)
		if zf.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cerr := io.Copy(out, io.LimitReader(rc, 256<<20))
		_ = rc.Close()
		_ = out.Close()
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

// OSServiceController stops/starts the native systemd or Windows Service target.
type OSServiceController struct {
	ServiceName string
}

func (c *OSServiceController) Stop(ctx context.Context) error {
	if runtime.GOOS == "windows" {
		_ = exec.CommandContext(ctx, "sc.exe", "stop", c.ServiceName).Run()
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			out, _ := exec.CommandContext(ctx, "sc.exe", "query", c.ServiceName).CombinedOutput()
			if strings.Contains(string(out), "STOPPED") || strings.Contains(string(out), "1060") {
				return nil
			}
			time.Sleep(300 * time.Millisecond)
		}
		return fmt.Errorf("timeout stopping Windows service %s", c.ServiceName)
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "stop", c.ServiceName).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (c *OSServiceController) Start(ctx context.Context) error {
	if runtime.GOOS == "windows" {
		if out, err := exec.CommandContext(ctx, "sc.exe", "start", c.ServiceName).CombinedOutput(); err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "start", c.ServiceName).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CLIDockerRunner drives docker pull / inspect / compose up using pinned image digests.
type CLIDockerRunner struct{}

func (d *CLIDockerRunner) Pull(ctx context.Context, imageRef string) error {
	if out, err := exec.CommandContext(ctx, "docker", "pull", imageRef).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *CLIDockerRunner) ImageDigest(ctx context.Context, imageRef string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{json .RepoDigests}}", imageRef).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	var refs []string
	if err := json.Unmarshal(out, &refs); err != nil {
		return "", err
	}
	for _, r := range refs {
		if _, dgst, ok := strings.Cut(r, "@"); ok && strings.HasPrefix(dgst, "sha256:") {
			return dgst, nil
		}
	}
	return "", errors.New("no sha256 RepoDigest found")
}

func (d *CLIDockerRunner) ComposeUp(ctx context.Context, composeFile, serviceName, imageRef string) error {
	args := []string{"compose"}
	if composeFile != "" {
		args = append(args, "-f", composeFile)
	}
	args = append(args, "up", "-d", serviceName)
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "CENDORYX_IMAGE="+imageRef)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
