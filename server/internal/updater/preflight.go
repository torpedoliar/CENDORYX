package updater

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// maxBundleBytes is the upload limit of /v1/apply.
const maxBundleBytes = 1 << 30

// tempReserve is the spare a volume holding only the temp folder needs; MinDiskBytes is there to
// keep the database and the server writing, which nothing does on that volume.
const tempReserve = 256 << 20

// DiskReport says whether an update of a given size fits. FreeBytes and NeedBytes describe the
// worst volume and Folder names it by a code (data|program|temp); no path leaves the updater.
type DiskReport struct {
	OK          bool   `json:"ok"`
	FreeBytes   uint64 `json:"free_bytes"`
	NeedBytes   uint64 `json:"need_bytes"`
	DBSizeBytes uint64 `json:"db_size_bytes"`
	Folder      string `json:"folder,omitempty"`
}

type folderNeed struct {
	folder string
	path   string
	bytes  uint64
}

// Test hooks.
var (
	dbSizeFn   = queryDBSize
	volumeFn   = volumeID
	freeDiskFn = freeDiskBytes
)

func queryDBSize(ctx context.Context, dbURL string) (uint64, error) {
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	var n int64
	err = pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&n)
	return uint64(n), err
}

// folderNeeds is the space one update of b bytes writes, folder by folder: d is the database, f
// the data dir as the Windows pre-upgrade zip takes it, held what the upload already occupies
// in the temp folder. A volume shared by several is named after the first of them.
//
// The temp folder peaks at 4b: the server's download, the upload twice and the bundle unpacked
// for verification. Then the upload goes and the package is unpacked, to about its own size.
// shortcut: assumes a package that is mostly compressed already (.deb); measured 3b for a 214 MB
// file. Raise it if a release unpacks to much more than its size.
func (e *Engine) folderNeeds(b, d, f, held uint64) []folderNeed {
	temp := 4*b - min(held, 4*b)
	data := b + 2*d
	windows := e.effectiveOS() == "windows"
	if windows {
		temp = max(temp, b+d+f) // setup.ps1 stages the zip after the upload is gone
		data += f
	}
	needs := []folderNeed{{folderData, e.cfg.DataDir, data}, {folderProgram, e.cfg.BinDir, b}}
	if windows {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		needs = append(needs, folderNeed{folderProgram, filepath.Join(root, "Installer"), 2 * b})
	}
	return append(needs, folderNeed{folderTemp, os.TempDir(), temp})
}

// existingFolder is the closest folder above path (or path itself) that exists.
func existingFolder(path string) string {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
	}
}

// CheckDisk sums what each volume has to take, adds the reserve once per volume and reports the
// volume with the least to spare. It only reads.
func (e *Engine) CheckDisk(ctx context.Context, bundleBytes, held uint64) (DiskReport, error) {
	var rep DiskReport
	var f uint64
	if e.hasDB() {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		d, err := dbSizeFn(ctx, e.cfg.DatabaseURL)
		if err != nil {
			return rep, fmt.Errorf("database size: %w", err)
		}
		rep.DBSizeBytes = d
	}
	if e.effectiveOS() == "windows" {
		f = preUpgradeDataBytes(e.cfg.DataDir)
	}
	type volume struct {
		folder     string
		need, free uint64
	}
	volumes := map[string]*volume{}
	for _, n := range e.folderNeeds(bundleBytes, rep.DBSizeBytes, f, held) {
		if n.path == "" {
			continue // docker mode has no program folder
		}
		dir := existingFolder(n.path)
		id, err := volumeFn(dir)
		if err != nil {
			return rep, fmt.Errorf("volume: %w", err)
		}
		v := volumes[id]
		if v == nil {
			free, err := freeDiskFn(dir)
			if err != nil {
				return rep, fmt.Errorf("free space: %w", err)
			}
			reserve := e.cfg.MinDiskBytes
			if n.folder == folderTemp { // listed last, so no other folder is on this volume
				reserve = min(reserve, tempReserve)
			}
			v = &volume{folder: n.folder, need: reserve, free: free}
			volumes[id] = v
		}
		v.need += n.bytes
	}
	if len(volumes) == 0 {
		return rep, errors.New("no folder to check")
	}
	first := true
	for _, v := range volumes {
		if first || int64(v.free)-int64(v.need) < int64(rep.FreeBytes)-int64(rep.NeedBytes) {
			rep.FreeBytes, rep.NeedBytes, rep.Folder, first = v.free, v.need, v.folder, false
		}
	}
	rep.OK = rep.FreeBytes >= rep.NeedBytes
	return rep, nil
}

// preUpgradeDataBytes sizes what CompressDataDir in deploy/windows/setup.ps1 puts in its zip.
// A file that cannot be read is left out: this is an estimate.
func preUpgradeDataBytes(dataDir string) uint64 {
	if dataDir == "" {
		return 0
	}
	var total uint64
	_ = filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if filepath.Dir(path) == filepath.Clean(dataDir) && slices.ContainsFunc(
			[]string{"backups", "maps-cache", "updater-cache", "updater-logs", "update-staging"},
			func(s string) bool { return strings.EqualFold(s, d.Name()) }) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info, err := d.Info(); err == nil && d.Type().IsRegular() {
			total += uint64(info.Size())
		}
		return nil
	})
	return total
}

// refuseForDisk is the updater's own enforcement, before anything is unpacked. It records and
// returns a run that did not start when the update does not fit. A check that cannot be made
// lets the apply go on to its own checks.
func (e *Engine) refuseForDisk(ctx context.Context, size int64, trigger, currentVersion string) (RunRecord, error) {
	if e.Busy() {
		return RunRecord{}, nil // the apply answers that itself
	}
	// The upload is in the temp folder twice by now: the multipart spool and our copy.
	rep, err := e.CheckDisk(ctx, uint64(size), 2*uint64(size))
	if err != nil {
		slog.Warn("disk check", "error", err)
		return RunRecord{}, nil
	}
	if rep.OK {
		return RunRecord{}, nil
	}
	now := time.Now().UTC()
	rec := RunRecord{
		ID: newRunID(), Product: e.cfg.Product, FromVersion: currentVersion, Trigger: trigger,
		Status: "failed", StartedAt: now, FinishedAt: &now, Step: stepVerify, StepAt: &now,
		Detail: &RunDetail{DiskFreeBytes: rep.FreeBytes, DiskNeedBytes: rep.NeedBytes, DiskFolder: rep.Folder},
	}
	cause := fmt.Errorf("insufficient disk space: %d bytes free, need %d", rep.FreeBytes, rep.NeedBytes)
	e.notStarted(&rec, cause, reasonDiskLow, false)
	rec.ErrorMessage = cause.Error()
	e.recordRun(rec)
	return rec, cause
}
