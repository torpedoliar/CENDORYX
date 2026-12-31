package updater

import (
	"os"
	"path/filepath"
)

// writeFileDurable writes a file so that a power cut leaves either the old bytes or the new
// ones, never an empty or half-filled file: a temporary file on the same volume, flushed to
// disk, then replacing the name. NTFS reports a file's new length before its data reaches the
// disk when a plain write is cut, which is how zero-filled json files happened in the VM test.
func writeFileDurable(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = replaceFile(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}
