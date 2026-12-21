// Package mappack loads and verifies the local Indonesia basemap package that ships
// outside the server binary and the Windows MSI (revisi pilot item 257, plan Task 3).
//
// A package is a directory holding a signed manifest.json plus the PMTiles archive, the
// MapLibre style and the glyph files it lists. The loader is the only reader:
//
//   - every path goes through one os.Root, so no name (manifest-supplied included) can
//     leave the package directory, and only regular files are accepted;
//   - the manifest signature is verified with the release keyring, never the license
//     authority keys;
//   - every asset the manifest names is hashed, glyphs included; the style is hashed and
//     URL-validated from the same bytes;
//   - results are cached per package stamp under the mutex that also computes the stamp,
//     so a Range serve never re-hashes the national archive;
//   - the archive is copied once, while hashing it, into a private snapshot file the
//     store owns; readers are served from that snapshot, so they can only ever see the
//     bytes that were verified, whatever happens to the package directory afterwards.
//
// Snapshot lifetime: each verified archive is reference-counted. The store holds one
// reference to the current snapshot; every Reader holds one more. Replacing the package
// (a new stamp) or calling Close drops the store's reference, but a snapshot file is
// deleted only when its last reader closes. Reader MUST be closed by its caller.
//
// Operational notes:
//   - Disk space: one snapshot per verified package version equals the PMTiles archive
//     size (potentially many GB for the national package). While a reader is open,
//     replacing the package briefly needs room for both versions. Size the map volume
//     for at least two archives, or drain readers before replacing.
//   - Directory replacement: os.Root pins the directory that was opened. Replacing the
//     package by swapping the directory (rename) leaves this store reading the old
//     directory until it is recreated; replacing files in place is seen through the
//     stamp. After a directory swap, call Close and build a new Store.
//   - The store only ever deletes snapshot files it created itself (a unique temp
//     name); it never cleans other files from the temp directory.
//
// Publication assumption: a package is installed or replaced as a whole (new files
// written, then the directory swapped or files renamed over), by an administrator or
// installer, while the map directory is writable only by the service account. The stamp
// (size and modification time of the manifest and every asset it names) is re-checked on
// every load, so an in-place change is detected before the next serve and forces a full
// re-verification and a new snapshot. The snapshot is what makes the read race-safe: a
// writer changing the package mid-copy cannot corrupt what is served, because the copy is
// hashed after it is complete and a mismatch simply fails verification.
package mappack

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// Package states reported by Inspect.
const (
	StateReady   = "ready"
	StateMissing = "missing"
	StateInvalid = "invalid"
	// StateVerifying: the archive is still being hashed in the background; ask again.
	StateVerifying = "verifying"
)

// verifyGrace is how long a caller waits for a fresh verification before answering
// "verifying": long enough for a small or broken package, far below any client deadline.
var verifyGrace = 2 * time.Second

// verifyTimeout bounds one whole verification. A package that cannot be copied and hashed
// in this time (hung disk, antivirus stall) becomes "invalid" with a readable reason
// instead of "verifying" forever.
var verifyTimeout = 30 * time.Minute

