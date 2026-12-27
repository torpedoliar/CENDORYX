package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

const downloadTestRelease = "00000000-0000-0000-0000-0000000000b1"

// downloadServer serves the same bytes as a push file and as a catalog APK.
func downloadServer(t *testing.T, content []byte) (h http.Handler, sha string, paths []string) {
	t.Helper()
	dir := t.TempDir()
	tenant := "00000000-0000-0000-0000-000000000011"
	sum := sha256.Sum256(content)
	sha = hex.EncodeToString(sum[:])
	for _, p := range []string{filepath.Join(dir, "files", tenant, sha+".bin"), filepath.Join(dir, tenant, "stored.apk")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fs := &fakeAppStore{releases: []store.APKRelease{{
		ID: downloadTestRelease, TenantID: tenant, Package: "com.example.app", VersionCode: 7,
		SHA256: sha, SizeBytes: int64(len(content)), StoredName: "stored.apk",
	}}}
	h, _ = appsServer(t, "owner", fs, dir)
	return h, sha, []string{"/v1/agent/files/" + sha, "/v1/agent/apps/" + downloadTestRelease + "/apk"}
}

func TestAgentDownloadsResumeWithRange(t *testing.T) {
	content := []byte("0123456789abcdef")
	h, sha, paths := downloadServer(t, content)
	for _, path := range paths {
		get := func(token string, header map[string]string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			for k, v := range header {
				req.Header.Set(k, v)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			return rr
		}
		full := get("raw-token", nil)
		if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), content) || full.Header().Get("Content-Length") != "16" {
			t.Fatalf("%s full: %d %q", path, full.Code, full.Body.String())
		}
		etag := full.Header().Get("ETag")
		part := get("raw-token", map[string]string{"Range": "bytes=10-", "If-Range": etag})
		if part.Code != http.StatusPartialContent || part.Body.String() != "abcdef" ||
			part.Header().Get("Content-Range") != "bytes 10-15/16" || part.Header().Get("X-Cendoryx-Sha256") != sha {
			t.Fatalf("%s resume: %d %q %v", path, part.Code, part.Body.String(), part.Header())
		}
		// Other bytes behind the same URL: start over instead of splicing two files.
		if rr := get("raw-token", map[string]string{"Range": "bytes=10-", "If-Range": `"other"`}); rr.Code != http.StatusOK {
			t.Fatalf("%s stale If-Range: %d", path, rr.Code)
		}
		// A Range request passes the same device check.
		if rr := get("", map[string]string{"Range": "bytes=10-"}); rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated range: %d", path, rr.Code)
		}
	}
}

// realDownload runs the handler behind a real server with a short WriteTimeout; served is
// signalled when the handler returns.
func realDownload(t *testing.T, h http.Handler, path string) (resp *http.Response, served chan struct{}) {
	t.Helper()
	served = make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		h.ServeHTTP(w, r)
	}))
	srv.Config.WriteTimeout = time.Second
	srv.Start()
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer raw-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp, served
}

func TestMovingDownloadIsNotCutAndStalledOneIs(t *testing.T) {
	defer func(d time.Duration) { downloadIdleTimeout = d }(downloadIdleTimeout)
	downloadIdleTimeout = 500 * time.Millisecond
	content := bytes.Repeat([]byte("cendoryx"), 8<<20) // 64 MiB: more than the socket buffers hold
	h, _, paths := downloadServer(t, content)
	for _, path := range paths {
		// Slow but moving: takes several idle timeouts and WriteTimeouts in total.
		resp, _ := realDownload(t, h, path)
		start, got, chunk := time.Now(), 0, make([]byte, 1<<20)
		for {
			n, err := io.ReadFull(resp.Body, chunk)
			got += n
			if err == io.EOF || (err == io.ErrUnexpectedEOF && got == len(content)) {
				break
			}
			if err != nil {
				t.Fatalf("%s: cut after %d bytes and %s: %v", path, got, time.Since(start), err)
			}
			time.Sleep(40 * time.Millisecond)
		}
		if got != len(content) || time.Since(start) < 2*time.Second {
			t.Fatalf("%s: %d bytes in %s", path, got, time.Since(start))
		}

		// Stalled: the client stops reading.
		_, served := realDownload(t, h, path)
		select {
		case <-served:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: a stalled download still holds the handler", path)
		}
	}
}
