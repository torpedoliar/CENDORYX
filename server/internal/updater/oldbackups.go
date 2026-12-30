package updater

import (
	"errors"
	"log/slog"
	"os"
	"regexp"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
)

var dumpName = regexp.MustCompile(`^pre-update-\d{8}T\d{6}Z\.dump$`)

// neededDumps names the dumps someone may still have to restore from: of a run that is still
// going, and of runs that changed something and did not succeed, until a later update does.
func (e *Engine) neededDumps() map[string]bool {
	needed := map[string]bool{}
	if j, ok := e.readJournal(); ok {
		needed[j.Dump] = true
	}
	superseded := false
	for _, h := range e.History() { // newest first
		if h.Status == "succeeded" {
			superseded = superseded || h.Trigger != "rollback"
			continue
		}
		notStarted := h.Status == "failed" && h.Recovered && (h.Step == stepVerify || h.Step == stepBackup)
		if h.Status == "running" || !superseded && !notStarted {
			needed[h.BackupFile] = true
			// A run that died may not have recorded the name yet.
			needed["pre-update-"+h.StartedAt.UTC().Format("20060102T150405Z")+".dump"] = true
		}
	}
	return needed
}

// openBackups opens updater-backups, or returns nil when there is none. The service owns the
// folder above it, so the root is proven to be the updater's own folder and every removal stays
// inside it even if the name is swapped afterwards.
func (e *Engine) openBackups() (*os.Root, error) {
	dir := e.backupDir()
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !ownedByUpdater(dir) {
		return nil, errors.New("updater-backups is not the updater's own folder")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, errors.New("updater-backups changed while it was opened")
	}
	return root, nil
}

// OldDumps splits the pre-update dumps into those that may be removed and the rest.
func (e *Engine) OldDumps() (deletable, kept []backup.Archive, err error) {
	root, err := e.openBackups()
	if err != nil {
		return nil, nil, err
	}
	var list []backup.Archive
	if root != nil {
		_ = root.Close()
		if list, err = backup.Archives(e.backupDir(), dumpName); err != nil {
			return nil, nil, err
		}
	}
	needed := e.neededDumps()
	deletable, kept = backup.SplitArchives(list, backup.MinKeptArchives, func(a backup.Archive) bool { return needed[a.Name] })
	return deletable, kept, nil
}

// DeleteOldDumps removes the named dumps, or nothing if any of them is not in OldDumps.
func (e *Engine) DeleteOldDumps(names []string) ([]backup.DeleteResult, error) {
	deletable, _, err := e.OldDumps()
	if err != nil {
		return nil, err
	}
	root, err := e.openBackups()
	if err != nil {
		return nil, err
	}
	if root == nil {
		return backup.RemoveArchives(nil, names, nil)
	}
	defer root.Close()
	return backup.RemoveArchives(root, names, deletable)
}

// PruneOldDumps removes every dump nobody needs any more.
func (e *Engine) PruneOldDumps() {
	if e.cfg.DataDir == "" {
		return
	}
	deletable, _, err := e.OldDumps()
	if err == nil && len(deletable) > 0 {
		names := make([]string, len(deletable))
		for i, a := range deletable {
			names[i] = a.Name
		}
		_, err = e.DeleteOldDumps(names)
	}
	if err != nil {
		slog.Warn("remove old update backups", "error", err)
	}
}

// pruneWhenIdle cleans up once the run that was just accepted is over.
// shortcut: polls, and a Windows run is judged after it; hook the run's end if that matters.
func (e *Engine) pruneWhenIdle() {
	for e.Busy() {
		time.Sleep(time.Second)
	}
	e.PruneOldDumps()
}
