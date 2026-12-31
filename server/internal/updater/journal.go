package updater

// The step log of a native update. It is written and fsynced BEFORE each step, so a power cut or
// a kill leaves a record the next start finishes the run from, once. Recovery acts on it as root
// or SYSTEM, so it lives beside the programs, which only they can write, and what it names is
// checked before anything is touched.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	stepVerify  = "verify"
	stepBackup  = "backup"
	stepInstall = "install"
	stepMigrate = "migrate"
	stepCheck   = "check"
	stepRestore = "restore" // step log only: the record keeps the step that failed
)

const (
	reasonDiskLow         = "disk_low"
	reasonBackupFailed    = "backup_failed"
	reasonBundleInvalid   = "bundle_invalid"
	reasonLicenseDenied   = "license_denied"
	reasonServiceStop     = "service_stop_failed"
	reasonInstallFailed   = "install_failed"
	reasonMigrationFailed = "migration_failed"
	reasonNotHealthy      = "not_healthy"
	reasonInterrupted     = "interrupted"
	reasonUnknown         = "unknown"
)

// A large database gets an hour to be saved and an hour to come back.
const dbTimeout = time.Hour

// untouchedTimeout is for asking a server that was never stopped.
const untouchedTimeout = 5 * time.Second

// Variables so tests can shorten them.
var (
	stepTimeout    = 10 * time.Minute // the other steps together
	dbStartTimeout = 2 * time.Minute  // PostgreSQL may still be starting after a power cut
)

// Folder codes of a full disk, as the screens name them.
const (
	folderData     = "data"
	folderProgram  = "program"
	folderTemp     = "temp"
	folderDatabase = "database" // PostgreSQL's own volume, whose free space is not known here
)

// RunDetail holds the facts of a failure that may leave the server: numbers and codes, never
// error text (PostgreSQL errors can carry phone serials or employee numbers).
type RunDetail struct {
	DiskFreeBytes uint64 `json:"disk_free_bytes,omitempty"`
	DiskNeedBytes uint64 `json:"disk_need_bytes,omitempty"`
	Migration     string `json:"migration,omitempty"`
	SQLState      string `json:"sqlstate,omitempty"`
	InstallerCode int    `json:"installer_code,omitempty"`
	// DiskFolder says where the disk was full; DiskFreeBytes is read on that volume.
	DiskFolder string `json:"disk_folder,omitempty"`
	// Superseded marks a record closed only because a later attempt replaced it.
	Superseded bool `json:"superseded,omitempty"`
}

type journal struct {
	Step      string    `json:"step"`
	Run       RunRecord `json:"run"`
	TempDir   string    `json:"temp_dir,omitempty"`
	Dump      string    `json:"dump,omitempty"` // file name in updater-backups
	Bins      []string  `json:"bins,omitempty"`
	MigBackup string    `json:"mig_backup,omitempty"` // folder name in updater-backups
	// UpdaterSHA256 is what the new updater staged beside the running one must still be.
	UpdaterSHA256 string `json:"updater_sha256,omitempty"`
	// MigrationsBegun is set before the first migration may run.
	MigrationsBegun bool     `json:"migrations_begun,omitempty"`
	RestoreDB       bool     `json:"restore_db,omitempty"`
	Applied         []string `json:"applied,omitempty"`
	AppliedKnown    bool     `json:"applied_known,omitempty"`
}

// dbOps is the database as an update sees it; tests replace it.
type dbOps struct {
	Ping    func(context.Context) error
	Dump    func(ctx context.Context, path string) error
	Check   func(ctx context.Context, path string) error
	Restore func(ctx context.Context, path string) error
	Applied func(context.Context) ([]string, error)
	Migrate func(ctx context.Context, pkgStage string) (bool, error)
}

func (e *Engine) ops() dbOps {
	if e.testDB != nil {
		return *e.testDB
	}
	return dbOps{
		Ping:    func(ctx context.Context) error { return pingDB(ctx, e.cfg.DatabaseURL) },
		Dump:    e.pgDump,
		Check:   e.pgCheckDump,
		Restore: e.pgRestore,
		Applied: e.appliedMigrations,
		Migrate: e.applyMigrations,
	}
}

