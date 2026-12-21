package mappack

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// fixture writes a complete synthetic map package into a fresh temp dir and returns it.
// All bytes are local and made up: no national map data is downloaded or read.
type fixture struct {
	dir       string
	manifest  Manifest
	ring      license.KeyRing
	priv      ed25519.PrivateKey
	styleJSON []byte
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pmtiles := []byte("synthetic-pmtiles-bytes")
	style := []byte(`{"version":8,"sources":{"basemap":{"type":"vector","url":"pmtiles:///v1/maps/tiles.pmtiles"}},"glyphs":"/v1/maps/glyphs/{fontstack}/{range}.pbf"}`)
	glyph := []byte("synthetic-glyph-pbf")
	mustWrite(t, filepath.Join(dir, "basemap.pmtiles"), pmtiles)
	mustWrite(t, filepath.Join(dir, "style.json"), style)
	mustWrite(t, filepath.Join(dir, "glyphs", "Noto Sans Regular", "0-255.pbf"), glyph)
	m := Manifest{
		FormatVersion: 1,
		ID:            "id-basemap-test",
		Version:       "2026.12.1",
		Attribution:   "© OpenStreetMap contributors",
		License:       "ODbL-1.0",
		MinZoom:       3,
		MaxZoom:       14,
		HasBuildings:  true,
		PMTilesFile:   "basemap.pmtiles",
		PMTilesSHA256: shaHex(pmtiles),
		StyleFile:     "style.json",
		StyleSHA256:   shaHex(style),
		GlyphsDir:     "glyphs",
		Glyphs: map[string]string{
			"Noto Sans Regular/0-255.pbf": shaHex(glyph),
		},
	}
	f := &fixture{dir: dir, manifest: m, ring: license.KeyRing{"map1": pub}, priv: priv, styleJSON: style}
	f.resign(t)
	return f
}

// resign signs the manifest exactly as the loader expects: the signature covers the encoded
// manifest with the signature field emptied.
func (f *fixture) resign(t *testing.T) {
	t.Helper()
	unsigned := f.manifest
	unsigned.Signature = ""
	payload, err := json.Marshal(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	f.manifest.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, payload))
	raw, err := json.Marshal(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(f.dir, "manifest.json"), raw)
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// newStore opens a store and closes it before the temp dir is removed: the pinned
// archive handle keeps files open, which Windows refuses to delete while in use.
func newStore(t *testing.T, dir string, ring license.KeyRing) *Store {
	t.Helper()
	s := NewStore(dir, ring)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestInspectMissing(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "nope"), nil)
	if got := s.Inspect(); got.State != "missing" {
		t.Fatalf("Inspect() = %+v, want missing", got)
	}
}

func TestInspectReady(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	got := s.Inspect()
	if got.State != "ready" {
		t.Fatalf("Inspect() = %+v, want ready", got)
	}
	if got.Version != f.manifest.Version || got.Attribution != f.manifest.Attribution || got.License != f.manifest.License ||
		got.MinZoom != f.manifest.MinZoom || got.MaxZoom != f.manifest.MaxZoom || got.HasBuildings != f.manifest.HasBuildings {
		t.Fatalf("Inspect() did not surface the manifest: %+v", got)
	}
}

// A manifest signature is mandatory: without a keyring, or with a wrong key, the pack is
// never ready. The verification key is the release keyring, separate from license keys.
func TestManifestSignatureRequired(t *testing.T) {
	f := newFixture(t)
	if got := newStore(t, f.dir, nil).Inspect(); got.State != "invalid" {
		t.Fatalf("no keyring: Inspect() = %+v, want invalid", got)
	}
	if got := newStore(t, f.dir, license.KeyRing{}).Inspect(); got.State != "invalid" {
		t.Fatalf("empty keyring: Inspect() = %+v, want invalid", got)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if got := newStore(t, f.dir, license.KeyRing{"map1": otherPub}).Inspect(); got.State != "invalid" {
		t.Fatalf("wrong key: Inspect() = %+v, want invalid", got)
	}
	// A tampered manifest field breaks the signature even with the right key.
	f.manifest.MaxZoom = 16
	raw, _ := json.Marshal(f.manifest)
	mustWrite(t, filepath.Join(f.dir, "manifest.json"), raw)
	if got := newStore(t, f.dir, f.ring).Inspect(); got.State != "invalid" {
		t.Fatalf("tampered manifest: Inspect() = %+v, want invalid", got)
	}
}

// Every asset is covered by a hash, including glyphs: a changed byte anywhere is invalid.
func TestAssetHashMismatchInvalid(t *testing.T) {
	cases := map[string]func(f *fixture){
		"pmtiles": func(f *fixture) { mustWrite(t, filepath.Join(f.dir, "basemap.pmtiles"), []byte("corrupt")) },
		"style":   func(f *fixture) { mustWrite(t, filepath.Join(f.dir, "style.json"), []byte(`{"version":8}`)) },
		"glyph": func(f *fixture) {
			mustWrite(t, filepath.Join(f.dir, "glyphs", "Noto Sans Regular", "0-255.pbf"), []byte("corrupt"))
		},
	}
	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			corrupt(f)
			s := newStore(t, f.dir, f.ring)
			if got := s.Inspect(); got.State != "invalid" {
				t.Fatalf("Inspect() = %+v, want invalid", got)
			}
			if _, _, err := s.OpenPMTiles(); err == nil {
				t.Fatal("OpenPMTiles() must refuse an invalid pack")
			}
		})
	}
}