// retryBackoffs bounds automatic retries of transient verification failures (timeout,
// disk full, cache error, AV file lock, I/O error, panic) without requiring a service restart.
var retryBackoffs = []time.Duration{
	1 * time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

// reverifyCooldown prevents rapid repeated manual re-checks from hammering disk I/O.
var reverifyCooldown = 5 * time.Second

// freeSpaceFn is replaceable in tests.
var freeSpaceFn = freeSpace

// snapshotPrefix names every snapshot file; startup cleanup removes leftovers by it.
const snapshotPrefix = "cendoryx-mapsnapshot-"

var (
	// ErrInvalidPath is returned when a requested name is not a safe relative path.
	ErrInvalidPath = errors.New("mappack: path escapes the package root")
	// ErrNotReady is returned when the package did not pass verification.
	ErrNotReady = errors.New("mappack: package is not ready")

	// Internal error classes. They exist so Inspect can map a failure to a generic public
	// reason without ever exposing a file name, a path or a hash; the wrapped text stays
	// useful in logs.
	errNotInstalled       = errors.New("mappack: package not installed")
	errUnsigned           = errors.New("mappack: manifest signature missing or untrusted")
	errStyleURL           = errors.New("mappack: style references an external location")
	errHashMismatch       = errors.New("mappack: content hash mismatch")
	errNotRegular         = errors.New("mappack: asset is not a regular file")
	errVerifying          = errors.New("mappack: verification in progress")
	errTimeout            = errors.New("mappack: verification timed out")
	errCache              = errors.New("mappack: snapshot folder is not usable")
	errNoSpace            = errors.New("mappack: not enough free disk space for the archive snapshot")
	errPanicked           = errors.New("mappack: verification panicked")
	errSnapshotIncomplete = errors.New("mappack: snapshot file is incomplete")
	errManifestJSON       = errors.New("manifest is not valid JSON")
	errStyleJSON          = errors.New("style is not valid JSON")
)

// Manifest is the signed index of one map package. Every asset is named with its SHA-256,
// so the manifest is the complete list: a file it does not name is never served.
type Manifest struct {
	FormatVersion int    `json:"format_version"`
	ID            string `json:"id"`
	Version       string `json:"version"`
	Attribution   string `json:"attribution"`
	License       string `json:"license"`
	MinZoom       int    `json:"min_zoom"`
	MaxZoom       int    `json:"max_zoom"`
	HasBuildings  bool   `json:"has_buildings"`
	PMTilesFile   string `json:"pmtiles_file"`
	PMTilesSHA256 string `json:"pmtiles_sha256"`
	StyleFile     string `json:"style_file"`
	StyleSHA256   string `json:"style_sha256"`
	GlyphsDir     string `json:"glyphs_dir"`
	// Glyphs maps "<fontstack>/<range>.pbf" to its SHA-256.
	Glyphs    map[string]string `json:"glyphs"`
	Signature string            `json:"signature"`
}

// Status is the safe, UI-facing view of a package.
type Status struct {
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Version      string `json:"version,omitempty"`
	Attribution  string `json:"attribution,omitempty"`
	License      string `json:"license,omitempty"`
	MinZoom      int    `json:"min_zoom,omitempty"`
	MaxZoom      int    `json:"max_zoom,omitempty"`
	HasBuildings bool   `json:"has_buildings,omitempty"`
	// ProgressBytes/TotalBytes describe a running verification (state "verifying").
	ProgressBytes int64 `json:"progress_bytes,omitempty"`
	TotalBytes    int64 `json:"total_bytes,omitempty"`
}

// Store reads one package directory. All fields below the configuration are guarded by
// mu: the stamp, the cache and the pinned archive handle move together.
type Store struct {
	dir  string
	ring license.KeyRing
	// cacheDir holds the archive snapshots; empty means os.TempDir(). A Windows service
	// runs as LocalSystem, whose temp is C:\Windows\Temp on the (small) system disk.
	cacheDir string
	// progress of the running verification, read lock-free by Inspect.
	progDone, progTotal atomic.Int64

	mu     sync.Mutex
	root   *os.Root // pinned package directory
	stamp  string   // stamp of the cached verification
	cached cachedPack
	closed bool
	// verifying is true while runVerify hashes the package; verifyDone closes when it ends.
	verifying  bool
	verifyDone chan struct{}
	// beforeSnapshot is a test hook run at the start of every verification.
	beforeSnapshot func()
	// snapshots holds every verified archive still reachable: the current one (refs 1
	// for the store itself) and any older one a reader has not closed yet. A snapshot's
	// file is removed when its last reference is released.
	snapshots map[*snapshot]struct{}
	current   *snapshot

	nowFn        func() time.Time
	retryCount   int
	retryAt      time.Time
	lastReverify time.Time
}

// snapshot is one verified archive file. refs counts the store's own reference plus
// one per open reader; the file is deleted when the count reaches zero.
type snapshot struct {
	file *os.File
	size int64
	refs int
}

type cachedPack struct {
	status Status
	m      Manifest
	style  []byte
	err    error
}

// NewStore returns a store for dir. ring is the release verification keyring; an empty
// ring means no manifest can ever be trusted.
func NewStore(dir string, ring license.KeyRing) *Store {
	return &Store{dir: filepath.Clean(dir), ring: ring}
}

func (s *Store) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// UseCacheDir puts the archive snapshots under dir and removes snapshot files a previous
// run left behind (here and in the OS temp dir, where older versions wrote them). Call it
// once at startup, before Warm: no snapshot of this process exists yet.
func (s *Store) UseCacheDir(dir string) {
	s.cacheDir = filepath.Clean(dir)
	for _, d := range []string{s.cacheDir, os.TempDir()} {
		old, _ := filepath.Glob(filepath.Join(d, snapshotPrefix+"*"))
		for _, f := range old {
			if os.Remove(f) == nil {
				slog.Info("removed stale map snapshot", "file", filepath.Base(f))
			}
		}
	}
}

// Dir returns the cleaned package root.
func (s *Store) Dir() string { return s.dir }

// ReaderCount reports open readers. It exists so callers (tests, an operational health
// check) can prove every reader was closed; the handler must Close after each response.
func (s *Store) ReaderCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for snap := range s.snapshots {
		refs := snap.refs
		if snap == s.current {
			refs-- // the store's own reference is not a reader
		}
		n += refs
	}
	return n
}

// Close releases the store's own resources: the pinned directory and its reference to
// the current snapshot. Snapshots still held by open readers stay alive and are deleted
// when those readers close; new readers are refused afterwards. Close is idempotent.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var err error
	s.releaseCurrentLocked()
	if s.root != nil {
		if rerr := s.root.Close(); err == nil {
			err = rerr
		}
		s.root = nil
	}
	s.stamp, s.cached = "", cachedPack{}
	return err
}

