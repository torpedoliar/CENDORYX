//go:build !windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Non-Windows builds exist so the shared logic compiles and tests on any CI runner. Every
// platform action refuses honestly; nothing pretends to work.

var errUnsupportedOS = errors.New("not supported on this operating system")

type otherPlatform struct{}

func newPlatform() platform { return otherPlatform{} }

func (otherPlatform) ShowMessage(string, string) error    { return errUnsupportedOS }
func (otherPlatform) Lock() error                         { return errUnsupportedOS }
func (otherPlatform) Reboot(time.Duration, string) error  { return errUnsupportedOS }
func (otherPlatform) OSVersion() string                   { return "unsupported" }
func (otherPlatform) SystemDriveFreeBytes() (int64, bool) { return 0, false }
func isWindowsService() bool                              { return false }
func runService()                                         {}
func installService() error                               { return errUnsupportedOS }
func uninstallService() error                             { return errUnsupportedOS }
func defaultStatePath() string                            { return "agent-state.json" }

func deviceKey() string {
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(host))
	return "win:" + hex.EncodeToString(sum[:])
}

func writeSecretFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
