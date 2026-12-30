//go:build !windows

package updater

import (
	"errors"
	"fmt"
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

// shareWithService gives the data dir's group read access to one root folder under it, without
// changing who owns it: root restores from these files, so the service must not write them.
// Only what root owns is touched and a symlink is never followed.
func shareWithService(dataDir, name string) error {
	if os.Geteuid() != 0 || dataDir == "" {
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
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	share := func(r *os.Root, p string, info fs.FileInfo) error {
		st, ok := info.Sys().(*syscall.Stat_t)
		mode := fs.FileMode(0o750)
		if !info.IsDir() {
			mode = 0o640
		}
		if !ok || st.Uid != 0 || !(info.IsDir() || info.Mode().IsRegular() && st.Nlink == 1) {
			return nil
		}
		if err := r.Lchown(p, -1, int(owner.Gid)); err != nil {
			return err
		}
		return r.Chmod(p, mode)
	}
	top, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !top.IsDir() {
		return nil
	}
	if err != nil {
		return err
	}
	if err := share(root, name, top); err != nil {
		return err
	}
	tree, err := root.OpenRoot(name)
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
		return share(tree, p, info)
	})
}

// claimDir makes dir the updater's own. The service owns the folder above it, so what is there
// may not be what the updater made.
func claimDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if ownedByUpdater(dir) {
		return nil
	}
	return os.Lchown(dir, os.Geteuid(), -1)
}

// ownedByUpdater reports a real file or folder that the updater's account owns.
func ownedByUpdater(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