// Inspect loads and verifies the package. It never returns an error: an unusable
// package is reported as missing or invalid with a short reason the UI can show.
func (s *Store) Inspect() Status {
	st, _, _, err := s.load()
	if err != nil {
		if errors.Is(err, errVerifying) {
			return Status{State: StateVerifying, Reason: "map package is being verified",
				ProgressBytes: s.progDone.Load(), TotalBytes: s.progTotal.Load()}
		}
		if errors.Is(err, errNotInstalled) {
			return Status{State: StateMissing, Reason: "map package not installed"}
		}
		// The reason is shown to admins by the dashboard, so it is a stable, generic
		// class: never a file name, a path, a hash or a Go error chain. The detailed
		// error goes to the log only (inspectReason does the mapping once).
		return Status{State: StateInvalid, Reason: inspectReason(err)}
	}
	return st
}

// Reverify clears any non-ready cached failure and starts a fresh verification when no
// verification is currently running. Already-ready packages are returned as-is unless
// their files changed on disk.
func (s *Store) Reverify() Status {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Status{State: StateInvalid, Reason: inspectReason(os.ErrClosed)}
	}
	if s.verifying {
		s.mu.Unlock()
		return s.Inspect()
	}
	if s.stamp != "" && s.cached.err == nil && s.cached.status.State == StateReady {
		s.mu.Unlock()
		return s.Inspect()
	}
	now := s.now()
	if !s.lastReverify.IsZero() && now.Sub(s.lastReverify) < reverifyCooldown && s.cached.err != nil {
		s.mu.Unlock()
		return s.Inspect()
	}
	s.lastReverify = now
	s.stamp = ""
	s.cached = cachedPack{}
	s.retryCount = 0
	s.retryAt = time.Time{}
	slog.Info("map package verification restarting", "reason", "manual_reverify")
	s.mu.Unlock()
	return s.Inspect()
}

func isRetryableError(err error) bool {
	if err == nil || errors.Is(err, errVerifying) || errors.Is(err, errNotInstalled) {
		return false
	}
	switch {
	case errors.Is(err, errUnsigned),
		errors.Is(err, errStyleURL),
		errors.Is(err, errHashMismatch),
		errors.Is(err, ErrInvalidPath),
		errors.Is(err, errNotRegular),
		errors.Is(err, errManifestJSON),
		errors.Is(err, errStyleJSON):
		return false
	default:
		// Timeouts, disk space, cache dir issues, permission/AV locks, panics and I/O
		// errors can resolve without changing files in the package directory.
		return true
	}
}

// inspectReason maps a load error to a public, generic reason. Keep this exhaustive:
// anything unknown is "verification failed", never the underlying text.
func inspectReason(err error) string {
	switch {
	case errors.Is(err, errTimeout):
		return "map package verification timed out"
	case errors.Is(err, errCache):
		return "map cache folder is not writable"
	case errors.Is(err, errNoSpace):
		return "not enough free disk space to verify the map package"
	case errors.Is(err, errSnapshotIncomplete):
		return "map package snapshot is incomplete"
	case errors.Is(err, ErrInvalidPath):
		return "map package contains an unsafe path"
	case errors.Is(err, errUnsigned):
		return "manifest signature is missing or untrusted"
	case errors.Is(err, errStyleURL):
		return "style references an external location"
	case errors.Is(err, errHashMismatch):
		return "map package content does not match its manifest"
	case errors.Is(err, errNotRegular), errors.Is(err, os.ErrPermission):
		return "map package has an unusable file"
	case errors.Is(err, os.ErrNotExist):
		return "map package is incomplete"
	default:
		return "map package verification failed"
	}
}

// load returns the verified package. The stamp is read, compared and updated under the
// same mutex that guards the cache, so two goroutines can never pair one stamp with
// another version's verification result. When a verification has to start, load waits
// only verifyGrace for it: a small or broken package answers at once, a national one
// answers errVerifying and finishes in the background (see loadLocked).
func (s *Store) load() (Status, Manifest, []byte, error) {
	s.mu.Lock()
	st, m, style, err := s.loadLocked()
	done := s.verifyDone
	s.mu.Unlock()
	if !errors.Is(err, errVerifying) || done == nil {
		return st, m, style, err
	}
	select {
	case <-done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.loadLocked()
	case <-time.After(verifyGrace):
		return st, m, style, err
	}
}

// Warm starts the verification now, in the background, so the first dashboard request
// finds a finished result instead of triggering a multi-minute hash of the archive.
func (s *Store) Warm() { s.load() }