// A glyph file that exists on disk but is not listed in the manifest is not served: the
// manifest hash list is the complete set.
func TestUnlistedGlyphRejected(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.dir, "glyphs", "Noto Sans Regular", "256-511.pbf"), []byte("extra"))
	s := newStore(t, f.dir, f.ring)
	if _, err := s.ReadGlyph("Noto Sans Regular", "256-511.pbf"); err == nil {
		t.Fatal("ReadGlyph() served a glyph the manifest does not cover")
	}
}

func TestPathConfinement(t *testing.T) {
	bad := map[string]struct{ file, fontstack, rangeFile string }{
		"dotdot pmtiles":     {file: "../basemap.pmtiles"},
		"absolute pmtiles":   {file: "C:\\Windows\\win.ini"},
		"slash in fontstack": {fontstack: "Noto/Regular"},
		"dotdot fontstack":   {fontstack: ".."},
		"backslash font":     {fontstack: `Noto\Regular`},
		"dotdot range":       {rangeFile: "../0-255.pbf"},
		"slash in range":     {rangeFile: "0/255.pbf"},
	}
	for name, tc := range bad {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			s := newStore(t, f.dir, f.ring)
			if tc.file != "" {
				// Point the manifest at the hostile path and resign, so only confinement can refuse it.
				f.manifest.PMTilesFile = tc.file
				f.resign(t)
				if got := s.Inspect(); got.State != "invalid" {
					t.Fatalf("Inspect() = %+v, want invalid for %s", got, name)
				}
				if _, _, err := s.OpenPMTiles(); err == nil {
					t.Fatalf("OpenPMTiles() must be refused for %s", name)
				}
				return
			}
			// A hostile glyph name never reaches the filesystem, whatever the pack state.
			if _, err := s.ReadGlyph(tc.fontstack, tc.rangeFile); err == nil {
				t.Fatalf("ReadGlyph(%q,%q) must be refused", tc.fontstack, tc.rangeFile)
			}
			// And the ready pack is unaffected: the refusal came from the name, not the pack.
			if got := s.Inspect(); got.State != "ready" {
				t.Fatalf("Inspect() = %+v, want ready", got)
			}
		})
	}

	// A symlink that points outside the root is refused even with a clean name.
	if runtime.GOOS != "windows" {
		t.Run("symlink escape", func(t *testing.T) {
			f := newFixture(t)
			outside := filepath.Join(t.TempDir(), "outside.pmtiles")
			mustWrite(t, outside, []byte("outside"))
			_ = os.Remove(filepath.Join(f.dir, "basemap.pmtiles"))
			if err := os.Symlink(outside, filepath.Join(f.dir, "basemap.pmtiles")); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			f.manifest.PMTilesSHA256 = shaHex([]byte("outside"))
			f.resign(t)
			s := newStore(t, f.dir, f.ring)
			if got := s.Inspect(); got.State != "invalid" {
				t.Fatalf("Inspect() = %+v, want invalid for a symlink escape", got)
			}
		})
	}
}

