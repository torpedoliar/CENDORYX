package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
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
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/jackc/pgx/v5/pgxpool"
)

var exitFn = os.Exit
var targetOS = runtime.GOOS
var startMSIFn = defaultStartMSI
var installerSourcesFn = installerSources

// maxUnidentifiedMSIs bounds the cache while the installed version's package is unknown.
const maxUnidentifiedMSIs = 5

// recoveryVerdictWait bounds the pending check when the boot recovery already left a verdict.
const recoveryVerdictWait = 15 * time.Second

// errRecoveredPrevious marks a pending run whose previous version a boot recovery saw healthy.
var errRecoveredPrevious = errors.New("boot recovery left the previous version running")

// SetStartMSIFnForTest overrides Windows MSI launch during cross-OS tests and returns a restore callback.
func SetStartMSIFnForTest(fn func(msiPath, logPath string, exited func(code int)) error) func() {
	prev := startMSIFn
	if fn == nil {
		startMSIFn = defaultStartMSI
	} else {
		startMSIFn = fn
	}
	return func() { startMSIFn = prev }
}

// defaultStartMSI calls exited when msiexec ends while this process is still alive. An install
// that reaches the service stop kills the updater first; the next start reconciles instead.
func defaultStartMSI(msiPath, logPath string, exited func(code int)) error {
	cmd := exec.Command("msiexec.exe", "/i", msiPath, "/qn", "/norestart", "/l*v", logPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
		exited(cmd.ProcessState.ExitCode())
	}()
	return nil
}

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

// DockerRunner pulls or loads verified images and updates Compose containers.
type DockerRunner interface {
	Pull(ctx context.Context, imageRef string) error
	ImageDigest(ctx context.Context, imageRef string) (string, error)
	Load(ctx context.Context, tarGzPath string) (string, error)
	ImageID(ctx context.Context, refOrID string) (string, error)
	Tag(ctx context.Context, src, dst string) error
	ComposeUp(ctx context.Context, composeFile, envFile string, noDeps bool, services ...string) error
	ComposeWait(ctx context.Context, composeFile, envFile, service string) error
	// ComposeImages resolves the effective image reference of each service (keyed by the
	// CENDORYX_*_IMAGE variable), including Compose defaults that the env file leaves out.
	ComposeImages(ctx context.Context, composeFile, envFile string) (map[string]string, error)
	RunDetached(ctx context.Context, args ...string) error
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
	// The fields below are recorded by native updates only.
	Step       string     `json:"step,omitempty"` // verify | backup | install | migrate | check
	StepAt     *time.Time `json:"step_at,omitempty"`
	ReasonCode string     `json:"reason_code,omitempty"`
	Detail     *RunDetail `json:"detail,omitempty"`
	// DataUnchanged: the applied migrations are the same and none started.
	DataUnchanged bool `json:"data_unchanged,omitempty"`
	// Recovered: after a failure the previous version answered ready again.
	Recovered bool `json:"recovered,omitempty"`
}

type Engine struct {
	cfg              Config
	keys             license.KeyRing
	svc              ServiceController
	docker           DockerRunner
	skipDBForTest    bool
	testDB           *dbOps
	onStep           func(step string) // test hook: called once a step is logged
	reconcileTimeout time.Duration

	mu          sync.Mutex
	reconcileMu sync.Mutex
	busy        bool
	history     []RunRecord
}

func NewEngine(cfg Config, keys license.KeyRing, svc ServiceController) *Engine {
	e := newEngine(cfg, keys, svc)
	e.startRecovery()
	return e
}

func newEngine(cfg Config, keys license.KeyRing, svc ServiceController) *Engine {
	if svc == nil && cfg.Mode == "native" && cfg.TargetService != "" {
		svc = &OSServiceController{ServiceName: cfg.TargetService}
	}
	e := &Engine{
		cfg:              cfg,
		keys:             keys,
		svc:              svc,
		docker:           &CLIDockerRunner{},
		reconcileTimeout: 10 * time.Minute,
	}
	e.loadHistory()
	if e.usesState() {
		_ = e.saveConfigCopy() // first start keeps the copy; later starts refresh it
	}
	if e.cfg.DataDir != "" {
		// A 0.4.0 updater publishes the agent APK as root and only then replaces itself with
		// this one, so this start is where that gets repaired.
		e.adoptServiceFiles(e.historyPath(), e.cfg.APKDir)
		// Before anything reads or shares updater-backups: sharing would tidy the mode of a folder
		// whose contents must not be trusted.
		if err := claimDir(e.backupDir()); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("could not take over updater backups", "error", err)
		}
		e.shareBackups()
		e.backfillInstallerCauses()
	}
	return e
}

func (e *Engine) SetDockerRunner(d DockerRunner) { e.docker = d }
func (e *Engine) SetSkipDBForTest(v bool)        { e.skipDBForTest = v }
func (e *Engine) SetReconcileTimeoutForTest(d time.Duration) {
	e.mu.Lock()
	e.reconcileTimeout = d
	e.mu.Unlock()
}

func (e *Engine) getReconcileTimeout() time.Duration {
	e.mu.Lock()
	d := e.reconcileTimeout
	e.mu.Unlock()
	if d <= 0 {
		return 10 * time.Minute
	}
	return d
}

func (e *Engine) effectiveOS() string { return targetOS }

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

func (e *Engine) saveHistoryLocked() { _ = e.saveHistory() }

// saveHistory writes the history durably and says whether it is on disk.
func (e *Engine) saveHistory() error {
	if e.cfg.DataDir == "" {
		return nil
	}
	if len(e.history) > 50 {
		e.history = e.history[:50]
	}
	b, err := json.MarshalIndent(e.history, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileDurable(e.historyPath(), b, 0o600); err != nil {
		slog.Warn("save update history", "error", err)
		return err
	}
	e.adoptServiceFiles(e.historyPath()) // the dashboard backup archives it
	e.shareBackups()
	return nil
}

// shareBackups lets the server's group read updater-backups; a server rolled back to 0.4.0
// archives that folder too.
func (e *Engine) shareBackups() {
	if err := shareWithService(e.cfg.DataDir, "updater-backups"); err != nil {
		slog.Warn("could not let the service account read updater backups", "error", err)
	}
}

// adoptServiceFiles gives what the server must read back to the data dir's owner.
// updater-backups stays root's (see shareBackups): a restore runs from it as root.
func (e *Engine) adoptServiceFiles(paths ...string) {
	var present []string
	for _, p := range paths {
		if p != "" {
			present = append(present, p)
		}
	}
	if err := adoptForService(e.cfg.DataDir, present...); err != nil {
		slog.Warn("could not give updater files to the service account", "error", err)
	}
}

// noteWindowsState keeps the durable Windows state in step with a running run; a final
// status is not written there (the state is only removed after that history is saved).
func (e *Engine) noteWindowsState(rec RunRecord) {
	if !e.usesState() || rec.Status != "running" {
		return
	}
	st := e.stateFor(rec, rec.Step)
	if st.Phase == "" {
		st.Phase = stepVerify
	}
	if err := e.saveState(st); err != nil {
		slog.Warn("save update state", "error", err)
	}
}

func (e *Engine) recordRun(rec RunRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.history {
		if e.history[i].ID == rec.ID {
			e.history[i] = rec
			e.saveHistoryLocked()
			e.noteWindowsState(rec)
			return
		}
	}
	e.history = append([]RunRecord{rec}, e.history...)
	e.saveHistoryLocked()
	e.noteWindowsState(rec)
}

type preparedBundle struct {
	manifest release.Manifest
	stageDir string
	rec      RunRecord
	journal  *journal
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
	native := e.cfg.Mode == "native"
	j := &journal{}
	stageDir := ""
	fail := func(reason string, err error) (*preparedBundle, RunRecord, error) {
		if stageDir != "" {
			_ = os.RemoveAll(stageDir)
		}
		if native {
			e.notStarted(&rec, err, reason, false)
		}
		t := time.Now().UTC()
		rec.Status = "failed"
		rec.FinishedAt = &t
		if err != nil {
			rec.ErrorMessage = err.Error()
		}
		e.recordRun(rec)
		if native && e.saveHistoryStrict() == nil {
			e.removeJournal()
			if e.usesState() {
				e.removeStateFor(rec.ID)
			}
		}
		return nil, rec, err
	}

	if e.keys.Len() == 0 {
		return fail(reasonUnknown, release.ErrNoReleaseKey)
	}
	if e.usesState() {
		if err := e.saveConfigCopy(); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail(reasonUnknown, fmt.Errorf("save a copy of the config before updating: %w", err))
		}
		if err := e.saveState(e.stateFor(rec, stepVerify)); err != nil {
			return fail(reasonUnknown, fmt.Errorf("save update state before updating: %w", err))
		}
	}
	stageDir, err := os.MkdirTemp("", "cdx-upd-*")
	if err != nil {
		return fail(reasonUnknown, onVolume(folderTemp, err))
	}
	if native && e.cfg.DataDir != "" {
		j.TempDir = stageDir
		if err := e.reach(j, &rec, stepVerify); err != nil {
			return fail(reasonUnknown, err)
		}
	}

	// 1. Verify signature & artifact SHA-256s in bundle
	m, err := release.VerifyAndExtractBundle(r, size, filename, stageDir, e.keys)
	if err != nil {
		return fail(reasonBundleInvalid, onVolume(folderTemp, err))
	}
	rec.ToVersion = m.Version
	rec.Channel = m.Channel
	if m.Product != e.cfg.Product {
		return fail(reasonBundleInvalid, fmt.Errorf("bundle product %q does not match updater product %q", m.Product, e.cfg.Product))
	}
	if err := release.CheckEntitlement(m, currentVersion, lic, now); err != nil {
		return fail(reasonLicenseDenied, err)
	}

	// 2. Pre-flight: disk space + Windows MSI mutex + DB connectivity
	if native && e.effectiveOS() == "windows" {
		if err := msiInProgress(); err != nil {
			return fail(reasonUnknown, err)
		}
	}
	if e.cfg.DataDir != "" {
		_ = os.MkdirAll(e.cfg.DataDir, 0o750)
		free, err := freeDiskBytes(e.cfg.DataDir)
		if err == nil && e.cfg.MinDiskBytes > 0 && free < e.cfg.MinDiskBytes {
			rec.Detail = &RunDetail{DiskFreeBytes: free, DiskNeedBytes: e.cfg.MinDiskBytes, DiskFolder: folderData}
			return fail(reasonDiskLow, fmt.Errorf("insufficient disk space: %d bytes free, need %d", free, e.cfg.MinDiskBytes))
		}
	}
	if e.hasDB() {
		if err := e.ops().Ping(ctx); err != nil {
			return fail(reasonUnknown, fmt.Errorf("database pre-flight failed: %w", err))
		}
	}
	e.recordRun(rec)
	return &preparedBundle{manifest: m, stageDir: stageDir, rec: rec, journal: j}, rec, nil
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
		if e.cfg.Mode == "native" {
			if status == "failed" || status == "rolled_back" {
				e.dropStagedUpdater()
			}
			if e.saveHistoryStrict() == nil {
				e.removeJournal()
				if e.usesState() {
					e.removeStateFor(rec.ID)
				}
			}
		}
		return rec, err
	}
	if e.cfg.Mode == "docker" {
		return e.applyDocker(ctx, p.manifest, p.stageDir, &rec, finish)
	}
	return e.applyNative(ctx, p.manifest, p.stageDir, &rec, p.journal, finish)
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