func (e *Engine) hasDB() bool { return !e.skipDBForTest && e.cfg.DatabaseURL != "" }

func (e *Engine) appliedMigrations(ctx context.Context) ([]string, error) {
	pool, err := pgxpool.New(ctx, e.cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('cendoryx_deploy.applied_migration') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT name FROM cendoryx_deploy.applied_migration ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// snapshot lists the applied migrations; false means they could not be read.
func (e *Engine) snapshot() ([]string, bool) {
	if !e.hasDB() {
		return nil, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	names, err := e.ops().Applied(ctx)
	if err != nil {
		slog.Warn("cannot list applied migrations", "error", err)
		return nil, false
	}
	return names, true
}

func (e *Engine) unchanged(before []string, known bool) bool {
	if !known {
		return false
	}
	after, ok := e.snapshot()
	return ok && slices.Equal(before, after)
}

// alive reports that version answers ready: the only proof that a server came back.
func (e *Engine) alive(version string, timeout time.Duration) bool {
	return stripVersionV(version) != "" && e.waitReadyWithTimeout(context.Background(), version, timeout) == nil
}

func (e *Engine) startService() {
	if e.svc == nil {
		return
	}
	if err := e.svc.Start(context.Background()); err != nil {
		slog.Warn("start service", "error", err)
	}
}

func (e *Engine) backupDir() string { return filepath.Join(e.cfg.DataDir, "updater-backups") }

// journalPath is in the program folder, outside the data dir the service owns. updater-backups is
// the fallback when there is no program folder of the updater's own.
func (e *Engine) journalPath() string {
	if e.cfg.BinDir != "" && ownedByUpdater(e.cfg.BinDir) {
		return filepath.Join(e.cfg.BinDir, "updater-journal.json")
	}
	return filepath.Join(e.backupDir(), "journal.json")
}

func (e *Engine) writeJournal(j *journal) error {
	// The dump and the kept migrations go into updater-backups, so it is ready before any step.
	dir := e.backupDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return onVolume(folderData, err)
	}
	if err := claimDir(dir); err != nil {
		return onVolume(folderData, err)
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	path := e.journalPath()
	if err := writeFileDurable(path, b, 0o640); err != nil {
		folder := folderProgram
		if filepath.Dir(path) != e.cfg.BinDir {
			folder = folderData
		}
		return onVolume(folder, fmt.Errorf("write step log: %w", err))
	}
	return nil
}

// syncDir makes a rename or removal survive a power cut. Windows cannot sync a folder; NTFS
// journals the rename itself.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// syncFile puts a file's content and its name on disk.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	syncDir(filepath.Dir(path))
	return err
}

// readJournal trusts only what the updater itself wrote: a restore runs from it as root.
func (e *Engine) readJournal() (*journal, bool) {
	path := e.journalPath()
	if !ownedByUpdater(filepath.Dir(path)) || !ownedByUpdater(path) {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var j journal
	if err := json.Unmarshal(raw, &j); err != nil || j.Step == "" || j.Run.ID == "" {
		return nil, false
	}
	return &j, true
}

var (
	dumpName      = regexp.MustCompile(`^pre-update-\d{8}T\d{6}Z\.dump$`)
	migBackupName = regexp.MustCompile(`^mig-old-[0-9A-Za-z-]+$`)
)

// plainOrAbsent reports that path is of this kind itself (a link or a junction is not) or missing.
func plainOrAbsent(path string, kind os.FileMode) bool {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && info.Mode().Type() == kind
}

// checkJournal refuses a log that points anywhere an update does not write: recovery removes,
// renames and restores what it names, so these are names, never addresses.
func (e *Engine) checkJournal(j *journal) error {
	known := targetBinaryNames(e.cfg.Product)
	for _, name := range j.Bins {
		if !slices.Contains(known, name) {
			return fmt.Errorf("unknown program %q", name)
		}
	}
	if t := j.TempDir; t != "" && (t != filepath.Clean(t) || filepath.Dir(t) != filepath.Clean(os.TempDir()) ||
		!strings.HasPrefix(filepath.Base(t), "cdx-upd-") || !plainOrAbsent(t, os.ModeDir)) {
		return fmt.Errorf("unexpected temporary folder %q", t)
	}
	if (j.Dump != "" || j.MigBackup != "") && !plainOrAbsent(e.backupDir(), os.ModeDir) {
		return errors.New("updater-backups is not a folder")
	}
	if j.Dump != "" && (!dumpName.MatchString(j.Dump) || !plainOrAbsent(filepath.Join(e.backupDir(), j.Dump), 0)) {
		return fmt.Errorf("unexpected dump %q", j.Dump)
	}
	if j.MigBackup != "" && (!migBackupName.MatchString(j.MigBackup) || !plainOrAbsent(filepath.Join(e.backupDir(), j.MigBackup), os.ModeDir)) {
		return fmt.Errorf("unexpected migration backup %q", j.MigBackup)
	}
	return nil
}

func (e *Engine) removeJournal() {
	if e.cfg.DataDir == "" {
		return
	}
	path := e.journalPath()
	if err := os.Remove(path); err == nil {
		syncDir(filepath.Dir(path))
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Warn("remove step log", "error", err)
	}
}

// reach writes a step down before its work starts. On an error the record stays at the step
// before, and the caller must not start this one.
func (e *Engine) reach(j *journal, rec *RunRecord, step string) error {
	now := time.Now().UTC()
	next := *rec
	next.Step, next.StepAt = step, &now
	j.Step, j.Run = step, next
	if err := e.writeJournal(j); err != nil {
		return err
	}
	*rec = next
	e.recordRun(next)
	if e.onStep != nil {
		e.onStep(step)
	}
	return nil
}

var diskFullText = regexp.MustCompile(`(?i)no space left|not enough space|disk full`)

func reasonFor(err error, fallback string) string {
	if err != nil && (errors.Is(err, syscall.ENOSPC) || diskFullText.MatchString(err.Error())) {
		return reasonDiskLow
	}
	return fallback
}

// volumeError says which folder a failed step was writing to.
type volumeError struct {
	folder string
	error
}

func (v volumeError) Unwrap() error { return v.error }

func onVolume(folder string, err error) error {
	if err == nil {
		return nil
	}
	return volumeError{folder, err}
}

// classify sets the reason code of a failure and, for a full disk, where and what was free.
func (e *Engine) classify(rec *RunRecord, cause error, fallback string) {
	rec.ReasonCode = reasonFor(cause, fallback)
	var at volumeError
	if rec.ReasonCode != reasonDiskLow || !errors.As(cause, &at) {
		return // an unknown place says nothing rather than the wrong volume
	}
	if rec.Detail == nil {
		rec.Detail = &RunDetail{}
	}
	rec.Detail.DiskFolder = at.folder
	dir := map[string]string{folderData: e.cfg.DataDir, folderProgram: e.cfg.BinDir, folderTemp: os.TempDir()}[at.folder]
	if dir == "" {
		return
	}
	if free, err := freeDiskFn(existingFolder(dir)); err == nil {
		rec.Detail.DiskFreeBytes = free
	}
}

// notStarted marks a failure that replaced nothing. stopped says the service was asked to stop.
func (e *Engine) notStarted(rec *RunRecord, cause error, reason string, stopped bool) {
	e.classify(rec, cause, reason)
	rec.DataUnchanged = true
	timeout := untouchedTimeout
	if stopped {
		e.startService()
		timeout = e.cfg.HealthTimeout
	}
	rec.Recovered = e.alive(rec.FromVersion, timeout)
}

var (
	failedMigration = regexp.MustCompile(`^([0-9]{4}_[a-z0-9_]+\.sql):`)
	// psql -v VERBOSITY=verbose prints "ERROR:  42P01: ...". Notices carry codes too, so only an
	// error's counts; a translated server gives none rather than a wrong one.
	sqlStateText = regexp.MustCompile(`(?:ERROR|FATAL|PANIC):  ([0-9A-Z]{5}): `)
)

func migrationDetail(err error) *RunDetail {
	d := &RunDetail{}
	if m := failedMigration.FindStringSubmatch(err.Error()); m != nil {
		d.Migration = m[1]
	}
	if m := sqlStateText.FindStringSubmatch(err.Error()); m != nil {
		d.SQLState = m[1]
	}
	if *d == (RunDetail{}) {
		return nil
	}
	return d
}

// backupDB saves the database and proves the dump can be read back; a half dump is removed.
func (e *Engine) backupDB(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	ops := e.ops()
	if err := ops.Dump(ctx, path); err != nil {
		_ = os.Remove(path)
		return err
	}
	_ = os.Chmod(path, 0o640) // whatever the umask, nobody else may write what root restores
	// On disk before anything is replaced (pg_dump syncs the file, not the folder it is named in).
	if err := syncFile(path); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := ops.Check(ctx, path); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("the dump cannot be read back: %w", err)
	}
	return nil
}

// waitDB waits for PostgreSQL to answer.
func (e *Engine) waitDB() error {
	if !e.hasDB() {
		return nil
	}
	deadline := time.Now().Add(dbStartTimeout)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := e.ops().Ping(ctx)
		cancel()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("database is not answering: %w", err)
		}
		time.Sleep(2 * time.Second)
	}
}