// The style may only reference local routes: an external URL would make the browser leave
// the installation, so the pack is invalid.
func TestStyleExternalURLRejected(t *testing.T) {
	for name, style := range map[string]string{
		"http source":  `{"version":8,"sources":{"b":{"type":"vector","tiles":["http://tiles.example/{z}/{x}/{y}.pbf"]}}}`,
		"https glyphs": `{"version":8,"glyphs":"https://fonts.example/{fontstack}/{range}.pbf"}`,
		"https sprite": `{"version":8,"sprite":"https://cdn.example/sprite"}`,
		"protocol rel": `{"version":8,"sources":{"b":{"type":"vector","tiles":["//tiles.example/{z}/{x}/{y}.pbf"]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			raw := []byte(style)
			mustWrite(t, filepath.Join(f.dir, "style.json"), raw)
			f.manifest.StyleSHA256 = shaHex(raw)
			f.resign(t)
			s := newStore(t, f.dir, f.ring)
			if got := s.Inspect(); got.State != "invalid" {
				t.Fatalf("Inspect() = %+v, want invalid for %s", got, name)
			}
		})
	}
}

// Validation happens when the pack is loaded: a Range read on the open file must not
// re-hash the archive or re-verify the manifest.
func TestValidationOnLoadNotPerRead(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	if got := s.Inspect(); got.State != "ready" {
		t.Fatalf("Inspect() = %+v, want ready", got)
	}
	reader, info, err := s.OpenPMTiles()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if info.Size() != int64(len("synthetic-pmtiles-bytes")) {
		t.Fatalf("size = %d", info.Size())
	}
	// Corrupt the archive on disk after the pack was validated: the pinned handle keeps
	// serving the verified bytes; only a fresh Inspect sees the change.
	mustWrite(t, filepath.Join(f.dir, "basemap.pmtiles"), []byte("corrupt"))
	buf := make([]byte, 4)
	if _, err := reader.Read(buf); err != nil {
		t.Fatalf("read from the verified reader: %v", err)
	}
	if got := s.Inspect(); got.State != "invalid" {
		t.Fatalf("a fresh Inspect must see the corruption, got %+v", got)
	}
}

// Validation is done once per package load, not per byte range. A Range serve opens the
// archive repeatedly; each open must not re-hash the whole pack. The proof: rewrite the
// archive with the SAME size and restore its modification time, so a stamp-based load sees
// no change, and confirm the store keeps serving the verified state (a fresh store, which
// hashes from scratch, reports invalid).
func TestRepeatedReadsDoNotRevalidate(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	if got := s.Inspect(); got.State != "ready" {
		t.Fatalf("Inspect() = %+v, want ready", got)
	}
	pmPath := filepath.Join(f.dir, "basemap.pmtiles")
	info, err := os.Stat(pmPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := make([]byte, info.Size())
	for i := range tampered {
		tampered[i] = 'x'
	}
	mustWrite(t, pmPath, tampered)
	if err := os.Chtimes(pmPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	// Same size, same mtime: the store treats the verified state as current.
	for i := 0; i < 3; i++ {
		rd, _, err := s.OpenPMTiles()
		if err != nil {
			t.Fatalf("open %d revalidated and failed: %v", i, err)
		}
		rd.Close()
	}
	// A store that starts fresh still hashes and refuses the tampered archive.
	if got := newStore(t, f.dir, f.ring).Inspect(); got.State != "invalid" {
		t.Fatalf("fresh Inspect() = %+v, want invalid", got)
	}
}

func TestReadStyleAndGlyph(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	style, err := s.ReadStyle()
	if err != nil || string(style) != string(f.styleJSON) {
		t.Fatalf("ReadStyle() = %q, %v", style, err)
	}
	glyph, err := s.ReadGlyph("Noto Sans Regular", "0-255.pbf")
	if err != nil || string(glyph) != "synthetic-glyph-pbf" {
		t.Fatalf("ReadGlyph() = %q, %v", glyph, err)
	}
}

func TestInspectUnavailableDir(t *testing.T) {
	// A regular file where the directory should be is not a crash: it is "missing".
	p := filepath.Join(t.TempDir(), "file")
	mustWrite(t, p, []byte("x"))
	if got := newStore(t, p, nil).Inspect(); got.State != "missing" {
		t.Fatalf("Inspect() = %+v, want missing", got)
	}
}

func TestSHA256HelperRejectsMalformedManifestHash(t *testing.T) {
	f := newFixture(t)
	f.manifest.PMTilesSHA256 = strings.Repeat("z", 64)
	f.resign(t)
	if got := newStore(t, f.dir, f.ring).Inspect(); got.State != "invalid" {
		t.Fatalf("Inspect() = %+v, want invalid for a non-hex hash", got)
	}
}

// The style hash and the URL validation must see the SAME bytes. Swap the style between
// hashing and validation would let a clean file be hashed and a hostile one validated;
// here a style whose hash matches but whose content is hostile is still refused, and a
// style that changes after verification is never re-read by ReadStyle.
func TestStyleSameBytesHashedAndValidated(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	if _, err := s.ReadStyle(); err != nil {
		t.Fatal(err)
	}
	// Replace the style with hostile content AFTER the cached verification. The stamp
	// changes, so the store re-verifies and refuses: it never serves the hostile bytes,
	// and never serves the old ones as if they were current.
	hostile := []byte(`{"version":8,"sources":{"b":{"type":"vector","tiles":["https://evil.example/{z}/{x}/{y}.pbf"]}}}`)
	mustWrite(t, filepath.Join(f.dir, "style.json"), hostile)
	if style, err := s.ReadStyle(); err == nil {
		t.Fatalf("ReadStyle() served %q after the style changed", style)
	}
	// A fresh store sees the hostile style and refuses it, whatever its hash says.
	f.manifest.StyleSHA256 = shaHex(hostile)
	f.resign(t)
	if got := newStore(t, f.dir, f.ring).Inspect(); got.State != "invalid" {
		t.Fatalf("hostile style Inspect() = %+v, want invalid", got)
	}
}

// The URL allowlist is structured and limited to local map routes: only /v1/maps paths,
// pmtiles:///v1/maps paths and relative same-origin paths pass.
func TestStyleURLAAllowlist(t *testing.T) {
	allowed := []string{
		`/v1/maps/tiles.pmtiles`,
		`/v1/maps/glyphs/Noto Sans Regular/0-255.pbf`,
		`pmtiles:///v1/maps/tiles.pmtiles`,
		`style-sprite`,
		`./sprite.json`,
	}
	for _, ref := range allowed {
		if err := allowStyleRef(ref); err != nil {
			t.Errorf("allowStyleRef(%q) = %v, want allowed", ref, err)
		}
	}
	denied := []string{
		`https://tiles.example/{z}/{x}/{y}.pbf`,
		`http://tiles.example/{z}/{x}/{y}.pbf`,
		`//tiles.example/{z}/{x}/{y}.pbf`,
		`ftp://tiles.example/x`,
		`file:///etc/passwd`,
		`/etc/passwd`,
		`/v1/devices`,
		`/v1/maps/../../etc/passwd`,
		`/v1/mapsx/tiles.pmtiles`,
		`pmtiles://cdn.example/v1/maps/tiles.pmtiles`,
		`/v1/maps/tiles.pmtiles?url=https://evil.example`,
		`../outside.json`,
		`..%2Foutside.json`,
		`data:image/png;base64,AAAA`,
		`https://user:pass@tiles.example/x`,
	}
	for _, ref := range denied {
		if err := allowStyleRef(ref); err == nil {
			t.Errorf("allowStyleRef(%q) = nil, want refused", ref)
		}
	}
}

