//go:build windows

package mappack

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Verifies on Windows NTFS that:
//  1. After Inspect() reaches StateReady, os.ReadDir immediately reports the full snapshot
//     byte size (never 0 byte due to an unclosed O_RDWR handle).
//  2. Range (0-16383 and mid-archive) and HEAD responses match the source bytes.
//  3. Re-opened snapshot uses FILE_SHARE_DELETE so unlinking while a Reader is pinned
//     does not truncate or break the pinned Reader, and cleanup finishes on Close.
func TestWindowsSnapshotDirEntrySizeAndPinSurvival(t *testing.T) {
	const total = 16 * 1024 * 1024 // 16 MiB
	src := make([]byte, total)
	copy(src, "PMTiles\x03")
	for i := 8; i < len(src); i += 4096 {
		src[i] = byte(i >> 12)
		src[i+1] = byte(i >> 20)
	}
	midStart := total / 2
	copy(src[midStart:midStart+16], "MID-ARCHIVE-MARK")

	f := newMultiGlyphFixture(t, 768, src)
	cacheDir := t.TempDir()
	s := newStore(t, f.dir, f.ring)
	s.UseCacheDir(cacheDir)
	s.Warm()
	if st := waitFinal(t, s); st.State != StateReady {
		t.Fatalf("Inspect() = %+v, want ready", st)
	}

	// DirEntry.Info() uses FindFirstFile directory metadata (what Get-ChildItem reports);
	// before the fix this reported 0 byte until the handle was closed or explicitly stat'd.
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("cacheDir entries = %d, want 1", len(entries))
	}
	deInfo, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}
	if deInfo.Size() != total {
		t.Fatalf("DirEntry.Info().Size() = %d, want %d (Windows 0-byte directory metadata bug)", deInfo.Size(), total)
	}

	r, info, err := s.OpenPMTiles()
	if err != nil {
		t.Fatalf("OpenPMTiles() = %v", err)
	}
	if info.Size() != total {
		_ = r.Close()
		t.Fatalf("OpenPMTiles size = %d, want %d", info.Size(), total)
	}

	checkRange := func(rangeHdr string, start, end int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/maps/tiles.pmtiles", nil)
		req.Header.Set("Range", rangeHdr)
		rec := httptest.NewRecorder()
		http.ServeContent(rec, req, "tiles.pmtiles", info.ModTime(), r)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("%s status = %d, want 206", rangeHdr, rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), src[start:end+1]) {
			t.Fatalf("%s body mismatch", rangeHdr)
		}
	}
	checkRange("bytes=0-16383", 0, 16383)
	checkRange("bytes=8388608-8404991", midStart, midStart+16383)

	// HEAD must advertise full Content-Length and Accept-Ranges: bytes.
	headReq := httptest.NewRequest(http.MethodHead, "/v1/maps/tiles.pmtiles", nil)
	headRec := httptest.NewRecorder()
	http.ServeContent(headRec, headReq, "tiles.pmtiles", info.ModTime(), r)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("HEAD = %d Accept-Ranges=%q", headRec.Code, headRec.Header().Get("Accept-Ranges"))
	}

	// Unlinking the snapshot path while r is pinned must succeed (FILE_SHARE_DELETE) and
	// must NOT truncate or break reads on the pinned Reader.
	snapPath := filepath.Join(cacheDir, entries[0].Name())
	if err := os.Remove(snapPath); err != nil {
		_ = r.Close()
		t.Fatalf("os.Remove while pinned (FILE_SHARE_DELETE) = %v", err)
	}
	buf := make([]byte, 16)
	if _, err := r.Seek(int64(midStart), io.SeekStart); err != nil {
		_ = r.Close()
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, buf); err != nil || !bytes.Equal(buf, []byte("MID-ARCHIVE-MARK")) {
		_ = r.Close()
		t.Fatalf("read from pinned reader after unlink = %q, %v", buf, err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("reader.Close() = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("store.Close() = %v", err)
	}
	leftover, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftover) != 0 {
		t.Fatalf("cacheDir still has %d entries after Close", len(leftover))
	}
}