// trusted reports something in updater-backups that only the updater can have written.
func (e *Engine) trusted(name string) (string, bool) {
	path := filepath.Join(e.backupDir(), filepath.Base(name))
	return path, ownedByUpdater(e.backupDir()) && ownedByUpdater(path)
}

func (e *Engine) restoreDB(dump string) error {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()
	ops := e.ops()
	path, ok := e.trusted(dump)
	if !ok {
		return fmt.Errorf("dump %s is missing", filepath.Base(dump))
	}
	// A restore drops the schemas first, so the dump is proven before anything is dropped.
	if err := ops.Check(ctx, path); err != nil {
		return fmt.Errorf("dump cannot be read: %w", err)
	}
	return ops.Restore(ctx, path)
}

// restore puts the previous program and migrations back and, when j.RestoreDB, the database. It
// is safe to run again. The status is rolled_back only if the previous version then answers;
// the error says what could not be put back.
func (e *Engine) restore(j *journal, rec *RunRecord) (string, error) {
	j.Step, j.Run = stepRestore, *rec
	if err := e.writeJournal(j); err != nil {
		// Putting the server back matters more; the log still names the step before.
		slog.Warn("could not log the restore", "error", err)
	}
	if e.onStep != nil {
		e.onStep(stepRestore)
	}
	if e.svc != nil {
		_ = e.svc.Stop(context.Background())
	}
	binErr := restoreOldBinaries(e.cfg.BinDir, j.Bins)
	if binErr != nil {
		binErr = fmt.Errorf("program restore failed: %w", binErr)
		slog.Error("restore binaries", "error", binErr)
	}
	if j.MigBackup != "" && e.cfg.MigrationsDir != "" {
		backup, ok := e.trusted(j.MigBackup)
		if st, err := os.Stat(backup); ok && err == nil && st.IsDir() {
			_ = os.RemoveAll(e.cfg.MigrationsDir)
			if err := copyDir(backup, e.cfg.MigrationsDir); err != nil {
				slog.Error("restore migrations", "error", err)
			}
		}
	}
	// Also when nothing is restored: the previous version cannot answer without its database.
	dbErr := e.waitDB()
	if j.RestoreDB && e.hasDB() {
		if dbErr == nil {
			dbErr = e.restoreDB(j.Dump)
		}
		if dbErr == nil {
			rec.DBRestored = true
		} else {
			dbErr = fmt.Errorf("DB restore failed: %w", dbErr)
			slog.Error("database restore during rollback failed", "error", dbErr)
		}
	}
	e.startService()
	// One binary left new beside a restored one can still answer, so that is not recovered.
	rec.Recovered = binErr == nil && e.alive(rec.FromVersion, e.cfg.HealthTimeout)
	rec.DataUnchanged = !j.MigrationsBegun && e.unchanged(j.Applied, j.AppliedKnown)
	status := "failed"
	if rec.Recovered {
		status = "rolled_back"
	}
	return status, errors.Join(binErr, dbErr)
}