// Only regular files are accepted: a directory where an asset should be is invalid, and
// the manifest itself must be a regular file.
func TestRegularFilesOnly(t *testing.T) {
	f := newFixture(t)
	pm := filepath.Join(f.dir, "basemap.pmtiles")
	if err := os.Remove(pm); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(pm, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := newStore(t, f.dir, f.ring).Inspect(); got.State != "invalid" {
		t.Fatalf("Inspect() = %+v, want invalid for a directory asset", got)
	}
}

// A reader gets the verified version, not whatever is on disk later: the handle is pinned
// at verification time and served through ReadAt.
func TestReaderGetsVerifiedVersion(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	if got := s.Inspect(); got.State != "ready" {
		t.Fatalf("Inspect() = %+v, want ready", got)
	}
	reader, _, err := s.OpenPMTiles()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	// Same-size, same-mtime rewrite: the stamp cannot notice, but the reader is served the
	// private snapshot made during verification, so it still sees the verified bytes.
	pmPath := filepath.Join(f.dir, "basemap.pmtiles")
	info, _ := os.Stat(pmPath)
	tampered := make([]byte, info.Size())
	for i := range tampered {
		tampered[i] = 'x'
	}
	mustWrite(t, pmPath, tampered)
	_ = os.Chtimes(pmPath, info.ModTime(), info.ModTime())
	got := make([]byte, info.Size())
	if _, err := reader.Read(got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "synthetic-pmtiles-bytes" {
		t.Fatalf("reader served %q, want the verified bytes", got)
	}
}

// Concurrent loads must always pair one stamp with its own verification: every reader
// either sees ready with verified bytes, or a clean invalid, never a mismatch.
func TestConcurrentLoadsStayConsistent(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if st := s.Inspect(); st.State != "ready" {
				errs <- fmt.Errorf("Inspect() = %+v", st)
				return
			}
			style, err := s.ReadStyle()
			if err != nil {
				errs <- err
				return
			}
			if string(style) != string(f.styleJSON) {
				errs <- fmt.Errorf("style = %q", style)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// snapshotNames lists the store's private snapshot files, so a test can assert cleanup
// without touching files the store does not own.
func snapshotNames(t *testing.T, s *Store) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for snap := range s.snapshots {
		names = append(names, snap.file.Name())
	}
	return names
}

// An active reader keeps its verified snapshot intact when the package is replaced and
// when the store is closed; a new reader gets the new version; the old snapshot file is
// removed once its last reader is released.
func TestReaderLifetimeAcrossReplacementAndClose(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	if got := s.Inspect(); got.State != "ready" {
		t.Fatalf("Inspect() = %+v, want ready", got)
	}
	old, _, err := s.OpenPMTiles()
	if err != nil {
		t.Fatal(err)
	}
	oldNames := snapshotNames(t, s)
	if len(oldNames) != 1 {
		t.Fatalf("snapshots = %v, want 1", oldNames)
	}

	// Replace the package with a different verified version.
	replacement := []byte("second-version-pmtiles")
	mustWrite(t, filepath.Join(f.dir, "basemap.pmtiles"), replacement)
	f.manifest.PMTilesSHA256 = shaHex(replacement)
	f.resign(t)

	// The old reader still sees the version it opened.
	buf := make([]byte, len("synthetic-pmtiles-bytes"))
	if _, err := old.Read(buf); err != nil || string(buf) != "synthetic-pmtiles-bytes" {
		t.Fatalf("old reader = %q, %v; want the version it opened", buf, err)
	}
	// A new reader gets the new version.
	fresh, _, err := s.OpenPMTiles()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(replacement))
	if _, err := fresh.Read(got); err != nil || string(got) != string(replacement) {
		t.Fatalf("new reader = %q, %v; want the replacement", got, err)
	}
	newNames := snapshotNames(t, s)
	if len(newNames) != 2 {
		t.Fatalf("snapshots = %v, want the old one held and the new one", newNames)
	}
	// The old file is still on disk while its reader is open.
	if _, err := os.Stat(oldNames[0]); err != nil {
		t.Fatalf("old snapshot removed while a reader holds it: %v", err)
	}

	// Closing the store releases the store's own handle but not the reader's.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldNames[0]); err != nil {
		t.Fatalf("old snapshot removed on Close despite an open reader: %v", err)
	}
	if _, err := old.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Read(buf); err != nil || string(buf) != "synthetic-pmtiles-bytes" {
		t.Fatalf("reader after Close = %q, %v", buf, err)
	}

	// Releasing the readers removes the files.
	if err := fresh.Close(); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range oldNames {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("snapshot %s not removed after its last reader: %v", name, err)
		}
	}
	// A second Close is a no-op, not an error.
	if err := s.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	// After Close the store refuses new readers without panicking.
	if _, _, err := s.OpenPMTiles(); err == nil {
		t.Fatal("OpenPMTiles() after Close must fail")
	}
}

