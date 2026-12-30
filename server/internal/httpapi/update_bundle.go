package httpapi

// An update file for a server without internet (contract 0.6.0 1.4). It is verified in this
// process and only kept: the updater is not asked anything, because a "check only" option on
// its apply route would be ignored by a 0.5.0 updater, which would then install.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// maxStagedBundle is the upload limit, the same as the updater's.
const maxStagedBundle = 1 << 30

// stagedBundle describes the one verified file that waits for approval.
type stagedBundle struct {
	Version   string           `json:"version"`
	SHA256    string           `json:"sha256"`
	SizeBytes int64            `json:"size_bytes"`
	Zip       bool             `json:"zip"`
	Manifest  release.Manifest `json:"manifest"`
}

// filename tells the updater which archive format it gets.
func (s stagedBundle) filename() string {
	if s.Zip {
		return "cendoryx-update.zip"
	}
	return "cendoryx-update.tar.gz"
}

var stagedMu sync.Mutex

func stagedDir(opts Options) string {
	if opts.DataDir == "" {
		return ""
	}
	return filepath.Join(opts.DataDir, "updater-cache")
}

func stagedPath(opts Options) string { return filepath.Join(stagedDir(opts), "staged-bundle") }

func readStaged(opts Options) (stagedBundle, bool) {
	var s stagedBundle
	if stagedDir(opts) == "" {
		return s, false
	}
	stagedMu.Lock()
	defer stagedMu.Unlock()
	raw, err := os.ReadFile(stagedPath(opts) + ".json")
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return stagedBundle{}, false
	}
	if st, err := os.Stat(stagedPath(opts)); err != nil || st.Size() != s.SizeBytes {
		return stagedBundle{}, false
	}
	return s, true
}

func dropStaged(opts Options) {
	if stagedDir(opts) == "" {
		return
	}
	stagedMu.Lock()
	defer stagedMu.Unlock()
	for _, p := range []string{stagedPath(opts) + ".json", stagedPath(opts)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("remove staged update file", "error", err)
		}
	}
}

// fileInUse: an approved file is being handed to the updater right now.
func fileInUse(r *http.Request, opts Options) bool {
	if opts.UpdateStore == nil {
		return false
	}
	a, err := opts.UpdateStore.LatestUpdateApproval(r.Context())
	return err == nil && a != nil && a.Source == "file" && a.Status == "starting"
}

func handleStageUpdateBundle(w http.ResponseWriter, r *http.Request, opts Options, _ store.Session) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))

	refuse := func(code int, status, reason string) {
		writeJSON(w, code, statusResponse{Status: status, Reason: reason})
	}
	dir := stagedDir(opts)
	if dir == "" {
		refuse(http.StatusServiceUnavailable, "unavailable", "this server has no data folder for update files")
		return
	}
	if fileInUse(r, opts) {
		writeApprovalConflict(w, "update_running", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxStagedBundle+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_request", "multipart bundle upload required")
		return
	}
	part, err := mr.NextPart()
	for err == nil && part.FormName() != "bundle" {
		part, err = mr.NextPart()
	}
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_request", "bundle file field is required")
		return
	}
	name := strings.ToLower(part.FileName())
	isZip := strings.HasSuffix(name, ".zip")
	if !isZip && !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tgz") {
		refuse(http.StatusUnprocessableEntity, "bundle_damaged", "the file must be .zip or .tar.gz")
		return
	}

	storageFailed := func(err error) {
		slog.Warn("stage update file", "error", err)
		refuse(http.StatusInternalServerError, "storage_error", "cannot store the update file")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		storageFailed(err)
		return
	}
	work, err := os.MkdirTemp(dir, "staging-*")
	if err != nil {
		storageFailed(err)
		return
	}
	defer os.RemoveAll(work)
	upload := filepath.Join(work, "upload")
	f, err := os.OpenFile(upload, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		storageFailed(err)
		return
	}
	defer f.Close()
	sum := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, sum), part)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || size > maxStagedBundle {
		refuse(http.StatusRequestEntityTooLarge, "bundle_too_large", "the file is larger than 1 GiB")
		return
	}
	if err != nil {
		storageFailed(err)
		return
	}

	archive := "bundle.tar.gz"
	if isZip {
		archive = "bundle.zip"
	}
	m, err := release.VerifyAndExtractBundle(f, size, archive, filepath.Join(work, "files"), opts.ReleaseKeys)
	switch {
	case errors.Is(err, release.ErrNoReleaseKey), errors.Is(err, release.ErrUnknownKey), errors.Is(err, release.ErrInvalidSignature):
		refuse(http.StatusUnprocessableEntity, "bundle_untrusted", "the file is not signed by a trusted release key")
		return
	case err != nil:
		slog.Warn("verify update file", "error", err)
		refuse(http.StatusUnprocessableEntity, "bundle_damaged", "the file is damaged or incomplete")
		return
	}
	if m.Product != release.ProductCendoryx {
		refuse(http.StatusUnprocessableEntity, "bundle_wrong_product", "the file is for another product")
		return
	}
	installers, _ := platformArtifacts(m.Artifacts)
	present := false
	for _, a := range installers {
		if _, err := os.Stat(filepath.Join(work, "files", a.Filename)); err == nil {
			present = true
		}
	}
	if !present {
		refuse(http.StatusUnprocessableEntity, "bundle_wrong_platform", "the file has nothing to install on this server")
		return
	}
	cur := effectiveBuildInfo(opts).Version
	if c, ok := release.CompareSemver(m.Version, cur); ok && c <= 0 {
		refuse(http.StatusUnprocessableEntity, "bundle_not_newer", "the file is not newer than the installed version")
		return
	}
	if c, ok := release.CompareSemver(cur, m.MinFromVersion); ok && c < 0 {
		refuse(http.StatusUnprocessableEntity, "bundle_needs_newer_server", "install version "+m.MinFromVersion+" first")
		return
	}

	meta := stagedBundle{Version: m.Version, SHA256: hex.EncodeToString(sum.Sum(nil)), SizeBytes: size, Zip: isZip, Manifest: m}
	raw, err := json.Marshal(meta)
	if err == nil {
		err = f.Close() // Windows cannot rename an open file
	}
	if err == nil {
		stagedMu.Lock()
		if err = os.Rename(upload, stagedPath(opts)); err == nil {
			err = os.WriteFile(stagedPath(opts)+".json", raw, 0o600)
		}
		stagedMu.Unlock()
	}
	if err != nil {
		storageFailed(err)
		return
	}
	notes := releaseNotes(m.Notes)
	writeJSON(w, http.StatusOK, map[string]any{
		"version": meta.Version, "sha256": meta.SHA256, "security": notes.Security, "notes": notes,
		"has_android": m.Android != nil,
	})
}

func handleDropUpdateBundle(w http.ResponseWriter, r *http.Request, opts Options, _ store.Session) {
	if fileInUse(r, opts) {
		writeApprovalConflict(w, "update_running", nil)
		return
	}
	dropStaged(opts)
	w.WriteHeader(http.StatusNoContent)
}
