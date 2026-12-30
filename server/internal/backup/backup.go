// Package backup implements scheduled and manual installation backups (pilot plan Task 9),
// encrypting the bootstrap file with Argon2id + AES-256-GCM when a passphrase is set.
package backup

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cendoryx/cendoryx/server/internal/pgdump"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"golang.org/x/crypto/argon2"
)

const bootstrapSealLabel = "cendoryx-bootstrap-v1"

// ErrAlreadyRunning is returned when a backup is requested while another is in progress.
var ErrAlreadyRunning = errors.New("a backup is already running")

type sealedBootstrap struct {
	Version    int    `json:"v"`
	Salt       string `json:"salt"`
	Ciphertext string `json:"ciphertext"`
}

// SealBootstrap encrypts bootstrap file bytes under a passphrase using Argon2id + secretbox.
func SealBootstrap(plain []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("backup passphrase must not be empty")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(passphrase), salt, 1, 64*1024, 1, secretbox.KeySize)
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	ct, err := box.Seal(plain, bootstrapSealLabel)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(sealedBootstrap{
		Version:    1,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Ciphertext: ct,
	})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// OpenBootstrap decrypts a cendoryx.conf.enc produced by SealBootstrap.
func OpenBootstrap(sealed []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("backup passphrase is required")
	}
	var env sealedBootstrap
	if err := json.Unmarshal(sealed, &env); err != nil {
		return nil, fmt.Errorf("invalid encrypted bootstrap format: %w", err)
	}
	if env.Version != 1 || env.Salt == "" || env.Ciphertext == "" {
		return nil, errors.New("unsupported encrypted bootstrap envelope")
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != 16 {
		return nil, errors.New("invalid encrypted bootstrap salt")
	}
	key := argon2.IDKey([]byte(passphrase), salt, 1, 64*1024, 1, secretbox.KeySize)
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	plain, err := box.Open(env.Ciphertext, bootstrapSealLabel)
	if err != nil {
		return nil, errors.New("wrong backup passphrase or corrupted cendoryx.conf.enc")
	}
	return plain, nil
}

// Store is the persistence subset Runner needs.
type Store interface {
	InsertBackupRun(ctx context.Context, run store.BackupRun) (store.BackupRun, error)
	FinishBackupRun(ctx context.Context, id, status, fileName string, sizeBytes int64, sha256, errMsg string, finishedAt time.Time) error
	ListBackupRuns(ctx context.Context, limit int) ([]store.BackupRun, error)
	RaiseBackupFailedAlert(ctx context.Context, summary string, now time.Time) error
}

// Runner creates installation backups (DB dump + data dir + bootstrap) and runs the daily scheduler.
type Runner struct {
	DatabaseURL   string
	PgDumpPath    string
	DataDir       string
	APKDir        string // archived separately when it lies outside DataDir (Docker volume)
	MapDir        string // never archived: reinstalled from the package media
	BootstrapPath string
	BootstrapEnv  []byte // EnvBootstrap output, used when there is no bootstrap file (Docker)
	DefaultDir    string
	DumpFunc      func(ctx context.Context, outFile string) error
	Store         Store
	Settings      *settings.Service
	Now           func() time.Time

	// Test overrides when Settings is nil.
	DirOverride            string
	PassphraseOverride     string
	RetentionCountOverride int

	mu      sync.Mutex
	running bool
}

// Running reports whether a backup is currently executing.
func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// RestoreInfo tells the dashboard which restore instructions fit this installation and
// what a backup taken now carries. Map packages are never included.
type RestoreInfo struct {
	InstallKind       string `json:"install_kind"` // docker, linux or windows
	BootstrapIncluded bool   `json:"bootstrap_included"`
	MapsIncluded      bool   `json:"maps_included"`
}

// RestoreInfo reports the current install kind and backup contents.
func (r *Runner) RestoreInfo() RestoreInfo {
	kind := runtime.GOOS
	if _, err := os.Stat("/.dockerenv"); err == nil {
		kind = "docker"
	}
	passphrase := r.PassphraseOverride
	if passphrase == "" && r.Settings != nil {
		passphrase = r.Settings.Current().BackupPassphrase
	}
	return RestoreInfo{InstallKind: kind, BootstrapIncluded: r.BootstrapPath != "" || (len(r.BootstrapEnv) > 0 && passphrase != "")}
}