// Concurrent readers and a concurrent Close/Inspect must not race or serve mismatched
// bytes. Run with -race when the toolchain has cgo.
func TestConcurrentReadersAndClose(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rd, _, err := s.OpenPMTiles()
			if err != nil {
				errs <- err
				return
			}
			defer rd.Close()
			buf := make([]byte, 4)
			if _, err := rd.Read(buf); err != nil {
				errs <- err
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Inspect() }()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// A source may carry inline GeoJSON in "data". A URL string inside it is a reference
// too, so it must pass the same allowlist (a feature property pointing at an external
// URL would otherwise be shipped to the browser unchecked).
func TestStyleSourceDataURLValidated(t *testing.T) {
	bad := []string{
		`{"version":8,"sources":{"b":{"type":"geojson","data":{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"image":"https://evil.example/x.png"},"geometry":{"type":"Point","coordinates":[0,0]}}]}}}}`,
		`{"version":8,"sources":{"b":{"type":"geojson","data":{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"image":"//evil.example/x.png"},"geometry":null}]}}}}`,
		`{"version":8,"sources":{"b":{"type":"geojson","data":{"type":"Feature","properties":{"href":"/etc/passwd"},"geometry":null}}}}`,
	}
	for i, style := range bad {
		raw := []byte(style)
		if err := validateStyleURLs(raw); err == nil {
			t.Errorf("case %d: validateStyleURLs accepted an external reference in source data", i)
		}
	}
	good := []byte(`{"version":8,"sources":{"b":{"type":"geojson","data":{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"image":"/v1/maps/icons/pin.png","rotate":"45"},"geometry":null}]}}}}`)
	if err := validateStyleURLs(good); err != nil {
		t.Fatalf("validateStyleURLs(local reference) = %v, want ok", err)
	}
}

// A source may also carry "data" as a URL string (a remote GeoJSON pointer in MapLibre).
// That is a reference like any other and must pass the same allowlist; it must never be
// fetched by the browser from outside the installation.
func TestStyleSourceDataStringAllowlisted(t *testing.T) {
	bad := []string{
		`{"version":8,"sources":{"b":{"type":"geojson","data":"https://evil.example/data.geojson"}}}`,
		`{"version":8,"sources":{"b":{"type":"geojson","data":"//evil.example/data.geojson"}}}`,
		`{"version":8,"sources":{"b":{"type":"geojson","data":"/etc/passwd"}}}`,
		`{"version":8,"sources":{"b":{"type":"geojson","data":"/v1/devices"}}}`,
	}
	for i, style := range bad {
		if err := validateStyleURLs([]byte(style)); err == nil {
			t.Errorf("case %d: a source data string bypassed the allowlist", i)
		}
	}
	good := []byte(`{"version":8,"sources":{"b":{"type":"geojson","data":"/v1/maps/geojson/sites.geojson"}}}`)
	if err := validateStyleURLs(good); err != nil {
		t.Fatalf("local data reference refused: %v", err)
	}
}

// A slow verification (the national archive on a slow disk) must never hold a caller:
// Inspect answers "verifying" within the grace, other reads stay responsive, and the
// background result lands as ready without a second hash.
func TestSlowVerificationAnswersVerifyingThenReady(t *testing.T) {
	old := verifyGrace
	verifyGrace = 20 * time.Millisecond
	t.Cleanup(func() { verifyGrace = old })

	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	release := make(chan struct{})
	var runs int32
	s.beforeSnapshot = func() { atomic.AddInt32(&runs, 1); <-release }

	s.Warm()
	for i := 0; i < 3; i++ {
		if got := s.Inspect(); got.State != StateVerifying {
			t.Fatalf("Inspect() during verification = %+v, want verifying", got)
		}
	}
	if _, _, err := s.OpenPMTiles(); err == nil {
		t.Fatal("OpenPMTiles must refuse while verifying")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for s.Inspect().State != StateReady {
		if time.Now().After(deadline) {
			t.Fatalf("never became ready: %+v", s.Inspect())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := atomic.LoadInt32(&runs); n != 1 {
		t.Fatalf("verification ran %d times, want 1", n)
	}
}

func waitFinal(t *testing.T, s *Store) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st := s.Inspect(); st.State != StateVerifying {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatal("still verifying: no final state")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A verification that never returns must end as invalid with a readable reason.
func TestVerifyTimeoutBecomesInvalid(t *testing.T) {
	oldG, oldT := verifyGrace, verifyTimeout
	verifyGrace, verifyTimeout = 10*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { verifyGrace, verifyTimeout = oldG, oldT })
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	s.beforeSnapshot = func() { <-block }
	s.Warm()
	st := waitFinal(t, s)
	if st.State != StateInvalid || st.Reason != "map package verification timed out" {
		t.Fatalf("got %+v", st)
	}
}

func TestVerifyPanicBecomesInvalid(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	s.beforeSnapshot = func() { panic("boom") }
	s.Warm()
	if st := waitFinal(t, s); st.State != StateInvalid {
		t.Fatalf("got %+v", st)
	}
}

// A failure while copying (cache dir unusable) is a final invalid state, not "verifying".
func TestSnapshotCopyErrorBecomesInvalid(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	blocker := filepath.Join(t.TempDir(), "file")
	mustWrite(t, blocker, []byte("x"))
	s.cacheDir = filepath.Join(blocker, "cache") // a path under a regular file
	s.Warm()
	if st := waitFinal(t, s); st.State != StateInvalid {
		t.Fatalf("got %+v", st)
	}
}

func TestNotEnoughFreeSpace(t *testing.T) {
	old := freeSpaceFn
	freeSpaceFn = func(string) (uint64, bool) { return 1, true }
	t.Cleanup(func() { freeSpaceFn = old })
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	s.Warm()
	st := waitFinal(t, s)
	if st.State != StateInvalid || st.Reason != "not enough free disk space to verify the map package" {
		t.Fatalf("got %+v", st)
	}
}

// The snapshot lives under the cache dir, stale snapshots are removed at start, and the
// progress counters are final afterwards.
func TestCacheDirAndStaleCleanup(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	cache := filepath.Join(t.TempDir(), "maps-cache")
	mustWrite(t, filepath.Join(cache, snapshotPrefix+"old.pmtiles"), []byte("stale"))
	s.UseCacheDir(cache)
	if m, _ := filepath.Glob(filepath.Join(cache, snapshotPrefix+"*")); len(m) != 0 {
		t.Fatalf("stale snapshot kept: %v", m)
	}
	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("got %+v", st)
	}
	if m, _ := filepath.Glob(filepath.Join(cache, snapshotPrefix+"*")); len(m) != 1 {
		t.Fatalf("snapshot not under cache dir: %v", m)
	}
	if s.progDone.Load() != s.progTotal.Load() || s.progTotal.Load() == 0 {
		t.Fatalf("progress %d/%d", s.progDone.Load(), s.progTotal.Load())
	}
}

func TestMissingAssetReportsIncompleteInvalid(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.dir, "basemap.pmtiles")); err != nil {
		t.Fatal(err)
	}
	s := newStore(t, f.dir, f.ring)
	st := s.Inspect()
	if st.State != StateInvalid || st.Reason != "map package is incomplete" {
		t.Fatalf("Inspect() = %+v, want invalid/incomplete", st)
	}
}

func TestTransientFailureRetriesAfterBackoff(t *testing.T) {
	oldG, oldT := verifyGrace, verifyTimeout
	verifyGrace, verifyTimeout = 10*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() { verifyGrace, verifyTimeout = oldG, oldT })

	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	cur := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.nowFn = func() time.Time { return cur }

	var attempt atomic.Int32
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	s.beforeSnapshot = func() {
		if attempt.Add(1) == 1 {
			<-block
		}
	}

	s.Warm()
	st := waitFinal(t, s)
	if st.State != StateInvalid || st.Reason != "map package verification timed out" {
		t.Fatalf("first attempt = %+v", st)
	}
	// Before backoff elapses, Inspect stays invalid and does not re-verify.
	cur = cur.Add(retryBackoffs[0] - time.Second)
	if st2 := s.Inspect(); st2.State != StateInvalid {
		t.Fatalf("before backoff = %+v, want invalid", st2)
	}
	if n := attempt.Load(); n != 1 {
		t.Fatalf("attempts before backoff = %d, want 1", n)
	}

	// Once backoff elapses, the next Inspect triggers a retry and recovers.
	cur = cur.Add(2 * time.Second)
	st3 := waitFinal(t, s)
	if st3.State != StateReady {
		t.Fatalf("after backoff = %+v, want ready", st3)
	}
	if n := attempt.Load(); n != 2 {
		t.Fatalf("attempts after backoff = %d, want 2", n)
	}
}

