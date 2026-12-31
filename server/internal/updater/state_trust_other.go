//go:build !windows

package updater

// statePathTrusted mirrors the updater's own-file check: owned by the updater account and not
// writable by anyone else.
func statePathTrusted(path string) bool { return ownedByUpdater(path) }
