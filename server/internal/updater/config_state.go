package updater

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/config"
)

// canClaimState is true on Windows, where the updater runs as SYSTEM and the state folder is
// its own; on Linux the config copy would just duplicate what root already guards.
var canClaimState = runtime.GOOS == "windows"

// readConfigVals reads the updater config. A live file that cannot be read (zero-filled by a
// power cut) is restored from the valid copy kept beside the state first. A healthy live file is
// never rewritten; a copy that is a link or not owned by SYSTEM/Administrators is not used.
func readConfigVals(path string) (map[string]string, error) {
	vals, err := config.ReadBootstrapFile(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return vals, err
	}
	state := stateDirForEnv()
	copyPath := ""
	if state != "" {
		copyPath = filepath.Join(state, validConfigName)
	}
	if copyPath == "" || restoreConfigCopy(path, copyPath) != nil {
		return nil, err
	}
	return config.ReadBootstrapFile(path)
}

// keepConfigCopy saves this start's valid config as the copy future starts restore from, and
// reports a failed write. Only started when this process is allowed to own the state folder
// (Windows SYSTEM/Administrators, Linux root); everyone else keeps reading the live config.
func keepConfigCopy(path string) error {
	state := stateDirForEnv()
	if state == "" || path == "" || !statePathTrusted(filepath.Dir(path)) && !canClaimState {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 || strings.ContainsRune(string(raw), 0) {
		return nil
	}
	if err := writeValidConfigCopy(state, raw); err != nil {
		return err
	}
	return nil
}
