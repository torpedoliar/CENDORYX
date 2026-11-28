package licenseserver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A transient sharing violation must be recognised as retryable, and a genuine permission
// error must not be: retrying the wrong shape would turn a permanent failure into a hang.
func TestIsSharingViolation(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"Access is denied.", true},
		{"The process cannot access the file because it is being used by another process.", true},
		{"The system cannot find the path specified.", false},
		{"permission denied", false},
	}
	for _, tc := range cases {
		err := &os.PathError{Op: "rename", Path: "x", Err: errors.New(tc.msg)}
		if got := isSharingViolation(err); got != tc.want {
			t.Errorf("isSharingViolation(%q) = %t, want %t", tc.msg, got, tc.want)
		}
	}
	if isSharingViolation(errors.New("Access is denied.")) {
		t.Error("a non-PathError must not be treated as a sharing violation")
	}
}

// The happy path still moves the directory, and a missing source still reports its error.
func TestRenameWithRetryMovesTheDirectory(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, ".staging-x")
	dst := filepath.Join(dir, "product", "0.2.0")
	if err := os.MkdirAll(src, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.apk"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := renameWithRetry(src, dst); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.apk")); err != nil {
		t.Fatalf("file did not move: %v", err)
	}
	if err := renameWithRetry(filepath.Join(dir, "missing"), dst); err == nil {
		t.Fatal("renaming a missing directory must fail")
	} else if runtime.GOOS != "windows" && !os.IsNotExist(err) {
		t.Fatalf("unexpected error shape: %v", err)
	}
}
