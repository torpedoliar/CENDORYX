// Package agentapk holds the one agent APK an installation provisions factory-reset devices
// with (pilot plan Task 4). The instance admin uploads it in the dashboard; the server reads
// its package, version and signing certificate (apkinfo), keeps the bytes in the data dir and
// serves them to the setup wizard at /agent/cendoryx-agent.apk. Enrollment tokens then carry
// the download URL and the signature checksum, so nobody computes a checksum by hand.
package agentapk

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// FileName is the served file inside the directory.
const FileName = "cendoryx-agent.apk"

const metaName = "current.json"

// Meta describes the current agent APK.
type Meta struct {
	Package           string    `json:"package"`
	VersionCode       int64     `json:"version_code"`
	VersionName       string    `json:"version_name"`
	SHA256            string    `json:"sha256"`
	SizeBytes         int64     `json:"size_bytes"`
	SignatureChecksum string    `json:"signature_checksum"`
	SignatureScheme   int       `json:"signature_scheme"`
	UploadedAt        time.Time `json:"uploaded_at"`
	UploadedBy        string    `json:"uploaded_by"`
}

// Store is the directory holding the APK and its metadata.
type Store struct {
	dir string
	mu  sync.RWMutex
	cur *Meta
}

// Open reads the directory, creating it when missing.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("agentapk: no directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("agentapk: %w", err)
	}
	s := &Store{dir: dir}
	raw, err := os.ReadFile(filepath.Join(dir, metaName))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("agentapk: %w", err)
	}
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("agentapk: %s is damaged: %w", metaName, err)
	}
	if _, err := os.Stat(s.Path()); err != nil {
		return nil, fmt.Errorf("agentapk: metadata without the APK: %w", err)
	}
	s.cur = &m
	return s, nil
}

// Dir is where uploads are staged (same filesystem, so the final rename is atomic).
func (s *Store) Dir() string { return s.dir }

// Path is the served APK.
func (s *Store) Path() string { return filepath.Join(s.dir, FileName) }

// Current returns the metadata of the served APK.
func (s *Store) Current() (Meta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur == nil {
		return Meta{}, false
	}
	return *s.cur, true
}

// Replace moves a verified upload into place and records its metadata. The old APK keeps
// being served until the rename, so a download in flight finishes with consistent bytes
// (Windows refuses the rename while the old file is open; the caller retries later).
func (s *Store) Replace(staged string, m Meta) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(staged, s.Path()); err != nil {
		return fmt.Errorf("agentapk: %w", err)
	}
	tmp := filepath.Join(s.dir, metaName+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("agentapk: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, metaName)); err != nil {
		return fmt.Errorf("agentapk: %w", err)
	}
	s.cur = &m
	return nil
}
