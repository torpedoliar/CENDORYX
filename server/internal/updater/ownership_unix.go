//go:build !windows

package updater

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// adoptForService hands root-owned files to the owner of dataDir, which is the account the
// server runs as. The native updater runs as root, so what it (or a pre-0.5.0 updater)
// creates there is unreadable to the server. Only the given paths are touched, modes stay
// as they are, and nothing happens unless this process is root.
func adoptForService(dataDir string, paths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(dataDir)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid == 0 {
		return nil
	}
	var errs []error
	for _, p := range paths {
		errs = append(errs, adopt(filepath.Clean(p), int(owner.Uid), int(owner.Gid)))
	}
	return errors.Join(errs...)
}

// adopt changes one file or tree. The service can write around these paths, so every step
// stays inside an os.Root and a symlink is never followed.
func adopt(path string, uid, gid int) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(path)
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := chownFromRoot(parent, name, info, uid, gid); err != nil || !info.IsDir() {
		return err
	}
	tree, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer tree.Close()
	return fs.WalkDir(tree.FS(), ".", func(p string, _ fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		info, err := tree.Lstat(p)
		if err != nil {
			return err
		}
		return chownFromRoot(tree, p, info, uid, gid)
	})
}

// chownFromRoot takes only what root owns: a directory, or a regular file with one name (a
// hard link could stand for a file somewhere else).
func chownFromRoot(root *os.Root, name string, info fs.FileInfo, uid, gid int) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || !(info.IsDir() || info.Mode().IsRegular() && st.Nlink == 1) {
		return nil
	}
	return root.Lchown(name, uid, gid)
}
