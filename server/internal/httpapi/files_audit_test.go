package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

func uploadRequest(t *testing.T, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "config.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/files", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// ADR 0025: an upload whose audit row cannot be written fails closed — the admin gets an
// error and the bytes it stored are not left servable without an audit trail.
func TestFileUploadFailsClosedWithoutAudit(t *testing.T) {
	dir := t.TempDir()
	content := []byte(`{"scanner":"on"}`)
	sum := sha256.Sum256(content)
	final := filepath.Join(dir, "files", "tenant-1", hex.EncodeToString(sum[:])+".bin")
	session := store.Session{TenantID: "tenant-1", Email: "admin@example.com", AdminID: "admin-1"}

	au := &fakeAudit{recordErr: errors.New("audit insert failed")}
	rec := httptest.NewRecorder()
	handleUploadFile(rec, uploadRequest(t, content), Options{Audit: au, APKDir: dir}, session)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("upload with failing audit = %d, want 500", rec.Code)
	}
	if _, err := os.Stat(final); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unaudited bytes were left on disk: %v", err)
	}

	au.recordErr = nil
	rec = httptest.NewRecorder()
	handleUploadFile(rec, uploadRequest(t, content), Options{Audit: au, APKDir: dir}, session)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload with working audit = %d %s, want 201", rec.Code, rec.Body)
	}
	if len(au.recorded) != 1 || au.recorded[0] != "file.upload" {
		t.Fatalf("audit actions = %v, want [file.upload]", au.recorded)
	}
	if _, err := os.Stat(final); err != nil {
		t.Fatalf("audited upload missing on disk: %v", err)
	}
}
