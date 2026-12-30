//go:build !windows

package updater

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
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
	// A folder others can write is claimDir's to handle: tidying its mode would make it look trusted.
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!top.IsDir() || top.Mode().Perm()&0o022 != 0) {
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

// claimDir makes dir the updater's own and closed to everyone else's writes. The service owns
// the folder above it, so it may have made dir itself or left it writable: whatever is inside
// then is moved aside, never trusted.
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
	// Owner and mode are set on the open folder, so a swapped symlink cannot redirect them.
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(os.Geteuid(), -1); err != nil {
		return err
	}
	if err := f.Chmod(0o750); err != nil {
		return err
	}
	claimed, err := f.Stat()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if now, err := root.Stat("."); err != nil || !os.SameFile(claimed, now) {
		return fmt.Errorf("%s changed while it was taken over", dir)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) == 0 {
		return err
	}
	aside := fmt.Sprintf("untrusted-%d", time.Now().UnixNano())
	if err := root.Mkdir(aside, 0o750); err != nil {
		return err
	}
	for _, e := range entries {
		if err := root.Rename(e.Name(), aside+"/"+e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// ownedByUpdater reports a real file or folder that only the updater's account can write.
func ownedByUpdater(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !(info.IsDir() || info.Mode().IsRegular()) || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