// loadLocked is load without the lock: the cache choice and any snapshot reference taken
// for it happen together, so a reader can never pair a cache entry with another version's
// snapshot (or with one already released). It never hashes the archive itself: a stale
// stamp starts one background verification (runVerify) and answers errVerifying until
// that finishes, so no request and no lock holder waits on the national archive.
func (s *Store) loadLocked() (Status, Manifest, []byte, error) {
	root, err := s.rootLocked()
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			slog.Warn("map package directory is not readable", "dir", s.dir, "error", err)
			return Status{}, Manifest{}, nil, err
		}
		return Status{}, Manifest{}, nil, errNotInstalled
	}
	if s.verifying {
		return Status{}, Manifest{}, nil, errVerifying
	}
	stamp := s.stampLocked(root)
	if stamp != "" && stamp == s.stamp {
		if s.cached.err != nil && !s.retryAt.IsZero() && !s.now().Before(s.retryAt) {
			slog.Info("retrying failed map package verification after backoff", "attempt", s.retryCount+1)
			s.stamp = ""
			s.cached = cachedPack{}
			s.retryAt = time.Time{}
		} else {
			return s.cached.status, s.cached.m, s.cached.style, s.cached.err
		}
	} else if stamp != s.stamp {
		s.retryCount = 0
		s.retryAt = time.Time{}
	}
	// A different stamp is a package replacement: the previous snapshot stays alive only
	// for readers still holding it.
	oldStamp := s.stamp
	s.releaseCurrentLocked()
	if stamp == "" {
		// No readable manifest: verification fails on the first read, nothing to wait for.
		st, m, style, snap, snapSize, err := s.verify(context.Background(), root)
		s.finishLocked(stamp, st, m, style, snap, snapSize, err)
		return st, m, style, err
	}
	if oldStamp != "" && stamp != oldStamp {
		slog.Info("map package verification restarting",
			"reason", "stamp_changed",
			"changed", stampDiff(oldStamp, stamp),
			"old_stamp", stampDigest(oldStamp),
			"new_stamp", stampDigest(stamp))
	}
	s.verifying = true
	done := make(chan struct{})
	s.verifyDone = done
	go s.runVerify(root, stamp, done)
	return Status{}, Manifest{}, nil, errVerifying
}

// verifyResult is what verify returns, so it can cross a goroutine boundary.
type verifyResult struct {
	st       Status
	m        Manifest
	body     []byte
	snap     *os.File
	snapSize int64
	err      error
}

