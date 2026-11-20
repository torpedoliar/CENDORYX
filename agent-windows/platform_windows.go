//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var (
	wtsapi32                = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSSendMessageW     = wtsapi32.NewProc("WTSSendMessageW")
	procWTSDisconnectSess   = wtsapi32.NewProc("WTSDisconnectSession")
	errNoInteractiveSession = errors.New("no user is signed in at the console")
)

const (
	wtsCurrentServer = 0
	noSession        = 0xFFFFFFFF
	mbOK             = 0x00000000
	mbIconInfo       = 0x00000040
	mbSetForeground  = 0x00010000
	mbTopmost        = 0x00040000
)

// The secret state is readable and writable by SYSTEM and Administrators only, and the
// protected DACL stops it inheriting the broad ProgramData read access for Users. (Vars,
// not consts, only so the test suite can add the unelevated test runner.)
var (
	secretDirSDDL  = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	secretFileSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
)

type winPlatform struct{}

func newPlatform() platform { return winPlatform{} }

// activeSession is the session of the user at the physical console. A service runs in
// session 0 and cannot draw on the user's desktop, so every user-facing action targets it.
func activeSession() (uint32, error) {
	id := windows.WTSGetActiveConsoleSessionId()
	if id == noSession {
		return 0, errNoInteractiveSession
	}
	return id, nil
}

// ShowMessage puts a message box on the console user's desktop (WTSSendMessage), without
// waiting for the user to close it. Success means the box was shown, not that it was read.
func (winPlatform) ShowMessage(title, text string) error {
	session, err := activeSession()
	if err != nil {
		return err
	}
	t, err := windows.UTF16FromString(title)
	if err != nil {
		return err
	}
	m, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	var response uint32
	r, _, callErr := procWTSSendMessageW.Call(
		wtsCurrentServer, uintptr(session),
		uintptr(unsafe.Pointer(&t[0])), uintptr((len(t)-1)*2),
		uintptr(unsafe.Pointer(&m[0])), uintptr((len(m)-1)*2),
		mbOK|mbIconInfo|mbSetForeground|mbTopmost, 0, uintptr(unsafe.Pointer(&response)), 0)
	if r == 0 {
		return fmt.Errorf("WTSSendMessage: %v", callErr)
	}
	return nil
}

// Lock disconnects the console session: the desktop returns to the sign-in screen and the
// user's apps keep running, which is what "lock" means for an admin. LockWorkStation cannot
// be used from a service because it only acts on the caller's own desktop.
func (winPlatform) Lock() error {
	session, err := activeSession()
	if err != nil {
		return err
	}
	r, _, callErr := procWTSDisconnectSess.Call(wtsCurrentServer, uintptr(session), 0)
	if r == 0 {
		return fmt.Errorf("WTSDisconnectSession: %v", callErr)
	}
	return nil
}

// Reboot schedules a restart with a visible warning; shutdown.exe returns once scheduled,
// so the ack reaches the server before the machine goes down.
func (winPlatform) Reboot(delay time.Duration, reason string) error {
	secs := int(delay.Seconds())
	out, err := exec.Command("shutdown.exe", "/r", "/t", fmt.Sprint(secs), "/c", reason, "/d", "p:4:1").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (winPlatform) OSVersion() string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

func (winPlatform) SystemDriveFreeBytes() (int64, bool) {
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return 0, false
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(root, &free, &total, &totalFree); err != nil {
		return 0, false
	}
	return int64(free), true
}

// deviceKey is stable across renames and reinstalls of the agent: it derives from the
// machine GUID Windows creates at setup (hashed, so the raw GUID never leaves the host).
func deviceKey() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		defer k.Close()
		if guid, _, err := k.GetStringValue("MachineGuid"); err == nil && guid != "" {
			sum := sha256.Sum256([]byte(strings.ToLower(guid)))
			return "win:" + hex.EncodeToString(sum[:])
		}
	}
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(host))
	return "win:" + hex.EncodeToString(sum[:])
}

func programDataDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "Cendoryx")
}

func defaultStatePath() string { return filepath.Join(programDataDir(), "agent-state.json") }

func applySDDL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// writeSecretFile locks the directory down BEFORE the secret is written, so the file is
// born with the restricted ACL instead of briefly inheriting ProgramData's Users read.
// Writing it therefore needs an elevated prompt or the service account.
func writeSecretFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := applySDDL(dir, secretDirSDDL); err != nil {
		return fmt.Errorf("restrict %s (run elevated): %w", dir, err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := applySDDL(tmp, secretFileSDDL); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func isWindowsService() bool {
	ok, err := svc.IsWindowsService()
	return err == nil && ok
}

type service struct{}

func (service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runLoop(ctx, newPlatform(), defaultStatePath(), 15*time.Minute)
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range req {
		switch c.Cmd {
		case svc.Interrogate:
			status <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			cancel()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
			}
			return false, 0
		}
	}
	cancel()
	return false, 0
}

// runService logs to ProgramData (a service has no console) and hands control to the SCM.
func runService() {
	_ = os.MkdirAll(programDataDir(), 0o700)
	logPath := filepath.Join(programDataDir(), "agent.log")
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 5<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(f)
	}
	log.Printf("Cendoryx agent %s starting as a service", agentVersion)
	if err := svc.Run(serviceName, service{}); err != nil {
		log.Printf("service failed: %v", err)
	}
}

func installService() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to the service manager (run elevated): %w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		s.Close()
		return errors.New("service already installed")
	}
	s, err := m.CreateService(serviceName, exe, mgr.Config{
		DisplayName: "Cendoryx Agent", StartType: mgr.StartAutomatic,
		Description: "Manages this device on behalf of your organisation (Cendoryx MDM).",
	})
	if err != nil {
		return err
	}
	defer s.Close()
	// Restart after a crash: the agent must keep reporting even if one pass panics.
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Minute},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Minute},
	}, uint32((24 * time.Hour).Seconds()))
	return s.Start()
}

func uninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to the service manager (run elevated): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return errors.New("service is not installed")
	}
	defer s.Close()
	_, _ = s.Control(svc.Stop)
	return s.Delete()
}