// envBootstrapKeys are the deploy/.env values compose hands to the api container that a
// restore on a new server must carry over. Image refs, ports and database passwords stay
// those of the new server. restore.sh holds the same list (a test compares them).
var envBootstrapKeys = []string{
	"CENDORYX_MASTER_KEY", "CENDORYX_ALLOWED_ORIGINS", "CENDORYX_TRUSTED_PROXIES", "CENDORYX_TRUST_PROXY",
	"CENDORYX_COOKIE_SECURE", "CENDORYX_SESSION_HOURS", "CENDORYX_AGENT_PUBLIC_URL", "CENDORYX_AGENT_SPKI_PINS",
	"CENDORYX_AGENT_APK_URL", "CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM", "CENDORYX_AGENT_REQUIRE_MTLS",
	"CENDORYX_ATTESTATION_ROOTS", "CENDORYX_LICENSE_PUBLIC_KEY", "CENDORYX_LICENSE_REJECT_V1",
	"CENDORYX_LICENSE_STRICT_UNLICENSED", "CENDORYX_MAP_PUBLIC_KEY", "CENDORYX_ALERT_EMAIL_TO", "CENDORYX_SMTP_ADDR",
	"CENDORYX_SMTP_FROM", "CENDORYX_SMTP_USER", "CENDORYX_SMTP_PASS", "CENDORYX_ALERT_TELEGRAM_CHAT_ID",
	"CENDORYX_TELEGRAM_BOT_TOKEN",
}

// EnvBootstrap renders the bootstrap of an installation configured by environment only.
// Values are wrapped in one pair of quotes, which ReadBootstrapFile and restore.sh strip.
// It returns nil without a master key. The result holds secrets: it is only ever written
// into a backup sealed with the passphrase.
func EnvBootstrap(getenv func(string) string) []byte {
	if getenv("CENDORYX_MASTER_KEY") == "" {
		return nil
	}
	var b strings.Builder
	for _, k := range envBootstrapKeys {
		if v := getenv(k); v != "" && !strings.ContainsAny(v, "\r\n") {
			b.WriteString(k + `="` + v + "\"\n")
		}
	}
	return []byte(b.String())
}

// DefaultDestination returns the default backup directory when backup.dir is empty.
func (r *Runner) DefaultDestination() string {
	return r.DefaultDir
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// StartScheduler polls every 30 seconds and triggers a scheduled backup once per calendar day
// when backup.enabled is true and local HH:MM matches backup.time.
func (r *Runner) StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tickSchedule(ctx, &lastDay)
		}
	}
}

func (r *Runner) tickSchedule(ctx context.Context, lastDay *string) {
	if r.Settings == nil {
		return
	}
	snap := r.Settings.Current()
	if !snap.BackupEnabled {
		return
	}
	localNow := r.now().Local()
	day := localNow.Format("2006-01-02")
	if localNow.Format("15:04") == snap.BackupTime && day != *lastDay {
		*lastDay = day
		if _, err := r.RunNow(ctx, "scheduled", "scheduler"); err != nil {
			slog.Warn("scheduled backup failed", "error", err)
		}
	}
}