// RollbackAvailable reports whether a manual native rollback to the previous version is ready.
func (e *Engine) RollbackAvailable() (bool, string) {
	if e.Busy() {
		return false, ""
	}
	targetVer, _, _, err := e.checkRollback()
	if err != nil {
		return false, ""
	}
	return true, targetVer
}

// Rollback restores the previous native binaries (.old on Linux) or cached N-1 MSI (on Windows)
// without reverting database migrations.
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

	rec, msiPath, err := e.prepareRollback(trigger)
	if err != nil {
		return rec, err
	}
	return e.executeRollback(ctx, rec, msiPath)
}

// StartRollbackAsync validates rollback eligibility synchronously, then swaps/launches asynchronously.
func (e *Engine) StartRollbackAsync(ctx context.Context, trigger string) (RunRecord, error) {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return RunRecord{Status: "failed"}, errors.New("another update is already running")
	}
	e.busy = true
	e.mu.Unlock()

	rec, msiPath, err := e.prepareRollback(trigger)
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
		_, _ = e.executeRollback(bgCtx, rec, msiPath)
	}()
	return rec, nil
}

func (e *Engine) checkRollback() (targetVer, currentVer, rollbackPath string, err error) {
	if e.cfg.Mode != "native" && e.cfg.Mode != "docker" {
		return "", "", "", errors.New("rollback not supported in this mode")
	}
	isDocker := e.cfg.Mode == "docker"
	isWin := !isDocker && e.effectiveOS() == "windows"
	if (isDocker || isWin) && e.cfg.Product != release.ProductCendoryx {
		return "", "", "", errors.New("rollback not supported in this mode")
	}
	if isDocker && (e.cfg.DataDir == "" || e.cfg.ComposeFile == "" || e.cfg.EnvFile == "") {
		return "", "", "", errors.New("docker rollback paths are not configured")
	}
	if !isDocker && !isWin && e.cfg.BinDir == "" {
		return "", "", "", errors.New("updater bin_dir is not configured")
	}
	if !isDocker && isWin && e.cfg.DataDir == "" {
		return "", "", "", errors.New("updater data_dir is not configured")
	}
	hist := e.History()
	if len(hist) == 0 {
		return "", "", "", errors.New("no update history available for rollback")
	}
	last := hist[0]
	if last.Status != "succeeded" || last.FromVersion == "" || last.ToVersion == "" {
		return "", "", "", errors.New("latest update run is not a succeeded upgrade")
	}
	switch {
	case isDocker:
		if last.Trigger == "rollback" {
			return "", "", "", errors.New("latest update run is already a rollback")
		}
		rollbackPath = filepath.Join(e.cfg.DataDir, "prev-images.env")
		prevImgs, perr := readEnvFile(rollbackPath)
		if perr != nil || strings.TrimSpace(prevImgs["CENDORYX_API_IMAGE"]) == "" || strings.TrimSpace(prevImgs["CENDORYX_WEB_IMAGE"]) == "" {
			return "", "", "", errors.New("missing previous docker images in prev-images.env")
		}
	case isWin:
		// ponytail: Windows cache keeps both N and N-1 MSIs; block rollback-after-rollback so UI never offers rolling "back" to a reverted version.
		if last.Trigger == "rollback" {
			return "", "", "", errors.New("latest update run is already a rollback")
		}
		if err := msiInProgress(); err != nil {
			return "", "", "", err
		}
		rollbackPath = msiCachePath(e.cfg.DataDir, last.FromVersion)
		if rollbackPath == "" {
			return "", "", "", fmt.Errorf("unsafe rollback version %q", last.FromVersion)
		}
		if st, serr := os.Stat(rollbackPath); serr != nil || st.IsDir() {
			return "", "", "", fmt.Errorf("missing cached rollback msi %s", filepath.Base(rollbackPath))
		}
	default:
		for _, name := range targetBinaryNames(e.cfg.Product) {
			oldPath := filepath.Join(e.cfg.BinDir, name+".old")
			if st, serr := os.Stat(oldPath); serr != nil || st.IsDir() {
				return "", "", "", fmt.Errorf("missing backup binary %s.old", name)
			}
		}
	}
	activeVer, verr := fetchActiveVersion(e.cfg.VersionURL)
	if verr != nil {
		return "", "", "", fmt.Errorf("check active version: %w", verr)
	}
	if stripVersionV(last.ToVersion) == "" || stripVersionV(activeVer) != stripVersionV(last.ToVersion) {
		return "", "", "", fmt.Errorf("active version %q does not match latest update %q", activeVer, last.ToVersion)
	}
	return last.FromVersion, last.ToVersion, rollbackPath, nil
}