// runVerify hashes the package without holding the store lock, then publishes the result
// under it. It always ends in a final state: a panic, a failure or the verifyTimeout is
// cached as invalid, never left as "verifying". A store closed meanwhile discards the
// snapshot instead of adopting it.
func (s *Store) runVerify(root *os.Root, stamp string, done chan struct{}) {
	defer close(done)
	start := time.Now()
	slog.Info("map package verification started", "dir", s.dir)
	s.progDone.Store(0)
	s.progTotal.Store(0)

	ctx, cancel := context.WithTimeout(context.Background(), verifyTimeout)
	defer cancel()
	ch := make(chan verifyResult, 1)
	go func() {
		var r verifyResult
		defer func() {
			if p := recover(); p != nil {
				r = verifyResult{err: fmt.Errorf("%w: %v", errPanicked, p)}
			}
			ch <- r
		}()
		r.st, r.m, r.body, r.snap, r.snapSize, r.err = s.verify(ctx, root)
	}()
	var r verifyResult
	select {
	case r = <-ch:
	case <-ctx.Done():
		// The worker may be stuck in a read that never returns; give up on it and free
		// whatever it eventually produces.
		go func() {
			if late := <-ch; late.snap != nil {
				discardSnapshot(late.snap)
			}
		}()
		r = verifyResult{err: errTimeout}
	}
	if r.err != nil && ctx.Err() != nil && !errors.Is(r.err, errTimeout) {
		r.err = fmt.Errorf("%w: %v", errTimeout, r.err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifying = false
	if s.closed {
		if r.snap != nil {
			discardSnapshot(r.snap)
		}
		return
	}
	s.finishLocked(stamp, r.st, r.m, r.body, r.snap, r.snapSize, r.err)
	if r.err != nil {
		slog.Warn("map package verification failed", "state", StateInvalid, "reason", inspectReason(r.err),
			"error", r.err, "elapsed", time.Since(start).Round(time.Second).String())
	} else {
		slog.Info("map package verification finished", "state", StateReady, "version", r.m.Version,
			"snapshot_bytes", r.snapSize, "elapsed", time.Since(start).Round(time.Second).String())
	}
}

// finishLocked records a verification result and adopts its snapshot on success.
func (s *Store) finishLocked(stamp string, st Status, m Manifest, style []byte, snap *os.File, snapSize int64, err error) {
	if err == nil {
		s.adoptLocked(snap, snapSize)
		s.retryCount = 0
		s.retryAt = time.Time{}
	} else if stamp != "" && isRetryableError(err) {
		idx := s.retryCount
		if idx >= len(retryBackoffs) {
			idx = len(retryBackoffs) - 1
		}
		s.retryAt = s.now().Add(retryBackoffs[idx])
		s.retryCount++
	} else {
		s.retryAt = time.Time{}
	}
	s.stamp = stamp
	s.cached = cachedPack{status: st, m: m, style: style, err: err}
}

// rootLocked opens the package directory once. os.Root refuses every name that would
// leave it, so the rest of the package never needs string-prefix checks.
func (s *Store) rootLocked() (*os.Root, error) {
	if s.closed {
		return nil, os.ErrClosed
	}
	if s.root != nil {
		return s.root, nil
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	s.root = root
	return root, nil
}

// stampLocked fingerprints the package deterministically and cheaply through the root
// itself: regular-file size and mtime of manifest.json, the PMTiles archive, and the
// style file. Directory mtimes are ignored (they churn on reads), and the 768 glyph files
// are intentionally omitted from the stamp (manifest.json lists all glyph hashes and
// ReadGlyph re-hashes each glyph on every read) because unsorted Go map iteration over
// m.Glyphs previously changed the stamp on every call and triggered an endless verify loop.
func (s *Store) stampLocked(root *os.Root) string {
	var b strings.Builder
	add := func(role, name string) {
		if name == "" {
			return
		}
		info, err := root.Lstat(name)
		if err != nil {
			fmt.Fprintf(&b, "%s=%s:absent;", role, name)
			return
		}
		if info.IsDir() {
			fmt.Fprintf(&b, "%s=%s:dir;", role, name)
			return
		}
		fmt.Fprintf(&b, "%s=%s:%d:%d:%s;", role, name, info.Size(), info.ModTime().UnixNano(), info.Mode().Type())
	}
	add("manifest", "manifest.json")
	raw, err := root.ReadFile("manifest.json")
	if err != nil {
		return ""
	}
	var m Manifest
	if json.Unmarshal(raw, &m) != nil {
		// Unparseable manifest: its own stamp is enough to notice a replacement.
		return b.String()
	}
	add("pmtiles", m.PMTilesFile)
	add("style", m.StyleFile)
	return b.String()
}

func stampDigest(stamp string) string {
	if stamp == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(stamp))
	return hex.EncodeToString(sum[:6])
}

func stampDiff(oldStamp, newStamp string) string {
	parse := func(s string) map[string]string {
		out := map[string]string{}
		for _, part := range strings.Split(s, ";") {
			if k, v, ok := strings.Cut(part, "="); ok && k != "" {
				out[k] = v
			}
		}
		return out
	}
	a, b := parse(oldStamp), parse(newStamp)
	var changed []string
	for _, k := range []string{"manifest", "pmtiles", "style"} {
		if a[k] != b[k] {
			changed = append(changed, k)
		}
	}
	if len(changed) == 0 {
		return "unknown"
	}
	return strings.Join(changed, ",")
}

// verify is the single validation point: signature, regular files, every asset hash,
// and the style URL allowlist are all checked here, once per package version. It needs no
// lock (it touches only the immutable keyring and the pinned root) and returns the
// verified archive snapshot, which the caller adopts or discards.
func (s *Store) verify(ctx context.Context, root *os.Root) (Status, Manifest, []byte, *os.File, int64, error) {
	fail := func(err error) (Status, Manifest, []byte, *os.File, int64, error) {
		return Status{}, Manifest{}, nil, nil, 0, err
	}
	if s.beforeSnapshot != nil {
		s.beforeSnapshot()
	}
	raw, err := readRegular(root, "manifest.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fail(errNotInstalled)
		}
		return fail(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fail(errManifestJSON)
	}
	if err := s.verifyManifest(m); err != nil {
		return fail(err)
	}
	if err := safeName(m.PMTilesFile); err != nil {
		return fail(err)
	}
	if err := safeName(m.StyleFile); err != nil {
		return fail(err)
	}
	if err := safeName(m.GlyphsDir); err != nil {
		return fail(err)
	}

	// Archive: copy into a private snapshot while hashing, then verify the snapshot.
	// Readers are served the snapshot, so a later change to the package cannot reach them.
	snapshot, snapSize, err := s.snapshotArchive(ctx, root, m)
	if err != nil {
		return fail(err)
	}

	// Style: exactly one read, hashed and validated from the same bytes.
	style, err := readRegular(root, m.StyleFile)
	if err != nil {
		discardSnapshot(snapshot)
		return fail(err)
	}
	if err := checkHash(style, m.StyleSHA256); err != nil {
		discardSnapshot(snapshot)
		return fail(err)
	}
	if err := validateStyleURLs(style); err != nil {
		discardSnapshot(snapshot)
		return fail(err)
	}

	for rel, want := range m.Glyphs {
		name, err := glyphName(m.GlyphsDir, rel)
		if err != nil {
			discardSnapshot(snapshot)
			return fail(err)
		}
		data, err := readRegular(root, name)
		if err != nil {
			discardSnapshot(snapshot)
			return fail(err)
		}
		if err := checkHash(data, want); err != nil {
			discardSnapshot(snapshot)
			return fail(err)
		}
	}

	return Status{
		State:        StateReady,
		Version:      m.Version,
		Attribution:  m.Attribution,
		License:      m.License,
		MinZoom:      m.MinZoom,
		MaxZoom:      m.MaxZoom,
		HasBuildings: m.HasBuildings,
	}, m, style, snapshot, snapSize, nil
}

// snapshotArchive copies the archive into a private file the store owns, hashing the
// copy as it goes, and checks the copy against the manifest and source byte size.
// On completion it flushes (Sync), closes the writable handle (so Windows NTFS commits
// directory-entry file size immediately instead of leaving 0 byte in directory listings),
// and reopens read-only (with FILE_SHARE_DELETE on Windows). The package file is never
// served directly: whatever a writer does afterwards, the snapshot holds the verified bytes.
func (s *Store) snapshotArchive(ctx context.Context, root *os.Root, m Manifest) (*os.File, int64, error) {
	src, err := root.Open(m.PMTilesFile)
	if err != nil {
		return nil, 0, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: %s", errNotRegular, m.PMTilesFile)
	}
	total := info.Size()
	s.progTotal.Store(total)
	dir := s.cacheDir
	if dir == "" {
		dir = os.TempDir()
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", errCache, err)
	}
	if free, ok := freeSpaceFn(dir); ok && free < uint64(total) {
		return nil, 0, fmt.Errorf("%w: need %d bytes in %s, %d free", errNoSpace, total, dir, free)
	}
	snap, err := os.CreateTemp(dir, snapshotPrefix+"*.pmtiles")
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", errCache, err)
	}
	name := snap.Name()
	fail := func(err error) (*os.File, int64, error) {
		snap.Close()
		os.Remove(name)
		return nil, 0, err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	step := total/10 + 1
	nextLog := step
	for {
		if err := ctx.Err(); err != nil {
			return fail(errTimeout)
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			if _, werr := snap.Write(buf[:n]); werr != nil {
				return fail(werr)
			}
			done += int64(n)
			s.progDone.Store(done)
			if total > 0 && done >= nextLog {
				slog.Info("map package verification progress", "bytes", done, "total", total, "percent", done*100/total)
				nextLog += step
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fail(rerr)
		}
	}
	if done != total {
		return fail(fmt.Errorf("%w: copied %d of %d bytes", errSnapshotIncomplete, done, total))
	}
	want, err := parseHash(m.PMTilesSHA256)
	if err != nil {
		return fail(err)
	}
	if !bytes.Equal(h.Sum(nil), want) {
		return fail(fmt.Errorf("%s: content does not match the manifest hash: %w", filepath.Base(m.PMTilesFile), errHashMismatch))
	}
	if err := snap.Sync(); err != nil {
		return fail(err)
	}
	if wInfo, err := snap.Stat(); err != nil {
		return fail(err)
	} else if wInfo.Size() != total {
		return fail(fmt.Errorf("%w: snapshot size %d != source %d", errSnapshotIncomplete, wInfo.Size(), total))
	}
	if err := snap.Close(); err != nil {
		_ = os.Remove(name)
		return nil, 0, err
	}
	ro, err := openSnapshotReadOnly(name)
	if err != nil {
		_ = os.Remove(name)
		return nil, 0, fmt.Errorf("%w: %v", errCache, err)
	}
	roInfo, err := ro.Stat()
	if err != nil || !roInfo.Mode().IsRegular() || roInfo.Size() != total {
		gotSize := int64(-1)
		if roInfo != nil {
			gotSize = roInfo.Size()
		}
		ro.Close()
		_ = os.Remove(name)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: %v", errSnapshotIncomplete, err)
		}
		return nil, 0, fmt.Errorf("%w: reopened snapshot size %d != source %d", errSnapshotIncomplete, gotSize, total)
	}
	if _, err := ro.Seek(0, io.SeekStart); err != nil {
		ro.Close()
		_ = os.Remove(name)
		return nil, 0, err
	}
	return ro, total, nil
}

// discardSnapshot closes and deletes a snapshot that will not be kept.
func discardSnapshot(f *os.File) {
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
}

// adoptLocked makes snap the current archive with the store's own reference. Any
// previous current snapshot keeps the references its readers hold.
func (s *Store) adoptLocked(snap *os.File, size int64) {
	if s.snapshots == nil {
		s.snapshots = map[*snapshot]struct{}{}
	}
	entry := &snapshot{file: snap, size: size, refs: 1}
	s.snapshots[entry] = struct{}{}
	s.current = entry
}

// releaseCurrentLocked drops the store's reference to the current snapshot.
func (s *Store) releaseCurrentLocked() {
	if s.current != nil {
		s.releaseLocked(s.current)
		s.current = nil
	}
}

// releaseLocked decrements a snapshot and deletes its file at zero references. Only
// files the store created are ever removed.
func (s *Store) releaseLocked(snap *snapshot) {
	snap.refs--
	if snap.refs > 0 {
		return
	}
	name := snap.file.Name()
	snap.file.Close()
	_ = os.Remove(name)
	delete(s.snapshots, snap)
}

// verifyManifest requires a signature by a key in the release ring. The signature covers
// the encoded manifest with the signature field emptied, exactly as written to disk.
func (s *Store) verifyManifest(m Manifest) error {
	if s.ring.Len() == 0 {
		return fmt.Errorf("%w: no trusted key", errUnsigned)
	}
	if strings.TrimSpace(m.Signature) == "" {
		return fmt.Errorf("%w: unsigned", errUnsigned)
	}
	unsigned := m
	unsigned.Signature = ""
	payload, err := json.Marshal(unsigned)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed", errUnsigned)
	}
	// Any trusted key may have signed it: the ID is not in the payload we can trust yet.
	for _, pub := range s.ring {
		if ed25519.Verify(pub, payload, sig) {
			return nil
		}
	}
	return fmt.Errorf("%w: untrusted key", errUnsigned)
}

// safeName rejects a manifest-supplied name on its own terms, before os.Root gets it:
// relative, cleaned, no parent segments, no NUL. Root is the backstop, not the only check.
func safeName(name string) error {
	if name == "" || strings.ContainsRune(name, 0) || filepath.IsAbs(name) || path.IsAbs(name) {
		return ErrInvalidPath
	}
	if strings.Contains(name, "\\") {
		return ErrInvalidPath
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ErrInvalidPath
	}
	return nil
}

// glyphName joins the glyphs directory with the manifest's "<fontstack>/<range>.pbf" key.
func glyphName(dir, rel string) (string, error) {
	fontstack, rangeFile, ok := strings.Cut(rel, "/")
	if !ok || strings.Contains(rangeFile, "/") {
		return "", ErrInvalidPath
	}
	if !fontstackRe.MatchString(fontstack) || !rangeRe.MatchString(rangeFile) {
		return "", ErrInvalidPath
	}
	return path.Join(dir, fontstack, rangeFile), nil
}

// readRegular reads one file through the root and refuses anything but a regular file.
func readRegular(root *os.Root, name string) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", errNotRegular, name)
	}
	return io.ReadAll(io.LimitReader(f, maxAssetSize+1))
}