func TestPermanentFailureDoesNotAutoRetryButReverifyWorks(t *testing.T) {
	f := newFixture(t)
	pmPath := filepath.Join(f.dir, "basemap.pmtiles")
	orig, err := os.ReadFile(pmPath)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, pmPath, []byte("corrupt"))

	s := newStore(t, f.dir, f.ring)
	cur := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.nowFn = func() time.Time { return cur }

	var runs atomic.Int32
	s.beforeSnapshot = func() { runs.Add(1) }

	if st := s.Inspect(); st.State != StateInvalid {
		t.Fatalf("Inspect() = %+v, want invalid", st)
	}
	cur = cur.Add(2 * time.Hour)
	if st := s.Inspect(); st.State != StateInvalid {
		t.Fatalf("after 2h = %+v, want invalid", st)
	}
	if runs.Load() != 1 {
		t.Fatalf("permanent failure auto-retried: runs=%d", runs.Load())
	}

	// Repair the file and keep same mtime? Or call Reverify() explicitly after fixing.
	mustWrite(t, pmPath, orig)
	st := s.Reverify()
	if st.State == StateVerifying {
		st = waitFinal(t, s)
	}
	if st.State != StateReady {
		t.Fatalf("Reverify() = %+v, want ready", st)
	}
}

func newMultiGlyphFixture(t *testing.T, glyphCount int, pmtilesBytes []byte) *fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	style := []byte(`{"version":8,"sources":{"basemap":{"type":"vector","url":"pmtiles:///v1/maps/tiles.pmtiles"}},"glyphs":"/v1/maps/glyphs/{fontstack}/{range}.pbf"}`)
	mustWrite(t, filepath.Join(dir, "basemap.pmtiles"), pmtilesBytes)
	mustWrite(t, filepath.Join(dir, "style.json"), style)

	glyphs := make(map[string]string, glyphCount)
	fonts := []string{"Noto Sans Regular", "Noto Sans Bold", "Noto Sans Italic"}
	for i := 0; i < glyphCount; i++ {
		font := fonts[i%len(fonts)]
		lo := (i / len(fonts)) * 256
		rel := fmt.Sprintf("%s/%d-%d.pbf", font, lo, lo+255)
		data := []byte(fmt.Sprintf("glyph-%d", i))
		mustWrite(t, filepath.Join(dir, "glyphs", filepath.FromSlash(rel)), data)
		glyphs[rel] = shaHex(data)
	}
	m := Manifest{
		FormatVersion: 1,
		ID:            "id-basemap-test",
		Version:       "2026.12.16-z15",
		Attribution:   "© OpenStreetMap contributors",
		License:       "ODbL-1.0",
		MinZoom:       3,
		MaxZoom:       14,
		HasBuildings:  true,
		PMTilesFile:   "basemap.pmtiles",
		PMTilesSHA256: shaHex(pmtilesBytes),
		StyleFile:     "style.json",
		StyleSHA256:   shaHex(style),
		GlyphsDir:     "glyphs",
		Glyphs:        glyphs,
	}
	f := &fixture{dir: dir, manifest: m, ring: license.KeyRing{"m1": pub}, priv: priv, styleJSON: style}
	f.resign(t)
	return f
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// Regression test for the infinite re-verification loop: 768 glyphs and repeated
// directory-mtime touches must not change the stamp or trigger a second verification
// across 20+ consecutive Inspect calls.
func TestTwentyInspectsWithManyGlyphsVerifyOnce(t *testing.T) {
	f := newMultiGlyphFixture(t, 768, []byte("synthetic-pmtiles-bytes-768"))
	logs := captureLogs(t)
	s := newStore(t, f.dir, f.ring)
	s.UseCacheDir(t.TempDir())

	var runs atomic.Int32
	s.beforeSnapshot = func() { runs.Add(1) }

	s.Warm()
	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("initial state = %+v, want ready", st)
	}
	for i := 0; i < 20; i++ {
		if st := s.Inspect(); st.State != StateReady {
			t.Fatalf("Inspect #%d = %+v, want ready", i+1, st)
		}
	}
	// Touching directory mtimes (e.g. reads/scans on NTFS or ext4) must not churn the stamp.
	future := time.Now().Add(5 * time.Minute)
	_ = os.Chtimes(filepath.Join(f.dir, "glyphs"), future, future)
	_ = os.Chtimes(f.dir, future, future)
	for i := 0; i < 5; i++ {
		if st := s.Inspect(); st.State != StateReady {
			t.Fatalf("post-chtimes Inspect #%d = %+v, want ready", i+1, st)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("verification ran %d times across 25 Inspect calls, want 1", got)
	}
	logText := logs.String()
	if n := strings.Count(logText, "map package verification started"); n != 1 {
		t.Fatalf("started log count = %d, want 1\nlogs:\n%s", n, logText)
	}
	if strings.Contains(logText, "map package verification restarting") {
		t.Fatalf("unexpected restart log:\n%s", logText)
	}
}