func (e *Engine) prepareRollback(trigger string) (RunRecord, string, error) {
	if strings.TrimSpace(trigger) == "" {
		trigger = "rollback"
	}
	targetVer, currentVer, msiPath, err := e.checkRollback()
	if err != nil {
		return RunRecord{
			Product:      e.cfg.Product,
			Trigger:      trigger,
			Status:       "failed",
			ErrorMessage: err.Error(),
		}, "", err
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
	return rec, msiPath, nil
}

func (e *Engine) executeRollback(ctx context.Context, rec RunRecord, rollbackPath string) (RunRecord, error) {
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
		return e.executeDockerRollback(ctx, &rec, rollbackPath, finish)
	}
	if e.effectiveOS() == "windows" {
		return e.launchWindowsMSI(&rec, rollbackPath, finish)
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

func (e *Engine) applyNative(ctx context.Context, m release.Manifest, stageDir string, rec *RunRecord, j *journal, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	// abort ends a run that replaced nothing.
	abort := func(reason string, cause error, stopped bool) (RunRecord, error) {
		e.notStarted(rec, cause, reason, stopped)
		return finish("failed", cause)
	}
	chosen, err := selectPlatformArtifact(m, stageDir, e.effectiveOS())
	if err != nil && e.effectiveOS() != runtime.GOOS {
		chosen, err = selectPlatformArtifact(m, stageDir, runtime.GOOS)
	}
	if err != nil {
		return abort(reasonBundleInvalid, err, false)
	}
	if e.effectiveOS() == "windows" && chosen.Kind == "msi" {
		return e.applyWindowsMSI(ctx, m, stageDir, chosen, rec, j, finish)
	}

	// Extract target OS/arch package from stageDir into pkgStage
	pkgStage := filepath.Join(stageDir, "_pkg")
	if err := unpackPlatformArtifact(chosen, stageDir, pkgStage); err != nil {
		return abort(reasonBundleInvalid, onVolume(folderTemp, err), false)
	}
	bins, err := findTargetBinaries(e.cfg.Product, pkgStage)
	if err != nil {
		return abort(reasonBundleInvalid, err, false)
	}
	newMigDir := findMigrationsDir(e.cfg.Product, pkgStage)

	// The new updater (Linux) is put beside this one, complete and on disk, before anything is
	// touched: whatever cuts the update short from here, recovery can still finish the swap.
	if e.effectiveOS() == "linux" && e.cfg.BinDir != "" {
		if updBin := findFileRecursive(pkgStage, "cendoryx-updater"); updBin != "" {
			sum, err := stageUpdater(e.cfg.BinDir, updBin)
			if err != nil {
				return abort(reasonInstallFailed, onVolume(folderProgram, fmt.Errorf("stage the new updater: %w", err)), false)
			}
			j.UpdaterSHA256 = sum
		}
	}

	// The caller's deadline covers only the request: saving a large database has its own hour.
	base := context.WithoutCancel(ctx)
	stopCtx, stopDone := context.WithTimeout(base, stepTimeout)
	defer stopDone()

	// 3. Stop, then back up: whatever the server accepted after a dump a restore would lose.
	backupDir := e.backupDir()
	stamp := rec.StartedAt.Format("20060102T150405Z")
	dumpPath := filepath.Join(backupDir, fmt.Sprintf("pre-update-%s.dump", stamp))
	j.Dump = filepath.Base(dumpPath)
	for name := range bins {
		j.Bins = append(j.Bins, name)
	}
	if err := e.reach(j, rec, stepBackup); err != nil {
		return abort(reasonBackupFailed, err, false)
	}
	if e.svc != nil {
		if err := e.svc.Stop(stopCtx); err != nil {
			return abort(reasonServiceStop, fmt.Errorf("stop service: %w", err), true)
		}
	}
	if e.hasDB() {
		if err := e.backupDB(base, dumpPath); err != nil {
			return abort(reasonBackupFailed, onVolume(folderData, fmt.Errorf("pre-update backup failed: %w", err)), true)
		}
		rec.BackupFile = filepath.Base(dumpPath)
	}
	j.Applied, j.AppliedKnown = e.snapshot()
	work, cancel := context.WithTimeout(base, stepTimeout) // ten minutes again, from here
	defer cancel()

	// 4. A .old left by an earlier update would be put back as if it were the version before.
	for name := range bins {
		if err := os.Remove(filepath.Join(e.cfg.BinDir, name+".old")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return abort(reasonInstallFailed, fmt.Errorf("remove the previous .old: %w", err), true)
		}
	}
	migBackupDir := filepath.Join(backupDir, fmt.Sprintf("mig-old-%s", rec.ID[:8]))
	if newMigDir != "" && e.cfg.MigrationsDir != "" {
		j.MigBackup = filepath.Base(migBackupDir)
	}
	if err := e.reach(j, rec, stepInstall); err != nil {
		return abort(reasonInstallFailed, err, true)
	}

	rollback := func(reason string, cause error) (RunRecord, error) {
		slog.Warn("update failed; rolling back", "product", e.cfg.Product, "to", m.Version, "error", cause)
		e.classify(rec, cause, reason)
		j.RestoreDB = rec.MigrationsApplied
		status, err := e.restore(j, rec)
		if err != nil {
			cause = fmt.Errorf("%w (also %v)", cause, err)
		}
		return finish(status, cause)
	}

	// 5. Swap binaries (keeping .old) + migrations
	if err := swapBinaries(e.cfg.BinDir, bins); err != nil {
		return rollback(reasonInstallFailed, onVolume(folderProgram, fmt.Errorf("swap binaries: %w", err)))
	}
	if newMigDir != "" && e.cfg.MigrationsDir != "" {
		if _, err := os.Stat(e.cfg.MigrationsDir); err == nil {
			// The folder gets its name only once complete: a restore copies it back whole.
			tmp := migBackupDir + ".tmp"
			_ = os.RemoveAll(tmp)
			err := copyDir(e.cfg.MigrationsDir, tmp)
			if err == nil {
				err = os.Rename(tmp, migBackupDir)
				syncDir(backupDir)
			}
			if err != nil {
				return rollback(reasonInstallFailed, onVolume(folderData, fmt.Errorf("backup migrations: %w", err)))
			}
		}
		if err := syncMigrationSQL(newMigDir, e.cfg.MigrationsDir); err != nil {
			return rollback(reasonInstallFailed, onVolume(folderProgram, fmt.Errorf("install migrations: %w", err)))
		}
	}

	// 6. Run migrations
	if e.hasDB() && e.cfg.MigrationsDir != "" {
		j.MigrationsBegun = true
		if err := e.reach(j, rec, stepMigrate); err != nil {
			j.MigrationsBegun = false
			return rollback(reasonUnknown, err)
		}
		appliedAny, merr := e.ops().Migrate(work, pkgStage)
		// On an error assume the database moved, so it is restored to the pre-update state.
		rec.MigrationsApplied = appliedAny || merr != nil
		j.MigrationsBegun = rec.MigrationsApplied
		if merr != nil {
			rec.Detail = migrationDetail(merr)
			return rollback(reasonMigrationFailed, onVolume(folderDatabase, fmt.Errorf("migration failed: %w", merr)))
		}
	}

	// 7. Start target service
	if err := e.reach(j, rec, stepCheck); err != nil {
		return rollback(reasonUnknown, err)
	}
	// The new version takes data from the moment it serves, so its start and health check have
	// their own time: what the migrations left of theirs must not condemn it.
	checkCtx, checkDone := context.WithTimeout(base, stepTimeout)
	defer checkDone()
	if e.svc != nil {
		if err := e.svc.Start(checkCtx); err != nil {
			return rollback(reasonNotHealthy, fmt.Errorf("start service: %w", err))
		}
	}

	// 8. Health & version check (/readyz + /v1/version)
	if err := e.waitReady(checkCtx, m.Version); err != nil {
		return rollback(reasonNotHealthy, fmt.Errorf("health check failed: %w", err))
	}

	// 9. The updater replaces itself, before anything slow: from here the new one is what starts
	// after a power cut and closes this run. It takes over when this process exits below.
	replaced := e.installStaged(j)

	// 10. Post-success: publish signed Android agent APK to pilot catalog across all active tenants
	if e.cfg.Product == release.ProductCendoryx && m.Android != nil && e.cfg.APKDir != "" && !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		apkName := findAPKArtifactFilename(m)
		if apkName != "" {
			if perr := publishPilotAPKAllTenants(work, e.cfg.DatabaseURL, e.cfg.APKDir, filepath.Join(stageDir, apkName)); perr != nil {
				slog.Warn("publish pilot agent APK to tenant catalogs failed", "error", perr)
			}
			e.adoptServiceFiles(e.cfg.APKDir)
		}
	}

	res, ferr := finish("succeeded", nil)
	if replaced {
		exitFn(3)
	}
	return res, ferr
}

// SelfUpdateUpdater replaces cendoryx-updater in binDir, keeps .old, runs beforeExit, and exits with code 3.
func SelfUpdateUpdater(binDir, srcBin string, beforeExit func()) error {
	if binDir == "" || srcBin == "" {
		return nil
	}
	if err := replaceUpdater(binDir, srcBin); err != nil {
		return err
	}
	if beforeExit != nil {
		beforeExit()
	}
	exitFn(3)
	return nil
}

var (
	linkFn = os.Link
	// replacePoint is where a test cuts the power, between the changes the self-update makes.
	replacePoint = func() {}
)

const stagedSuffix = ".new"

// replaceUpdater puts srcBin at binDir/cendoryx-updater.
func replaceUpdater(binDir, srcBin string) error {
	sum, err := stageUpdater(binDir, srcBin)
	if err != nil {
		return err
	}
	return installStagedUpdater(binDir, sum)
}

// stageUpdater copies srcBin to cendoryx-updater.new and returns the checksum it must have.
func stageUpdater(binDir, srcBin string) (string, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	_, sum, err := release.HashFile(srcBin)
	if err != nil {
		return "", err
	}
	newPath := filepath.Join(binDir, "cendoryx-updater") + stagedSuffix
	_ = os.Remove(newPath)
	if err := copyFileMode(srcBin, newPath, 0o755); err != nil {
		_ = os.Remove(newPath)
		return "", err
	}
	replacePoint()
	return sum, nil
}

// installStagedUpdater renames the staged file over cendoryx-updater, if it is still the file that
// was staged, with no moment at which that name is missing: nothing else can bring the updater
// back. .old is a second name of the current file (a copy where hard links fail).
func installStagedUpdater(binDir, sum string) error {
	dst := filepath.Join(binDir, "cendoryx-updater")
	newPath := dst + stagedSuffix
	oldPath := dst + ".old"
	if !ownedByUpdater(newPath) {
		return errors.New("the staged updater is missing")
	}
	if _, got, err := release.HashFile(newPath); err != nil || got != sum {
		return fmt.Errorf("the staged updater is not the file that was verified: %v", err)
	}
	if _, err := os.Stat(dst); err == nil {
		// Never write into a leftover .old: it may be a second name of the running file.
		if err := os.Remove(oldPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		replacePoint()
		if linkFn(dst, oldPath) != nil {
			if err := copyFileMode(dst, oldPath, 0o755); err != nil {
				return err
			}
		}
		replacePoint()
	}
	if err := os.Rename(newPath, dst); err != nil {
		return err
	}
	syncDir(binDir)
	replacePoint()
	return nil
}

// installStaged swaps in the updater a native run staged, and reports whether this process now has
// to exit for it.
func (e *Engine) installStaged(j *journal) bool {
	if j.UpdaterSHA256 == "" || e.effectiveOS() != "linux" || e.cfg.BinDir == "" {
		return false
	}
	if err := installStagedUpdater(e.cfg.BinDir, j.UpdaterSHA256); err != nil {
		slog.Warn("self-update cendoryx-updater failed", "error", err)
		return false
	}
	return true
}

// dropStagedUpdater discards the new updater of an update that did not keep the new version.
func (e *Engine) dropStagedUpdater() {
	if e.effectiveOS() == "linux" && e.cfg.BinDir != "" {
		_ = os.Remove(filepath.Join(e.cfg.BinDir, "cendoryx-updater") + stagedSuffix)
	}
}

var dockerImageEnvKey = map[string]string{
	"api":     "CENDORYX_API_IMAGE",
	"web":     "CENDORYX_WEB_IMAGE",
	"migrate": "CENDORYX_MIGRATE_IMAGE",
	"updater": "CENDORYX_UPDATER_IMAGE",
}

func dockerRefAllowed(ref string, allowlist []string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.Contains(ref, "..") || strings.ContainsAny(ref, "\r\n\t ") {
		return false
	}
	for _, prefix := range allowlist {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" || !strings.HasPrefix(ref, prefix) {
			continue
		}
		if strings.HasSuffix(prefix, "/") || strings.HasSuffix(prefix, ":") || len(ref) == len(prefix) {
			return true
		}
		next := ref[len(prefix)]
		if next == '/' || next == ':' || next == '@' {
			return true
		}
	}
	return false
}

func readEnvFile(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out, nil
}

func writeEnvFileAtomic(path string, vals map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(vals[k])
		b.WriteByte('\n')
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func updateEnvFileAtomic(path string, updates map[string]string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	mode := os.FileMode(0o600)
	if st, serr := os.Stat(path); serr == nil {
		mode = st.Mode().Perm()
	}
	prev := make(map[string]string, len(updates))
	seen := make(map[string]bool, len(updates))
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	hasTrailingNewline := strings.HasSuffix(text, "\n")
	if hasTrailingNewline && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	outLines := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if k, v, ok := strings.Cut(line, "="); ok {
				tk := strings.TrimSpace(k)
				if newVal, want := updates[tk]; want {
					if !seen[tk] {
						prev[tk] = strings.TrimSpace(v)
						seen[tk] = true
						outLines = append(outLines, tk+"="+newVal)
					}
					continue
				}
			}
		}
		outLines = append(outLines, line)
	}

	missing := make([]string, 0)
	for k := range updates {
		if !seen[k] {
			prev[k] = ""
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		outLines = append(outLines, k+"="+updates[k])
	}

	body := strings.Join(outLines, "\n") + "\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), mode); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return prev, nil
}

func (e *Engine) applyDocker(ctx context.Context, m release.Manifest, stageDir string, rec *RunRecord, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	if e.docker == nil {
		return finish("failed", errors.New("docker runner unavailable"))
	}
	if e.cfg.ComposeFile == "" || e.cfg.EnvFile == "" {
		return finish("failed", errors.New("docker compose file and env file are required"))
	}

	dockers := map[string]*release.ArtifactSpec{}
	archives := map[string]*release.ArtifactSpec{}
	for i := range m.Artifacts {
		a := &m.Artifacts[i]
		if _, ok := dockerImageEnvKey[a.Variant]; !ok {
			continue
		}
		switch a.Kind {
		case "docker":
			if !dockerRefAllowed(a.Filename, e.cfg.ImageAllowlist) {
				return finish("failed", fmt.Errorf("docker image ref %q is outside configured allowlist", a.Filename))
			}
			dockers[a.Variant] = a
		case "docker-archive":
			if a.OS == "linux" && a.Arch == runtime.GOARCH {
				archives[a.Variant] = a
			}
		}
	}

	required := []string{"api", "web", "migrate"}
	offline := true
	for _, v := range required {
		a := archives[v]
		if a == nil {
			offline = false
			break
		}
		if _, err := os.Stat(filepath.Join(stageDir, a.Filename)); err != nil {
			offline = false
			break
		}
	}

	activeVariants := make([]string, 0, 4)
	activeVariants = append(activeVariants, required...)
	if offline {
		if a := archives["updater"]; a != nil {
			if _, err := os.Stat(filepath.Join(stageDir, a.Filename)); err == nil {
				activeVariants = append(activeVariants, "updater")
			}
		}
	} else {
		for _, v := range required {
			if dockers[v] == nil {
				return finish("failed", fmt.Errorf("manifest missing docker artifact for %s", v))
			}
		}
		if dockers["updater"] != nil {
			activeVariants = append(activeVariants, "updater")
		}
	}

	newImages := make(map[string]string, len(activeVariants))
	if offline {
		verTag := stripVersionV(m.Version)
		if verTag == "" {
			return finish("failed", fmt.Errorf("unsafe release version %q", m.Version))
		}
		for _, v := range activeVariants {
			a := archives[v]
			loaded, err := e.docker.Load(ctx, filepath.Join(stageDir, a.Filename))
			if err != nil {
				return finish("failed", fmt.Errorf("docker load %s failed: %w", v, err))
			}
			gotID, err := e.docker.ImageID(ctx, loaded)
			if err != nil || !strings.EqualFold(strings.TrimSpace(gotID), strings.TrimSpace(a.Digest)) {
				return finish("failed", fmt.Errorf("docker archive %s image_id mismatch: got %q want %q (%v)", a.Filename, gotID, a.Digest, err))
			}
			targetTag := fmt.Sprintf("cendoryx-%s:%s", v, verTag)
			if err := e.docker.Tag(ctx, gotID, targetTag); err != nil {
				return finish("failed", fmt.Errorf("docker tag %s failed: %w", v, err))
			}
			newImages[v] = targetTag
		}
	} else {
		for _, v := range activeVariants {
			d := dockers[v]
			if err := e.docker.Pull(ctx, d.Filename); err != nil {
				return finish("failed", fmt.Errorf("docker pull %s failed: %w", v, err))
			}
			gotDigest, err := e.docker.ImageDigest(ctx, d.Filename)
			if err != nil || !strings.EqualFold(strings.TrimSpace(gotDigest), strings.TrimSpace(d.Digest)) {
				return finish("failed", fmt.Errorf("docker digest mismatch for %s: got %q want %q (%v)", v, gotDigest, d.Digest, err))
			}
			newImages[v] = d.Filename
		}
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

	curEnv, err := readEnvFile(e.cfg.EnvFile)
	if err != nil {
		return finish("failed", fmt.Errorf("read env file: %w", err))
	}
	// A default Compose install keeps the image overrides commented out in .env, so the env
	// file alone cannot name what is running. Resolve the effective refs (Compose defaults
	// included) or a manual rollback would be unavailable after the first update.
	prevSnapshot := make(map[string]string, len(dockerImageEnvKey))
	var composeImgs map[string]string
	for _, envKey := range dockerImageEnvKey {
		val := strings.TrimSpace(curEnv[envKey])
		if val == "" && composeImgs == nil {
			resolved, rerr := e.docker.ComposeImages(ctx, e.cfg.ComposeFile, e.cfg.EnvFile)
			if rerr != nil {
				return finish("failed", fmt.Errorf("resolve effective docker images: %w", rerr))
			}
			composeImgs = resolved
		}
		if val == "" && composeImgs != nil {
			val = strings.TrimSpace(composeImgs[envKey])
		}
		if val != "" {
			prevSnapshot[envKey] = val
		}
	}
	for _, envKey := range []string{"CENDORYX_API_IMAGE", "CENDORYX_WEB_IMAGE"} {
		if prevSnapshot[envKey] == "" {
			return finish("failed", fmt.Errorf("cannot record the running image for %s; manual rollback would be unavailable", envKey))
		}
	}
	if err := writeEnvFileAtomic(filepath.Join(e.cfg.DataDir, "prev-images.env"), prevSnapshot); err != nil {
		return finish("failed", fmt.Errorf("save prev-images.env: %w", err))
	}

	appUpdates := map[string]string{
		"CENDORYX_API_IMAGE":     newImages["api"],
		"CENDORYX_WEB_IMAGE":     newImages["web"],
		"CENDORYX_MIGRATE_IMAGE": newImages["migrate"],
	}
	prevApp, err := updateEnvFileAtomic(e.cfg.EnvFile, appUpdates)
	if err != nil {
		return finish("failed", fmt.Errorf("update env file: %w", err))
	}

	migrationsStarted := false
	rollback := func(cause error) (RunRecord, error) {
		slog.Warn("docker update failed; rolling back", "to", m.Version, "error", cause)
		_, _ = updateEnvFileAtomic(e.cfg.EnvFile, prevApp)
		if migrationsStarted {
			rec.MigrationsApplied = true
			if !e.skipDBForTest && e.cfg.DatabaseURL != "" && rec.BackupFile != "" {
				if rerr := e.pgRestore(context.Background(), dumpPath); rerr == nil {
					rec.DBRestored = true
				} else {
					slog.Error("database restore during docker rollback failed", "error", rerr)
					cause = fmt.Errorf("%w (also DB restore failed: %v)", cause, rerr)
				}
			}
		}
		_ = e.docker.ComposeUp(context.Background(), e.cfg.ComposeFile, e.cfg.EnvFile, true, "api", "web")
		return finish("rolled_back", cause)
	}

	if err := e.docker.ComposeUp(ctx, e.cfg.ComposeFile, e.cfg.EnvFile, true, "migrate"); err != nil {
		return rollback(fmt.Errorf("docker compose migrate failed: %w", err))
	}
	migrationsStarted = true
	if err := e.docker.ComposeWait(ctx, e.cfg.ComposeFile, e.cfg.EnvFile, "migrate"); err != nil {
		return rollback(fmt.Errorf("migrate failed: %w", err))
	}
	rec.MigrationsApplied = true

	if err := e.docker.ComposeUp(ctx, e.cfg.ComposeFile, e.cfg.EnvFile, true, "api", "web"); err != nil {
		return rollback(fmt.Errorf("docker compose up failed: %w", err))
	}
	if err := e.waitReady(ctx, m.Version); err != nil {
		return rollback(fmt.Errorf("health check failed: %w", err))
	}

	if e.cfg.Product == release.ProductCendoryx && m.Android != nil && e.cfg.APKDir != "" && !e.skipDBForTest && e.cfg.DatabaseURL != "" {
		apkName := findAPKArtifactFilename(m)
		if apkName != "" {
			if perr := publishPilotAPKAllTenants(ctx, e.cfg.DatabaseURL, e.cfg.APKDir, filepath.Join(stageDir, apkName)); perr != nil {
				slog.Warn("publish pilot agent APK to tenant catalogs failed", "error", perr)
			}
			e.adoptServiceFiles(e.cfg.APKDir)
		}
	}

	if newUpdater := newImages["updater"]; newUpdater != "" {
		if _, uerr := updateEnvFileAtomic(e.cfg.EnvFile, map[string]string{"CENDORYX_UPDATER_IMAGE": newUpdater}); uerr != nil {
			return finish("succeeded", nil)
		}
		res, ferr := finish("succeeded", nil)
		deployDir := filepath.Dir(e.cfg.ComposeFile)
		if derr := e.docker.RunDetached(context.Background(),
			"run", "-d", "--rm",
			"-v", "/var/run/docker.sock:/var/run/docker.sock",
			"-v", deployDir+":"+deployDir,
			newUpdater,
			"cendoryx-updater", "compose-self-up",
			"-f", e.cfg.ComposeFile,
			"--env-file", e.cfg.EnvFile,
		); derr != nil {
			slog.Warn("docker updater self-update launch failed", "error", derr)
		}
		return res, ferr
	}

	return finish("succeeded", nil)
}

func (e *Engine) executeDockerRollback(ctx context.Context, rec *RunRecord, prevImagesPath string, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	if e.docker == nil {
		return finish("failed", errors.New("docker runner unavailable"))
	}
	prevImgs, err := readEnvFile(prevImagesPath)
	if err != nil {
		return finish("failed", fmt.Errorf("read prev-images.env: %w", err))
	}
	updates := map[string]string{}
	for _, k := range []string{"CENDORYX_API_IMAGE", "CENDORYX_WEB_IMAGE", "CENDORYX_MIGRATE_IMAGE"} {
		if v := strings.TrimSpace(prevImgs[k]); v != "" {
			updates[k] = v
		}
	}
	if updates["CENDORYX_API_IMAGE"] == "" || updates["CENDORYX_WEB_IMAGE"] == "" {
		return finish("failed", errors.New("prev-images.env missing CENDORYX_API_IMAGE or CENDORYX_WEB_IMAGE"))
	}
	curEnv, err := updateEnvFileAtomic(e.cfg.EnvFile, updates)
	if err != nil {
		return finish("failed", fmt.Errorf("restore env file: %w", err))
	}
	failAndRevert := func(cause error) (RunRecord, error) {
		_, _ = updateEnvFileAtomic(e.cfg.EnvFile, curEnv)
		_ = e.docker.ComposeUp(context.Background(), e.cfg.ComposeFile, e.cfg.EnvFile, true, "api", "web")
		_ = e.waitReady(context.Background(), "")
		return finish("failed", cause)
	}
	if err := e.docker.ComposeUp(ctx, e.cfg.ComposeFile, e.cfg.EnvFile, true, "api", "web"); err != nil {
		return failAndRevert(fmt.Errorf("docker compose up failed: %w", err))
	}
	if err := e.waitReady(ctx, rec.ToVersion); err != nil {
		return failAndRevert(fmt.Errorf("health check failed: %w", err))
	}
	return finish("succeeded", nil)
}

func (e *Engine) waitReady(ctx context.Context, wantVersion string) error {
	timeout := e.cfg.HealthTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return e.waitReadyWithTimeout(ctx, wantVersion, timeout)
}

func (e *Engine) waitReadyWithTimeout(ctx context.Context, wantVersion string, timeout time.Duration) error {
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
					if derr == nil && stripVersionV(v.Version) == stripVersionV(wantVersion) {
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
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

// pgCheckDump reads the dump's table of contents, which a truncated dump does not have.
func (e *Engine) pgCheckDump(ctx context.Context, dumpPath string) error {
	cmd := exec.CommandContext(ctx, e.pgTool("pg_restore"), "--list", dumpPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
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
		cmd := exec.CommandContext(ctx, e.pgTool("psql"), "-v", "ON_ERROR_STOP=1", "-v", "VERBOSITY=verbose", "-q", "-f", fpath, "-d", e.cfg.DatabaseURL)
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

type pendingMSIUpdate struct {
	RunID       string    `json:"run_id"`
	Product     string    `json:"product"`
	FromVersion string    `json:"from_version"`
	ToVersion   string    `json:"to_version"`
	Channel     string    `json:"channel"`
	Trigger     string    `json:"trigger"`
	MSIPath     string    `json:"msi_path"`
	LogPath     string    `json:"log_path"`
	BackupFile  string    `json:"backup_file,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	// The migrations applied before msiexec ran; AppliedKnown false when they could not be read.
	Applied      []string `json:"applied_migrations,omitempty"`
	AppliedKnown bool     `json:"applied_known,omitempty"`
}

func (e *Engine) pendingPath() string {
	return filepath.Join(e.cfg.DataDir, "updater-pending.json")
}

func stripVersionV(v string) string {
	if v == "" || strings.Contains(v, "..") || strings.ContainsAny(v, `/\ `+"\t\r\n") {
		return ""
	}
	return strings.TrimPrefix(v, "v")
}

func msiCacheDir(dataDir string) string {
	return filepath.Join(dataDir, "updater-cache")
}

func msiCacheFilename(ver string) string {
	safe := stripVersionV(ver)
	if safe == "" || !release.ValidSemver("v"+safe) {
		return ""
	}
	return fmt.Sprintf("cendoryx-server-%s-x64.msi", safe)
}

func msiCachePath(dataDir, ver string) string {
	name := msiCacheFilename(ver)
	if name == "" {
		return ""
	}
	cacheDir := filepath.Clean(msiCacheDir(dataDir))
	p := filepath.Clean(filepath.Join(cacheDir, name))
	if !strings.HasPrefix(p, cacheDir+string(filepath.Separator)) {
		return ""
	}
	return p
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileDurable(path, b, 0o600)
}

func cacheWindowsMSI(dataDir, srcMSI, toVersion, fromVersion string) (string, error) {
	cacheDir := msiCacheDir(dataDir)
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		return "", err
	}
	dst := msiCachePath(dataDir, toVersion)
	if dst == "" {
		return "", fmt.Errorf("unsafe version %q for msi cache", toVersion)
	}
	// Windows Installer repairs the installed version from its source package, which may be
	// here. Ask it; the version number is the other clue.
	sources, sourceErr := installerSourcesFn(cacheDir)
	unidentified := sourceErr != nil && fromVersion == ""
	if _, err := os.Stat(dst); unidentified && err != nil {
		if held, _ := filepath.Glob(filepath.Join(cacheDir, "*.msi")); len(held) >= maxUnidentifiedMSIs {
			return "", fmt.Errorf("msi cache %s holds %d packages and the installed version's cannot be identified (%v): nothing was removed; move the packages of failed updates elsewhere and try again",
				cacheDir, len(held), sourceErr)
		}
	}
	tmp := dst + ".tmp"
	if err := copyFileMode(srcMSI, tmp, 0o644); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if !unidentified {
		pruneMSICache(cacheDir, append(sources, msiCacheFilename(toVersion), msiCacheFilename(fromVersion))...)
	}
	return dst, nil
}

// pruneMSICache keeps the named packages, and the newest others up to two in all.
func pruneMSICache(cacheDir string, keep ...string) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	type item struct {
		name    string
		modTime time.Time
		pinned  bool
	}
	var msis []item
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".msi") {
			continue
		}
		info, ierr := de.Info()
		var mt time.Time
		if ierr == nil {
			mt = info.ModTime()
		}
		pinned := slices.ContainsFunc(keep, func(k string) bool { return strings.EqualFold(k, de.Name()) })
		msis = append(msis, item{name: de.Name(), modTime: mt, pinned: pinned})
	}
	if len(msis) <= 2 {
		return
	}
	sort.Slice(msis, func(i, j int) bool {
		if msis[i].pinned != msis[j].pinned {
			return msis[i].pinned
		}
		if !msis[i].modTime.Equal(msis[j].modTime) {
			return msis[i].modTime.After(msis[j].modTime)
		}
		return msis[i].name > msis[j].name
	})
	for _, it := range msis[2:] {
		if !it.pinned {
			_ = os.Remove(filepath.Join(cacheDir, it.name))
		}
	}
}

func (e *Engine) applyWindowsMSI(ctx context.Context, m release.Manifest, stageDir string, chosen *release.ArtifactSpec, rec *RunRecord, j *journal, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	// The server keeps serving until msiexec stops it, so every failure here replaced nothing.
	abort := func(reason string, cause error) (RunRecord, error) {
		e.notStarted(rec, cause, reason, false)
		return finish("failed", cause)
	}
	if e.cfg.DataDir == "" {
		return abort(reasonUnknown, errors.New("updater data_dir is not configured"))
	}
	if err := msiInProgress(); err != nil {
		return abort(reasonUnknown, err)
	}

	dumpPath := filepath.Join(e.backupDir(), fmt.Sprintf("pre-update-%s.dump", rec.StartedAt.Format("20060102T150405Z")))
	j.Dump = filepath.Base(dumpPath)
	if err := e.reach(j, rec, stepBackup); err != nil {
		return abort(reasonBackupFailed, err)
	}
	if e.hasDB() {
		if err := e.backupDB(ctx, dumpPath); err != nil {
			return abort(reasonBackupFailed, onVolume(folderData, fmt.Errorf("pre-update backup failed: %w", err)))
		}
		rec.BackupFile = filepath.Base(dumpPath)
	}

	srcMSI := filepath.Join(stageDir, chosen.Filename)
	cachedMSI, err := cacheWindowsMSI(e.cfg.DataDir, srcMSI, m.Version, rec.FromVersion)
	if err != nil {
		return abort(reasonInstallFailed, onVolume(folderData, fmt.Errorf("cache msi: %w", err)))
	}
	return e.launchWindowsMSI(rec, cachedMSI, finish)
}

func (e *Engine) launchWindowsMSI(rec *RunRecord, msiPath string, finish func(string, error) (RunRecord, error)) (RunRecord, error) {
	update := rec.Trigger != "rollback" // a rollback is judged as before, without steps
	abort := func(cause error) (RunRecord, error) {
		if update {
			e.notStarted(rec, cause, reasonInstallFailed, false)
		}
		return finish("failed", cause)
	}
	logDir := filepath.Join(e.cfg.DataDir, "updater-logs")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		return abort(onVolume(folderData, fmt.Errorf("create msi log dir: %w", err)))
	}
	logPath := filepath.Join(logDir, fmt.Sprintf("msi-%s.log", rec.ID))
	pending := pendingMSIUpdate{
		RunID:       rec.ID,
		Product:     rec.Product,
		FromVersion: rec.FromVersion,
		ToVersion:   rec.ToVersion,
		Channel:     rec.Channel,
		Trigger:     rec.Trigger,
		MSIPath:     msiPath,
		LogPath:     logPath,
		BackupFile:  rec.BackupFile,
		StartedAt:   rec.StartedAt,
	}
	now := time.Now().UTC()
	if update {
		pending.Applied, pending.AppliedKnown = e.snapshot()
		next := *rec
		next.Step, next.StepAt = stepInstall, &now
		if err := e.writeJournal(&journal{Step: stepInstall, Run: next}); err != nil {
			return abort(err)
		}
	}
	if err := writeJSONAtomic(e.pendingPath(), pending); err != nil {
		return abort(onVolume(folderData, fmt.Errorf("write pending state: %w", err)))
	}
	if update && e.usesState() {
		if err := e.saveState(e.stateFor(*rec, stepInstall)); err != nil {
			_ = os.Remove(e.pendingPath())
			return abort(fmt.Errorf("save update state: %w", err))
		}
	}
	e.removeJournal() // from here updater-pending.json is the record
	recorded := make(chan struct{})
	defer close(recorded) // the final status must be written after "running"
	exited := func(code int) {
		<-recorded
		ctx, cancel := context.WithTimeout(context.Background(), e.getReconcileTimeout())
		defer cancel()
		_ = e.reconcilePending(ctx, code)
	}
	if err := startMSIFn(msiPath, logPath, exited); err != nil {
		_ = os.Remove(e.pendingPath())
		return abort(fmt.Errorf("start msiexec: %w", err))
	}
	rec.Status = "running"
	if update {
		rec.Step, rec.StepAt = stepInstall, &now
	}
	e.recordRun(*rec)
	return *rec, nil
}

// ReconcilePending finalizes an interrupted Windows MSI update or rollback after service restart.
func (e *Engine) ReconcilePending(ctx context.Context) error {
	return e.reconcilePending(ctx, 0)
}

// reconcilePending takes the msiexec exit code when it is known (0 otherwise).
func (e *Engine) reconcilePending(ctx context.Context, exitCode int) error {
	if e.cfg.DataDir == "" {
		return nil
	}
	e.reconcileMu.Lock()
	defer e.reconcileMu.Unlock()

	raw, err := os.ReadFile(e.pendingPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var pending pendingMSIUpdate
	if err := json.Unmarshal(raw, &pending); err != nil || pending.RunID == "" {
		// A damaged pending file is evidence: the state recovery judges the run, not this.
		return fmt.Errorf("pending file cannot be read: %v", err)
	}
	if !waitMSIIdle(ctx) {
		return errors.New("Windows Installer is still active; the pending run stays open")
	}

	e.mu.Lock()
	e.busy = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.busy = false
		e.mu.Unlock()
	}()

	rctx, rcancel := context.WithTimeout(ctx, e.getReconcileTimeout())
	var wg sync.WaitGroup
	if pending.LogPath != "" || exitCode != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			handleMSILogError := func() bool {
				if msiStatus(pending.LogPath, exitCode) == 0 {
					return false
				}
				// MSI already exited with error and rolled back; wait briefly for the old
				// service to answer /readyz so active-version verification succeeds fast.
				_ = e.waitReadyWithTimeout(rctx, "", 30*time.Second)
				rcancel()
				return true
			}
			if handleMSILogError() {
				return
			}
			t := time.NewTicker(500 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-rctx.Done():
					return
				case <-t.C:
					if handleMSILogError() {
						return
					}
				}
			}
		}()
	}
	// A boot recovery verdict for this run (deploy/windows/recovery.ps1) is a bounded result:
	// it already repaired or kept a healthy version, so the wait below is short. The verdict
	// never decides the status by itself: a short wait confirms the version is still healthy;
	// the checks that follow judge the run (a rolled_back verdict turns the code at the end
	// into a genuine rollback instead of "update verification failed"). The boot task may
	// still be holding the state lock when the service starts, so the verdict is polled.
	waitUntil := time.Now().Add(e.getReconcileTimeout())
	verdict := ""
	verdictVersion := ""
	var readyErr error
	for {
		if verdict == "" && e.usesState() {
			if v, ver, ok := e.recoveryVerdict(pending.RunID); ok {
				verdict, verdictVersion = v, ver
				waitUntil = time.Now().Add(recoveryVerdictWait)
				slog.Info("boot recovery verdict", "run", pending.RunID, "verdict", v, "version", ver)
			}
		}
		left := time.Until(waitUntil)
		if left <= 0 || rctx.Err() != nil {
			if readyErr == nil {
				readyErr = rctx.Err()
				if readyErr == nil {
					readyErr = context.DeadlineExceeded
				}
			}
			break
		}
		want, rolledBack := pending.ToVersion, false
		if verdict == "rolled_back" && verdictVersion != "" {
			// The version recovery found healthy (normally the from_version) must still be
			// there; the rollback status itself is set by the version check below.
			want, rolledBack = verdictVersion, true
		}
		slice := left
		if slice > time.Second {
			slice = time.Second
		}
		sctx, scancel := context.WithTimeout(rctx, slice)
		werr := e.waitReadyWithTimeout(sctx, want, slice)
		scancel()
		if werr == nil {
			if rolledBack {
				readyErr = errRecoveredPrevious
			}
			break
		}
		readyErr = werr
	}
	rcancel()
	wg.Wait()

	rec := RunRecord{
		ID:          pending.RunID,
		Product:     pending.Product,
		FromVersion: pending.FromVersion,
		ToVersion:   pending.ToVersion,
		Channel:     pending.Channel,
		Trigger:     pending.Trigger,
		BackupFile:  pending.BackupFile,
		StartedAt:   pending.StartedAt,
	}
	for _, h := range e.History() {
		if h.ID == pending.RunID {
			rec = h
			break
		}
	}
	now := time.Now().UTC()
	rec.FinishedAt = &now

	recoveredPrev := errors.Is(readyErr, errRecoveredPrevious)
	if readyErr == nil {
		rec.Status = "succeeded"
		rec.ErrorMessage = ""
	} else if recoveredPrev {
		rec.Status = "rolled_back"
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted; boot recovery kept %s running (the new version did not answer)", pending.FromVersion)
	} else {
		activeVer, verErr := fetchActiveVersion(e.cfg.VersionURL)
		status := msiStatus(pending.LogPath, exitCode)
		if verErr == nil && stripVersionV(pending.FromVersion) != "" && stripVersionV(activeVer) == stripVersionV(pending.FromVersion) {
			rec.Status = "rolled_back"
			if status != 0 {
				rec.ErrorMessage = fmt.Sprintf("msi installation failed with status %d; rolled back to %s: %v", status, pending.FromVersion, readyErr)
			} else {
				rec.ErrorMessage = fmt.Sprintf("rolled back to %s: %v", pending.FromVersion, readyErr)
			}
		} else {
			rec.Status = "failed"
			if status != 0 {
				rec.ErrorMessage = fmt.Sprintf("msi installation failed with status %d: %v", status, readyErr)
			} else if verErr == nil && activeVer != "" {
				rec.ErrorMessage = fmt.Sprintf("update verification failed (active version %s): %v", activeVer, readyErr)
			} else {
				rec.ErrorMessage = fmt.Sprintf("update verification failed: %v", readyErr)
			}
		}
	}

	backupFailed := rec.Status != "succeeded" && !recoveredPrev && msiLogMatches(pending.LogPath, backupFailedLine)
	if pending.Trigger != "rollback" {
		e.judgeMSI(&rec, pending, msiStatus(pending.LogPath, exitCode), backupFailed)
	}
	if recoveredPrev {
		// The interrupted install left no exit code; this is the interrupted update, not an
		// install failure (the data stays unknown: migrations may have run before the cut).
		rec.ReasonCode = reasonInterrupted
		rec.Recovered = true
	}
	// The dashboard turns this prefix into a sentence the admin can act on.
	if backupFailed {
		rec.ErrorMessage = "pre-update backup failed, nothing was replaced (see logs\\setup.log): " + rec.ErrorMessage
	}

	e.addInstallerCause(&rec)

	e.recordRun(rec)
	if err := e.saveHistoryStrict(); err != nil {
		return fmt.Errorf("save final history (pending kept for the next start): %w", err)
	}
	_ = os.Remove(e.pendingPath())
	if e.usesState() {
		e.removeStateFor(pending.RunID)
		e.removeRecoveryVerdict(pending.RunID)
	}
	return nil
}

// saveHistoryStrict saves the in-memory history and reports a write error, for the final
// record of an update: nothing is removed before it is on disk.
func (e *Engine) saveHistoryStrict() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.saveHistory()
}

// judgeMSI records what an update through msiexec left behind.
func (e *Engine) judgeMSI(rec *RunRecord, pending pendingMSIUpdate, status int, backupFailed bool) {
	rec.Step = stepInstall // the last step this updater sees: msiexec does the rest
	rec.ReasonCode, rec.Recovered, rec.DataUnchanged = "", false, false
	if rec.Status == "succeeded" {
		return
	}
	rec.Recovered = e.alive(pending.FromVersion, untouchedTimeout)
	ev := readMSILogEvidence(pending.LogPath)
	// Only positive evidence counts: the installer's own "migrations applied: 0" or a backup
	// failure (RunPreUpgrade stops the installer before anything is replaced). A truncated log
	// or one without those lines proves nothing, whatever the migration snapshot says.
	noMigration := ev.migrations == msiMigrationsNone
	rec.DataUnchanged = backupFailed || noMigration && e.unchanged(pending.Applied, pending.AppliedKnown)
	switch {
	case backupFailed:
		rec.ReasonCode = reasonBackupFailed
	case status != 0 && ev.notReady:
		// WaitReady runs after Migrate: a healthy failure here is not a migration failure.
		rec.ReasonCode = reasonNotHealthy
	case status != 0 && ev.migrations == msiMigrationsFailed:
		rec.ReasonCode = reasonMigrationFailed
	case status != 0 && ev.migrations == msiMigrationsDone:
		// Migrations finished, then the installer failed before the server was healthy.
		rec.ReasonCode = reasonNotHealthy
	case status != 0:
		rec.ReasonCode = reasonInstallFailed
	default:
		rec.ReasonCode = reasonNotHealthy
	}
	if status != 0 {
		rec.Detail = &RunDetail{InstallerCode: status}
	}
}

// setup.ps1 announces migrations before it runs them and counts them afterwards.
var (
	migrationsStartLine = regexp.MustCompile(`(?m)^WixQuietExec:\s+\S+Z applying database migrations`)
	migrationsDoneLine  = regexp.MustCompile(`(?m)^WixQuietExec:\s+\S+Z migrations applied: (\d+)\s*$`)
	waitReadyFailLine   = regexp.MustCompile(`(?m)^WixQuietExec:\s+\S+Z (?:ERROR )?(?:the server|License Server) did not become ready\b`)
)

type msiMigrations int

const (
	msiMigrationsUnknown msiMigrations = iota
	msiMigrationsNone
	msiMigrationsDone
	msiMigrationsFailed
)

// msiLogEvidence is what the installer's own output proves about one MSI run. A log that is
// missing or truncated before these lines proves nothing.
type msiLogEvidence struct {
	migrations msiMigrations
	notReady   bool // WaitReady failed: the installer's own line or its FAILED line
	failedLine string
}

// readMSILogEvidence reads the whole log: these lines sit in the middle of a verbose one.
func readMSILogEvidence(logPath string) (ev msiLogEvidence) {
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return ev
	}
	text := decodeMSILogBytes(raw)
	start := migrationsStartLine.FindStringIndex(text)
	done := migrationsDoneLine.FindStringSubmatchIndex(text)
	switch {
	case done != nil && (start == nil || done[0] > start[1]):
		if text[done[2]:done[3]] == "0" {
			ev.migrations = msiMigrationsNone
		} else {
			ev.migrations = msiMigrationsDone
		}
	case start != nil:
		ev.migrations = msiMigrationsFailed
	}
	if m := setupFailedLine.FindStringSubmatch(text); m != nil {
		ev.failedLine = strings.TrimSpace(m[1])
	}
	ev.notReady = waitReadyFailLine.MatchString(text) || strings.Contains(strings.ToLower(ev.failedLine), "did not become ready")
	return ev
}

// msiStatus is the failure code of the install, preferring the log's over the process exit
// code. 0 means no failure is known; 3010 is success that wants a reboot.
func msiStatus(logPath string, exitCode int) int {
	code, ok := ParseMSILogStatus(logPath)
	if !ok {
		code = exitCode
	}
	if code == 3010 {
		return 0
	}
	return code
}

// backupFailedLine is what RunPreUpgrade prints. Only the installer's own output counts: a verbose
// log also quotes the command that would print it.
var backupFailedLine = regexp.MustCompile(`(?m)^WixQuietExec:\s+ERROR the update was stopped: the backup before it did not succeed`)

func msiLogMatches(logPath string, re *regexp.Regexp) bool {
	raw, err := readLogTail(logPath)
	return err == nil && re.MatchString(decodeMSILogBytes(raw))
}

// ParseMSILogStatus extracts the numeric code from "Installation success or error status: N"
// in a Windows Installer log file (UTF-16 LE or UTF-8).
func ParseMSILogStatus(logPath string) (int, bool) {
	if strings.TrimSpace(logPath) == "" {
		return 0, false
	}
	raw, err := readLogTail(logPath)
	if err != nil || len(raw) == 0 {
		return 0, false
	}
	text := decodeMSILogBytes(raw)
	const marker = "Installation success or error status:"
	var code int
	found := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(line[idx+len(marker):])
		end := 0
		for end < len(rest) {
			c := rest[end]
			if (c >= '0' && c <= '9') || (end == 0 && c == '-') {
				end++
				continue
			}
			break
		}
		if end == 0 || (end == 1 && rest[0] == '-') {
			continue
		}
		if v, convErr := strconv.Atoi(rest[:end]); convErr == nil {
			code = v
			found = true
		}
	}
	return code, found
}

func decodeMSILogBytes(raw []byte) string {
	isUTF16LE := len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || bytes.IndexByte(raw, 0) >= 0)
	if !isUTF16LE {
		return string(raw)
	}
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		raw = raw[2:]
	}
	n := len(raw) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	return string(utf16.Decode(u16))
}

func selectPlatformArtifact(m release.Manifest, stageDir, osName string) (*release.ArtifactSpec, error) {
	var chosen *release.ArtifactSpec
	for i := range m.Artifacts {
		a := &m.Artifacts[i]
		if a.Kind == "apk" || a.Kind == "docker" {
			continue
		}
		if a.OS != osName {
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
		return nil, fmt.Errorf("bundle has no installable artifact for %s/%s", osName, runtime.GOARCH)
	}
	return chosen, nil
}

func unpackPlatformArtifact(chosen *release.ArtifactSpec, stageDir, pkgStage string) error {
	if err := os.MkdirAll(pkgStage, 0o750); err != nil {
		return err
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
		if err := copyBinaryFn(src, dst, 0o755); err != nil {
			return err
		}
	}
	return nil
}

var copyBinaryFn = copyFileMode

// restoreOldBinaries puts back every binary that has a .old and reports what it could not.
func restoreOldBinaries(binDir string, names []string) error {
	var errs []error
	for _, name := range names {
		dst := filepath.Join(binDir, name)
		old := dst + ".old"
		if _, err := os.Stat(old); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		if err := os.Rename(old, dst); err != nil {
			errs = append(errs, err)
		}
	}
	syncDir(binDir)
	return errors.Join(errs...)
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

	insertedAny := false
	for _, tid := range tenants {
		tDir := filepath.Join(apkBaseDir, tid)
		if err := os.MkdirAll(tDir, 0o750); err != nil {
			return err
		}
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		stored := hex.EncodeToString(rnd[:]) + ".apk"
		dst := filepath.Join(tDir, stored)
		if err := copyFileMode(apkPath, dst, 0o644); err != nil {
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
		} else {
			insertedAny = true
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	if insertedAny {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.instance_settings (key, value, updated_by, updated_at)
			VALUES ('agent.update_rollout_percent', '0'::jsonb, 'updater:pilot-apk', now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_notify('cendoryx_settings', 'agent.update_rollout_percent')`); err != nil {
			_ = tx.Rollback(ctx)
			return err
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
	if cerr == nil {
		cerr = out.Sync() // a power cut must not leave an empty program or migration behind
	}
	err2 := out.Close()
	syncDir(filepath.Dir(dst))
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

// CLIDockerRunner drives docker pull/load/inspect/tag/compose using pinned image digests or offline archives.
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

func (d *CLIDockerRunner) Load(ctx context.Context, tarGzPath string) (string, error) {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gzr.Close()
	cmd := exec.CommandContext(ctx, "docker", "load")
	cmd.Stdin = gzr
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	var refOrID string
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if _, after, ok := strings.Cut(line, "Loaded image ID:"); ok {
			refOrID = strings.TrimSpace(after)
		} else if _, after, ok := strings.Cut(line, "Loaded image:"); ok {
			refOrID = strings.TrimSpace(after)
		}
	}
	if refOrID == "" {
		return "", fmt.Errorf("unexpected docker load output: %s", strings.TrimSpace(string(out)))
	}
	return refOrID, nil
}

func (d *CLIDockerRunner) ImageID(ctx context.Context, refOrID string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", refOrID).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return "", errors.New("empty image id from docker inspect")
	}
	return id, nil
}

func (d *CLIDockerRunner) Tag(ctx context.Context, src, dst string) error {
	if out, err := exec.CommandContext(ctx, "docker", "tag", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *CLIDockerRunner) ComposeUp(ctx context.Context, composeFile, envFile string, noDeps bool, services ...string) error {
	args := []string{"compose"}
	if composeFile != "" {
		args = append(args, "-f", composeFile)
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	args = append(args, "up", "-d", "--no-build")
	if noDeps {
		args = append(args, "--no-deps")
	}
	args = append(args, services...)
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *CLIDockerRunner) ComposeWait(ctx context.Context, composeFile, envFile, service string) error {
	args := []string{"compose"}
	if composeFile != "" {
		args = append(args, "-f", composeFile)
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	args = append(args, "wait", service)
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return fmt.Errorf("%v: %s %s", err, strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()))
	}
	for _, line := range strings.Split(strings.ReplaceAll(stdout.String(), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if code, convErr := strconv.Atoi(line); convErr == nil && code != 0 {
			return fmt.Errorf("service %s exited with code %d", service, code)
		}
	}
	return nil
}

// ComposeImages renders the project as JSON, so Compose's own defaults
// (${CENDORYX_API_IMAGE:-cendoryx-api:...}) are resolved exactly as ComposeUp resolves them.
// `config --images` is not enough: it prints bare image names without their service.
func (d *CLIDockerRunner) ComposeImages(ctx context.Context, composeFile, envFile string) (map[string]string, error) {
	args := []string{"compose"}
	if composeFile != "" {
		args = append(args, "-f", composeFile)
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	args = append(args, "config", "--format", "json")
	// Compose writes warnings (an obsolete version attribute, for one) to stderr even when
	// the render succeeds. Only stdout is the JSON; stderr is kept for the error message.
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var rendered struct {
		Services map[string]struct {
			Image string `json:"image"`
		} `json:"services"`
	}
	if jerr := json.Unmarshal(stdout.Bytes(), &rendered); jerr != nil {
		return nil, fmt.Errorf("docker compose config: %w (stderr: %s)", jerr, strings.TrimSpace(stderr.String()))
	}
	byService := make(map[string]string, len(rendered.Services))
	for svc, v := range rendered.Services {
		byService[svc] = v.Image
	}
	byEnv := make(map[string]string, len(dockerImageEnvKey))
	for _, envKey := range dockerImageEnvKey {
		svc := strings.TrimSuffix(strings.TrimPrefix(envKey, "CENDORYX_"), "_IMAGE")
		svc = strings.ToLower(svc)
		if ref := strings.TrimSpace(byService[svc]); ref != "" {
			byEnv[envKey] = ref
		}
	}
	return byEnv, nil
}

func (d *CLIDockerRunner) RunDetached(ctx context.Context, args ...string) error {
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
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
