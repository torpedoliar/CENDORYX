package httpapi

import "syscall"

// exitCodeSet returns the exit code of a process that has already called ExitProcess, even
// though it still exists.
func exitCodeSet(pid int) (int, bool) {
	const queryLimitedInformation, stillActive = 0x1000, 259
	h, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil || code == stillActive {
		return 0, false
	}
	return int(code), true
}