// maxAssetSize bounds a single asset so a planted huge file cannot exhaust memory.
const maxAssetSize = 8 << 30

// checkHash compares bytes already in memory with a manifest hash.
func checkHash(data []byte, wantHex string) error {
	want, err := parseHash(wantHex)
	if err != nil {
		return err
	}
	got := sha256.Sum256(data)
	if !bytes.Equal(got[:], want) {
		return fmt.Errorf("%w", errHashMismatch)
	}
	return nil
}

func parseHash(wantHex string) ([]byte, error) {
	want := strings.ToLower(strings.TrimSpace(wantHex))
	if len(want) != sha256.Size*2 {
		return nil, fmt.Errorf("manifest hash is not a SHA-256")
	}
	raw, err := hex.DecodeString(want)
	if err != nil {
		return nil, fmt.Errorf("manifest hash is not hexadecimal")
	}
	return raw, nil
}

// validateStyleURLs walks the style and applies the URL allowlist to every reference
// field and to any string that looks like a URL. Only local map routes pass: an
// absolute /v1/maps/ path, pmtiles:///v1/maps/..., or a relative same-origin path.
func validateStyleURLs(raw []byte) error {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return errStyleJSON
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return fmt.Errorf("%w: style is not a JSON object", errStyleJSON)
	}
	// Known reference fields are always validated, even when relative.
	if sources, ok := obj["sources"].(map[string]any); ok {
		for _, src := range sources {
			if m, ok := src.(map[string]any); ok {
				if u, ok := m["url"].(string); ok {
					if err := allowStyleRef(u); err != nil {
						return err
					}
				}
				// "data" may be an inline GeoJSON object or a URL string; a string is a
				// reference and must pass the same allowlist, independently of the walk.
				if data, ok := m["data"].(string); ok {
					if err := allowStyleRef(data); err != nil {
						return err
					}
				}
				if list, ok := m["tiles"].([]any); ok {
					for _, tile := range list {
						if u, ok := tile.(string); ok {
							if err := allowStyleRef(u); err != nil {
								return err
							}
						}
					}
				}
			}
		}
	}
	if g, ok := obj["glyphs"].(string); ok {
		if err := allowStyleRef(g); err != nil {
			return err
		}
	}
	switch sprite := obj["sprite"].(type) {
	case string:
		if err := allowStyleRef(sprite); err != nil {
			return err
		}
	case []any:
		for _, entry := range sprite {
			if m, ok := entry.(map[string]any); ok {
				if u, ok := m["url"].(string); ok {
					if err := allowStyleRef(u); err != nil {
						return err
					}
				}
			}
		}
	}
	// Anywhere else, a URL-looking string must pass too (a source inline inside a layer,
	// a sprite id, a future field): the allowlist is not tied to today's key names.
	var walk func(v any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case string:
			if looksLikeRef(x) {
				return allowStyleRef(x)
			}
		case map[string]any:
			for _, child := range x {
				if err := walk(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range x {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(doc)
}

// looksLikeRef distinguishes references from style values such as colours ("#0af") or
// expression operators ("get").
func looksLikeRef(v string) bool {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.Contains(v, "://") {
		return true
	}
	return schemeRe.MatchString(v)
}

var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// allowStyleRef is the structured allowlist. The reference is parsed, never substring-
// matched: only local map routes and relative same-origin paths are accepted.
func allowStyleRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || strings.Contains(trimmed, "\\") {
		return fmt.Errorf("%w", errStyleURL)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w", errStyleURL)
	}
	if u.User != nil || u.Opaque != "" || u.Host != "" || u.Fragment != "" {
		return fmt.Errorf("%w", errStyleURL)
	}
	switch u.Scheme {
	case "":
	case "pmtiles":
		// pmtiles:///v1/maps/... : the map route is the path, the host must stay empty.
	default:
		return fmt.Errorf("%w", errStyleURL)
	}
	if u.RawQuery != "" {
		return fmt.Errorf("%w", errStyleURL)
	}
	p := u.Path
	if strings.HasPrefix(p, "/") {
		if !strings.HasPrefix(path.Clean(p), "/v1/maps/") {
			return fmt.Errorf("%w", errStyleURL)
		}
		return nil
	}
	// Relative: same origin by definition, but it must still stay inside the route.
	clean := path.Clean(p)
	if p == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("%w", errStyleURL)
	}
	return nil
}

// fontstackRe and rangeRe mirror what MapLibre asks for: exactly these shapes, nothing else.
var (
	fontstackRe = regexp.MustCompile(`^[A-Za-z0-9 _-]+$`)
	rangeRe     = regexp.MustCompile(`^[0-9]+-[0-9]+\.pbf$`)
)

// Reader is one open view of a verified archive. Task 4 serves HTTP Range requests from
// it, so the caller MUST Close it when the response is done: the snapshot file lives
// until the last reader closes it, and a leaked reader keeps disk space until then.
type Reader struct {
	io.ReadSeeker
	info os.FileInfo
	s    *Store
	snap *snapshot
	etag string
	once sync.Once
}

// Read implements io.Reader from the snapshot.
func (r *Reader) Read(p []byte) (int, error) { return r.ReadSeeker.Read(p) }

// Size is the verified archive length.
func (r *Reader) Size() int64 { return r.info.Size() }

// ETag is the strong HTTP ETag derived from the verified archive SHA-256.
func (r *Reader) ETag() string { return r.etag }

// Close releases this reader's reference. It is safe to call more than once.
func (r *Reader) Close() error {
	r.once.Do(func() {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		r.s.releaseLocked(r.snap)
	})
	return nil
}

// OpenPMTiles returns a reader over the verified archive. The cache choice and the
// snapshot reference are taken under the same lock, so the reader can never be paired
// with another version's snapshot. The caller must Close the reader.
func (s *Store) OpenPMTiles() (*Reader, os.FileInfo, error) {
	s.load() // waits out a fresh verification (bounded), so the locked read below hits the cache
	s.mu.Lock()
	defer s.mu.Unlock()
	st, m, _, err := s.loadLocked()
	if err != nil || st.State != StateReady || s.current == nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrNotReady, err)
	}
	info, err := s.current.file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.Size() != s.current.size {
		slog.Error("map package snapshot size mismatch on open",
			"snapshot_bytes", info.Size(), "expected_bytes", s.current.size)
		s.releaseCurrentLocked()
		s.stamp = ""
		s.cached = cachedPack{err: errSnapshotIncomplete}
		return nil, nil, fmt.Errorf("%w: %v", ErrNotReady, errSnapshotIncomplete)
	}
	var etag string
	if h := strings.ToLower(strings.TrimSpace(m.PMTilesSHA256)); h != "" {
		etag = `"` + h + `"`
	}
	s.current.refs++
	return &Reader{
		ReadSeeker: io.NewSectionReader(s.current.file, 0, info.Size()),
		info:       info,
		s:          s,
		snap:       s.current,
		etag:       etag,
	}, info, nil
}

