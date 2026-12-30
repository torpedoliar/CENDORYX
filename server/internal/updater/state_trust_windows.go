//go:build windows

package updater

import (
	"os"

	"golang.org/x/sys/windows"
)

// statePathTrusted reports that path is a plain file or folder (not a link or junction) whose
// owner is SYSTEM or Administrators. The state folder holds a copy of the secret config, so a
// path an ordinary account owns or can redirect is refused.
func statePathTrusted(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	for _, t := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		sid, serr := windows.CreateWellKnownSid(t)
		if serr == nil && owner.Equals(sid) {
			return true
		}
	}
	return false
}