// conclude writes the final record of a recovered run and drops the step log.
func (e *Engine) conclude(rec RunRecord, status string, cause error) {
	now := time.Now().UTC()
	rec.Status, rec.FinishedAt = status, &now
	if cause != nil {
		rec.ErrorMessage = cause.Error()
	}
	e.recordRun(rec)
	if status != "succeeded" {
		e.dropStagedUpdater()
	}
	if e.saveHistoryStrict() == nil {
		e.removeJournal()
		if e.usesState() {
			e.removeStateFor(rec.ID)
		}
	}
}

// startRecovery finishes, once, what a power cut or a kill left half done. A Windows MSI run that
// reached msiexec has updater-pending.json and is judged by ReconcilePending instead.
func (e *Engine) startRecovery() {
	if e.cfg.DataDir == "" {
		return
	}
	st, hasState := e.loadState()
	pending, pendingOK := readPending(e)
	keep := make([]string, 0, 2)
	if pendingOK {
		keep = append(keep, pending.RunID)
	}
	if hasState {
		keep = append(keep, st.RunID)
	}
	if len(keep) == 0 {
		keep = e.openRuns()
	}
	e.closeStale(keep...)

	if pendingOK {
		e.removeJournal()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), e.getReconcileTimeout())
			defer cancel()
			_ = e.ReconcilePending(ctx)
		}()
		// The state names another run than the pending file: that run is finished from state.
		if hasState && st.RunID != pending.RunID {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), e.getReconcileTimeout())
				defer cancel()
				_ = e.recoverState(ctx)
			}()
		}
		return
	}
	if e.cfg.Mode != "native" {
		return
	}
	// A valid state is trusted before the generic fallback, even when the data history still
	// says "running" or the pending file was lost, zeroed or damaged.
	if hasState {
		e.busy = true
		go func() {
			defer func() {
				e.mu.Lock()
				e.busy = false
				e.mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), e.getReconcileTimeout())
			defer cancel()
			_ = e.recoverState(ctx)
		}()
		return
	}
	_, err := os.Lstat(e.journalPath())
	hist := e.History()
	if err != nil && (len(hist) == 0 || hist[0].Status != "running") {
		return
	}
	e.busy = true // set before the HTTP server can take another apply
	go func() {
		defer func() {
			e.mu.Lock()
			e.busy = false
			e.mu.Unlock()
		}()
		e.recoverInterrupted()
	}()
}