// RunNow executes one backup immediately and persists its result in backup_run.
func (r *Runner) RunNow(ctx context.Context, trigger, triggeredBy string) (store.BackupRun, error) {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return store.BackupRun{}, ErrAlreadyRunning
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	snap := settings.Defaults()
	if r.Settings != nil {
		snap = r.Settings.Current()
	}
	if r.DirOverride != "" {
		snap.BackupDir = r.DirOverride
	}
	if r.PassphraseOverride != "" {
		snap.BackupPassphrase = r.PassphraseOverride
	}
	if r.RetentionCountOverride > 0 {
		snap.BackupRetentionCount = r.RetentionCountOverride
	}
	dest := strings.TrimSpace(snap.BackupDir)
	if dest == "" {
		dest = strings.TrimSpace(r.DefaultDir)
	}
	if dest == "" {
		return store.BackupRun{}, errors.New("no backup destination directory configured")
	}

	startedAt := r.now().UTC()
	var run store.BackupRun
	if r.Store != nil {
		var err error
		run, err = r.Store.InsertBackupRun(ctx, store.BackupRun{
			Trigger:     trigger,
			Status:      "running",
			StartedAt:   startedAt,
			Destination: dest,
			TriggeredBy: triggeredBy,
		})
		if err != nil {
			return store.BackupRun{}, err
		}
	} else {
		run = store.BackupRun{Trigger: trigger, Status: "running", StartedAt: startedAt, Destination: dest, TriggeredBy: triggeredBy}
	}

	failRun := func(err error) (store.BackupRun, error) {
		msg := sanitizeError(err.Error(), r.DatabaseURL, snap.BackupPassphrase)
		fin := r.now().UTC()
		run.Status = "failed"
		run.FinishedAt = &fin
		run.ErrorMessage = msg
		if r.Store != nil {
			bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = r.Store.FinishBackupRun(bg, run.ID, "failed", "", 0, "", msg, fin)
			_ = r.Store.RaiseBackupFailedAlert(bg, fmt.Sprintf("Backup failed (%s): %s", trigger, msg), fin)
		}
		return run, errors.New(msg)
	}

	if err := os.MkdirAll(dest, 0o750); err != nil {
		return failRun(fmt.Errorf("prepare backup directory %s: %w", dest, err))
	}

	// Staged next to the archive: the OS temp dir is a small tmpfs in Docker.
	stage, err := os.MkdirTemp(dest, ".cdx-bk-stage-*")
	if err != nil {
		return failRun(fmt.Errorf("create staging directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(stage) }()

	dumpPath := filepath.Join(stage, "db.dump")
	if r.DumpFunc != nil {
		if err := r.DumpFunc(ctx, dumpPath); err != nil {
			return failRun(err)
		}
	} else if err := r.runPgDump(ctx, dumpPath); err != nil {
		return failRun(err)
	}

	useZip := runtime.GOOS == "windows"
	suffix := ".tar.gz"
	if useZip {
		suffix = ".zip"
	}
	dataArchivePath := filepath.Join(stage, "data"+suffix)
	if err := packDataDir(r.DataDir, dataArchivePath, useZip, r.MapDir, dest); err != nil {
		return failRun(fmt.Errorf("archive data directory: %w", err))
	}
	apkArchivePath := ""
	if r.APKDir != "" && !within(r.DataDir, r.APKDir) {
		apkArchivePath = filepath.Join(stage, "apk"+suffix)
		if err := packDataDir(r.APKDir, apkArchivePath, useZip, r.MapDir, dest); err != nil {
			return failRun(fmt.Errorf("archive APK directory: %w", err))
		}
	}

	var confBytes []byte
	if r.BootstrapPath != "" {
		confBytes, err = os.ReadFile(r.BootstrapPath)
		if err != nil {
			return failRun(fmt.Errorf("read bootstrap file: %w", err))
		}
	} else if len(r.BootstrapEnv) > 0 && snap.BackupPassphrase != "" {
		confBytes = r.BootstrapEnv
	} else {
		confBytes = []byte("# Cendoryx bootstrap placeholder: MASTER_KEY is NOT in this backup.\n# Set a backup passphrase to include it, or keep the original .env.\n")
	}

	confEntryName := "cendoryx.conf"
	if snap.BackupPassphrase != "" {
		confBytes, err = SealBootstrap(confBytes, snap.BackupPassphrase)
		if err != nil {
			return failRun(fmt.Errorf("encrypt bootstrap file: %w", err))
		}
		confEntryName = "cendoryx.conf.enc"
	}
	confStagePath := filepath.Join(stage, confEntryName)
	if err := os.WriteFile(confStagePath, confBytes, 0o600); err != nil {
		return failRun(fmt.Errorf("stage bootstrap file: %w", err))
	}

	ts := startedAt.UTC().Format("20060102T150405Z")
	fileName := fmt.Sprintf("cendoryx-%s-%s%s", trigger, ts, suffix)
	finalPath := filepath.Join(dest, fileName)
	tmpFile, err := os.CreateTemp(dest, ".cendoryx-bk-*")
	if err != nil {
		return failRun(fmt.Errorf("create backup archive in %s: %w", dest, err))
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	entries := []string{dumpPath, confStagePath, dataArchivePath}
	if apkArchivePath != "" {
		entries = append(entries, apkArchivePath)
	}
	if useZip {
		err = writeZipFiles(tmpPath, entries)
	} else {
		err = writeTarGzFiles(tmpPath, entries)
	}
	if err != nil {
		return failRun(fmt.Errorf("write backup archive: %w", err))
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o600)
	}
	if err := moveFile(tmpPath, finalPath); err != nil {
		return failRun(fmt.Errorf("finalize backup archive: %w", err))
	}
	cleanupTmp = false

	sumHex, sizeBytes, err := fileSHA256AndSize(finalPath)
	if err != nil {
		return failRun(fmt.Errorf("hash backup archive: %w", err))
	}
	pruneOldBackups(dest, snap.BackupRetentionCount)

	fin := r.now().UTC()
	run.Status = "succeeded"
	run.FinishedAt = &fin
	run.FileName = fileName
	run.SizeBytes = sizeBytes
	run.SHA256 = sumHex
	if r.Store != nil {
		if err := r.Store.FinishBackupRun(ctx, run.ID, "succeeded", fileName, sizeBytes, sumHex, "", fin); err != nil {
			return run, err
		}
	}
	return run, nil
}

func (r *Runner) runPgDump(ctx context.Context, outFile string) error {
	if strings.TrimSpace(r.DatabaseURL) == "" {
		return errors.New("database URL is empty for pg_dump")
	}
	bin, err := r.findPgDump()
	if err != nil {
		return err
	}
	cmd, cleanup, err := pgdump.Prepare(ctx, bin, r.DatabaseURL, outFile)
	if err != nil {
		return fmt.Errorf("prepare pg_dump: %w", err)
	}
	defer cleanup()
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("pg_dump failed: %s", detail)
	}
	return nil
}

func (r *Runner) findPgDump() (string, error) {
	if r.PgDumpPath != "" {
		if _, err := os.Stat(r.PgDumpPath); err == nil {
			return r.PgDumpPath, nil
		}
		return "", fmt.Errorf("pg_dump not found at %s", r.PgDumpPath)
	}
	if p, err := exec.LookPath("pg_dump"); err == nil {
		return p, nil
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		name := "pg_dump"
		if runtime.GOOS == "windows" {
			name = "pg_dump.exe"
		}
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "pgsql", "bin", name))
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, `C:\Program Files\PostgreSQL\16\bin\pg_dump.exe`)
	} else {
		candidates = append(candidates, "/usr/bin/pg_dump")
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", errors.New("pg_dump executable not found (set CENDORYX_PG_DUMP)")
}