// Concurrent Inspect/Warm callers while a verification is active must join it rather than
// launching a second verification.
func TestNoConcurrentVerifications(t *testing.T) {
	oldG := verifyGrace
	verifyGrace = 10 * time.Millisecond
	t.Cleanup(func() { verifyGrace = oldG })

	f := newMultiGlyphFixture(t, 64, []byte("synthetic-pmtiles-concurrent"))
	s := newStore(t, f.dir, f.ring)
	s.UseCacheDir(t.TempDir())

	entered := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32
	s.beforeSnapshot = func() {
		if runs.Add(1) == 1 {
			close(entered)
			<-release
		}
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.Warm()
	}()
	<-entered

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := s.Inspect()
			if st.State != StateVerifying && st.State != StateReady {
				t.Errorf("concurrent Inspect = %+v", st)
			}
		}()
	}
	close(release)
	wg.Wait()

	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("final state = %+v, want ready", st)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("concurrent verification count = %d, want 1", got)
	}
}

// When the package stamp genuinely changes (e.g. style/manifest update), re-verification
// runs once and logs the restart reason and old/new stamp digests without leaking paths.
func TestStampChangedRestartsAndLogsReason(t *testing.T) {
	f := newFixture(t)
	logs := captureLogs(t)
	s := newStore(t, f.dir, f.ring)
	s.UseCacheDir(t.TempDir())

	var runs atomic.Int32
	s.beforeSnapshot = func() { runs.Add(1) }

	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("initial = %+v", st)
	}

	newStyle := []byte(`{"version":8,"name":"updated","sources":{"basemap":{"type":"vector","url":"pmtiles:///v1/maps/tiles.pmtiles"}},"glyphs":"/v1/maps/glyphs/{fontstack}/{range}.pbf"}`)
	mustWrite(t, filepath.Join(f.dir, "style.json"), newStyle)
	f.manifest.StyleSHA256 = shaHex(newStyle)
	f.manifest.Version = "2026.12.2"
	f.resign(t)

	if st := waitFinal(t, s); st.State != StateReady || st.Version != "2026.12.2" {
		t.Fatalf("updated = %+v", st)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs = %d, want 2", got)
	}
	logText := logs.String()
	for _, want := range []string{"map package verification restarting", "reason=stamp_changed", "old_stamp=", "new_stamp=", "changed="} {
		if !strings.Contains(logText, want) {
			t.Fatalf("missing %q in logs:\n%s", want, logText)
		}
	}
	for _, line := range strings.Split(logText, "\n") {
		if strings.Contains(line, "restarting") && strings.Contains(line, f.dir) {
			t.Fatalf("restart log leaked directory path: %s", line)
		}
	}
}

// OpenPMTiles must refuse to serve a snapshot whose size no longer matches the verified
// source archive, and trigger clean re-verification on the next load.
func TestOpenPMTilesRejectsTruncatedSnapshot(t *testing.T) {
	f := newFixture(t)
	s := newStore(t, f.dir, f.ring)
	s.UseCacheDir(t.TempDir())

	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("initial = %+v", st)
	}
	s.mu.Lock()
	if s.current == nil {
		s.mu.Unlock()
		t.Fatal("expected active snapshot")
	}
	s.current.size += 128
	s.mu.Unlock()

	if _, _, err := s.OpenPMTiles(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("OpenPMTiles() = %v, want ErrNotReady", err)
	}
	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("recovered Inspect = %+v, want ready", st)
	}
	r, info, err := s.OpenPMTiles()
	if err != nil {
		t.Fatalf("recovered OpenPMTiles() = %v", err)
	}
	_ = r.Close()
	if info.Size() != int64(len("synthetic-pmtiles-bytes")) {
		t.Fatalf("recovered size = %d", info.Size())
	}
}