// openRuns are the records something may still finish: the one msiexec holds, or else the newest
// and the one the step log names.
func (e *Engine) openRuns() []string {
	if pending, ok := readPending(e); ok {
		return []string{pending.RunID}
	}
	var open []string
	if hist := e.History(); len(hist) > 0 {
		open = append(open, hist[0].ID)
	}
	if j, ok := e.readJournal(); ok {
		open = append(open, j.Run.ID)
	}
	return open
}

// closeStale ends every other "running" record, restoring nothing: a starting updater runs none,
// and a later attempt has replaced these. An updater 0.5.0 that was cut off leaves them behind,
// and they would block every update.
func (e *Engine) closeStale(keep ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	changed := false
	for i := range e.history {
		r := &e.history[i]
		if r.Status != "running" || slices.Contains(keep, r.ID) {
			continue
		}
		end := time.Now().UTC()
		if i > 0 {
			end = e.history[i-1].StartedAt // over by the time the next one began
		}
		if r.Detail == nil {
			r.Detail = &RunDetail{}
		}
		r.Detail.Superseded = true
		r.Status, r.FinishedAt = "failed", &end
		r.ErrorMessage = "interrupted before it finished; a later attempt replaced it, so nothing was restored"
		changed = true
	}
	if changed {
		e.saveHistory()
	}
}