// ReadStyle returns the verified style bytes; they come from the cache, never a re-read.
func (s *Store) ReadStyle() ([]byte, error) {
	st, _, style, err := s.load()
	if err != nil || st.State != StateReady {
		return nil, fmt.Errorf("%w: %v", ErrNotReady, err)
	}
	return style, nil
}

// ReadGlyph returns one glyph range, only when the manifest lists it. Glyph files are
// small, so each read is re-hashed against the manifest before it is returned.
func (s *Store) ReadGlyph(fontstack, rangeFile string) ([]byte, error) {
	if !fontstackRe.MatchString(fontstack) || !rangeRe.MatchString(rangeFile) {
		return nil, ErrInvalidPath
	}
	st, m, _, err := s.load()
	if err != nil || st.State != StateReady {
		return nil, fmt.Errorf("%w: %v", ErrNotReady, err)
	}
	rel := fontstack + "/" + rangeFile
	want, listed := m.Glyphs[rel]
	if !listed {
		return nil, fmt.Errorf("%w: glyph is not in the manifest", ErrNotReady)
	}
	s.mu.Lock()
	root := s.root
	s.mu.Unlock()
	if root == nil {
		return nil, fmt.Errorf("%w: package closed", ErrNotReady)
	}
	name, err := glyphName(m.GlyphsDir, rel)
	if err != nil {
		return nil, err
	}
	data, err := readRegular(root, name)
	if err != nil {
		return nil, err
	}
	if err := checkHash(data, want); err != nil {
		return nil, err
	}
	return data, nil
}