// within reports whether p is root or lies below it.
func within(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// packDataDir archives dataDir without regenerable data (backups, map packages and their
// snapshots, the updater's downloads and pre-update dumps) and without the skip directories that lie below it.
func packDataDir(dataDir, destPath string, useZip bool, skip ...string) error {
	var files []string
	if strings.TrimSpace(dataDir) != "" {
		if _, err := os.Stat(dataDir); err == nil {
			err = filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				rel, err := filepath.Rel(dataDir, path)
				if err != nil || rel == "." {
					return err
				}
				slash := filepath.ToSlash(rel)
				excluded := slices.Contains([]string{"backups", "_backups", "maps-cache", "updater-backups", "updater-cache", "updater-logs", "update-staging", "setup-code.txt"}, slash) ||
					(d.IsDir() && (strings.HasPrefix(d.Name(), ".cdx-bk-") || slices.ContainsFunc(skip, func(s string) bool { return s != "" && filepath.Clean(s) == path })))
				if excluded {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					return nil
				}
				if d.Type().IsRegular() {
					files = append(files, slash)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	sort.Strings(files)
	if useZip {
		f, err := os.Create(destPath)
		if err != nil {
			return err
		}
		zw := zip.NewWriter(f)
		for _, rel := range files {
			if err := addFileToZip(zw, filepath.Join(dataDir, filepath.FromSlash(rel)), rel); err != nil {
				_ = zw.Close()
				_ = f.Close()
				return err
			}
		}
		if err := zw.Close(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, rel := range files {
		if err := addFileToTar(tw, filepath.Join(dataDir, filepath.FromSlash(rel)), rel); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeZipFiles(destPath string, files []string) error {
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for _, p := range files {
		if err := addFileToZip(zw, p, filepath.Base(p)); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeTarGzFiles(destPath string, files []string) error {
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, p := range files {
		if err := addFileToTar(tw, p, filepath.Base(p)); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func addFileToZip(zw *zip.Writer, srcPath, entryName string) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = entryName
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func addFileToTar(tw *tar.Writer, srcPath, entryName string) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	hdr, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	hdr.Name = entryName
	// Host tar looks owner names up, which hangs on Git Bash for unknown ones.
	hdr.Uname, hdr.Gname = "", ""
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(tw, f)
	return err
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func fileSHA256AndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// MinKeptArchives newest archives are never removed, whatever the retention count says.
const MinKeptArchives = 3

// ErrNotDeletable means a requested name is not one of the old backups that may be removed.
var ErrNotDeletable = errors.New("backup is not one that may be removed")

var archiveName = regexp.MustCompile(`^cendoryx-[A-Za-z0-9._-]+\.(zip|tar\.gz)$`)

// Archive is one backup file in a backup folder.
type Archive struct {
	Name  string    `json:"name"`
	Bytes int64     `json:"bytes"`
	At    time.Time `json:"at"`
}

// DeleteResult reports one removal.
type DeleteResult struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

// Archives lists the regular files in dir whose names match, newest first. Links and folders
// are not backups. A missing folder holds none.
func Archives(dir string, match *regexp.Regexp) ([]Archive, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Archive
	for _, e := range entries {
		if !e.Type().IsRegular() || !match.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, Archive{Name: e.Name(), Bytes: info.Size(), At: info.ModTime().UTC()})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].At.Equal(list[j].At) {
			return list[i].At.After(list[j].At)
		}
		return list[i].Name > list[j].Name
	})
	return list, nil
}

// SplitArchives keeps the newest keep entries of a newest-first list (never fewer than
// MinKeptArchives) and every protected one; the rest may be removed. Neither result is nil.
func SplitArchives(list []Archive, keep int, protected func(Archive) bool) (deletable, kept []Archive) {
	deletable, kept = []Archive{}, []Archive{}
	for i, a := range list {
		if i < max(keep, MinKeptArchives) || protected(a) {
			kept = append(kept, a)
		} else {
			deletable = append(deletable, a)
		}
	}
	return deletable, kept
}

// splitServerArchives also keeps the newest archive taken before an upgrade.
func splitServerArchives(dir string, keep int) (deletable, kept []Archive, err error) {
	list, err := Archives(dir, archiveName)
	if err != nil {
		return nil, nil, err
	}
	preUpgrade := ""
	if i := slices.IndexFunc(list, func(a Archive) bool { return strings.Contains(a.Name, "pre-upgrade-") }); i >= 0 {
		preUpgrade = list[i].Name
	}
	deletable, kept = SplitArchives(list, keep, func(a Archive) bool { return a.Name == preUpgrade })
	return deletable, kept, nil
}

// OldBackups splits the archives of a backup folder into those an admin may remove and the rest.
func OldBackups(dir string) (deletable, kept []Archive, err error) {
	return splitServerArchives(dir, MinKeptArchives)
}

// DeleteOldBackups removes the named archives, or nothing if any of them is not in OldBackups.
func DeleteOldBackups(dir string, names []string) ([]DeleteResult, error) {
	deletable, _, err := OldBackups(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return RemoveArchives(root, names, deletable)
}

// RemoveArchives removes names from the folder root, only if all of them are in deletable.
// A name is compared whole, so a path never matches.
func RemoveArchives(root *os.Root, names []string, deletable []Archive) ([]DeleteResult, error) {
	for _, n := range names {
		if !slices.ContainsFunc(deletable, func(a Archive) bool { return a.Name == n }) {
			return nil, ErrNotDeletable
		}
	}
	results := make([]DeleteResult, 0, len(names))
	for _, n := range names {
		err := root.Remove(n)
		if err != nil {
			slog.Warn("remove old backup failed", "file", n, "error", err)
		}
		results = append(results, DeleteResult{Name: n, Deleted: err == nil})
	}
	return results, nil
}

func pruneOldBackups(dir string, keep int) {
	if keep < 1 {
		return
	}
	deletable, _, err := splitServerArchives(dir, keep)
	if err != nil {
		slog.Warn("prune old backups failed", "error", err)
		return
	}
	for _, old := range deletable {
		if err := os.Remove(filepath.Join(dir, old.Name)); err != nil {
			slog.Warn("prune old backup failed", "file", old.Name, "error", err)
		}
	}
}

func sanitizeError(msg, dbURL, passphrase string) string {
	if dbURL != "" {
		if u, err := url.Parse(dbURL); err == nil && u.User != nil {
			if pw, ok := u.User.Password(); ok && pw != "" {
				msg = strings.ReplaceAll(msg, pw, "***")
			}
		}
		msg = strings.ReplaceAll(msg, dbURL, "<database>")
	}
	if passphrase != "" {
		msg = strings.ReplaceAll(msg, passphrase, "***")
	}
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) > 500 {
		msg = string(runes[:500]) + "..."
	}
	return msg
}

func existingAncestor(path string) string {
	p := filepath.Clean(path)
	for {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		p = parent
	}
}