func (e *Engine) recoverInterrupted() {
	j, ok := e.readJournal()
	if !ok {
		e.recoverUnlogged()
		e.removeJournal()
		return
	}
	for _, h := range e.History() {
		if h.ID == j.Run.ID && h.Status != "running" {
			e.removeJournal() // the run finished; only its log was left
			return
		}
	}
	rec := j.Run
	// A later update has passed this one: its dump and its .old files are older than the server.
	if slices.ContainsFunc(e.History(), func(h RunRecord) bool { return h.Status == "succeeded" && h.StartedAt.After(rec.StartedAt) }) {
		e.closeStale()
		e.dropStagedUpdater()
		e.removeJournal()
		return
	}
	if err := e.checkJournal(j); err != nil {
		// Nothing the log names is touched: a person has to look. The log stays until the next start.
		slog.Error("the step log of an interrupted update cannot be followed", "run", rec.ID, "error", err)
		e.startService()
		now := time.Now().UTC()
		rec.Status, rec.FinishedAt = "failed", &now
		rec.ReasonCode, rec.Recovered, rec.DataUnchanged = reasonInterrupted, false, false
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted and its step log cannot be trusted (%v); nothing was restored", err)
		e.recordRun(rec)
		return
	}
	if j.TempDir != "" {
		_ = os.RemoveAll(j.TempDir)
	}
	step := j.Step
	if e.effectiveOS() == "windows" && step != stepVerify {
		// msiexec was never launched (there is no pending file), so nothing was replaced.
		step = stepBackup
		rec.Step = stepBackup
	}
	cause := fmt.Errorf("the update was interrupted at %s", j.Step)
	slog.Warn("finishing an interrupted update", "run", rec.ID, "step", j.Step)
	if rec.ReasonCode == "" {
		rec.ReasonCode = reasonInterrupted
	}
	switch step {
	case stepVerify, stepBackup:
		if j.Dump != "" {
			_ = os.Remove(filepath.Join(e.backupDir(), j.Dump))
			rec.BackupFile = ""
		}
		_ = e.waitDB() // a slow PostgreSQL must not read as a server that stayed down
		e.notStarted(&rec, nil, reasonInterrupted, true)
		e.conclude(rec, "failed", cause)
		return
	case stepCheck:
		// The new version may already hold data the dump does not. It gets its full health time
		// only once PostgreSQL is up, and without PostgreSQL it is not judged at all.
		if err := e.waitDB(); err != nil {
			e.startService()
			e.conclude(rec, "failed", fmt.Errorf("%w: %v; the new version was not checked and the dump was not restored", cause, err))
			return
		}
		e.startService()
		if e.alive(rec.ToVersion, e.cfg.HealthTimeout) {
			// A cut before the updater's own rename would leave it behind the server, which blocks
			// the next update (updater_outdated), so the swap is finished here.
			// shortcut: the pilot APK is not published again; the next update does it.
			rec.ReasonCode = ""
			replaced := e.installStaged(j)
			e.conclude(rec, "succeeded", nil)
			if replaced {
				exitFn(3)
			}
			return
		}
		j.RestoreDB = rec.MigrationsApplied
	case stepInstall, stepMigrate:
		j.RestoreDB = true
		j.MigrationsBegun = step == stepMigrate
		rec.MigrationsApplied = step == stepMigrate
	case stepRestore: // go again with the same choices and the same dump
	default:
		e.recoverUnlogged()
		e.removeJournal()
		return
	}
	status, err := e.restore(j, &rec)
	if err != nil {
		cause = fmt.Errorf("%w (also %v)", cause, err)
	}
	e.conclude(rec, status, cause)
}

// recoverUnlogged handles a "running" record with no step log: a rollback, or an older updater.
// Nothing says what was replaced, so only a half renamed rollback is undone and the answer is
// read back.
func (e *Engine) recoverUnlogged() {
	hist := e.History()
	if len(hist) == 0 || hist[0].Status != "running" {
		return
	}
	rec := hist[0]
	if e.cfg.BinDir != "" {
		revertRollbackBinaries(e.cfg.BinDir, targetBinaryNames(e.cfg.Product))
	}
	_ = e.waitDB()
	e.startService()
	_ = e.waitReadyWithTimeout(context.Background(), "", e.cfg.HealthTimeout)
	rec.ReasonCode = reasonInterrupted
	cause := errors.New("the update was interrupted")
	switch {
	case e.alive(rec.FromVersion, untouchedTimeout):
		rec.Recovered = true
		e.conclude(rec, "rolled_back", cause)
	case e.alive(rec.ToVersion, untouchedTimeout):
		rec.ReasonCode = ""
		e.conclude(rec, "succeeded", nil)
	default:
		e.conclude(rec, "failed", cause)
	}
}
