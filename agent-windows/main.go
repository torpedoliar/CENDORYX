// Command cendoryx-agent-windows is the Windows agent (roadmap Fase 5, T16). It enrolls a
// corporate Windows endpoint with a one-time token over pinned TLS, obtains a client
// certificate (mTLS, ADR 0032) and then runs as a Windows Service: heartbeat, command
// claim, execute, ack — the same agent endpoints the Android agent uses.
//
//	cendoryx-agent-windows enroll -server https://mdm.example:8443 -token <token> -pin <base64-spki>
//	cendoryx-agent-windows install      # register the auto-start service (elevated)
//	cendoryx-agent-windows uninstall
//	cendoryx-agent-windows run          # foreground loop, for diagnosis
//
// The service starts the same loop; until `enroll` has written the state file it waits.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"time"
)

const serviceName = "CendoryxAgent"

func main() {
	if isWindowsService() {
		runService()
		return
	}
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "enroll":
		enrollCmd(os.Args[2:])
	case "run":
		runCmd(os.Args[2:])
	case "install":
		exitOn(installService())
		fmt.Println("service", serviceName, "installed (automatic start)")
	case "uninstall":
		exitOn(uninstallService())
		fmt.Println("service", serviceName, "removed")
	case "version":
		fmt.Println(agentVersion)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  cendoryx-agent-windows enroll -server <https-url> -token <token> -pin <base64-spki>[,<pin>] [-state <file>]
  cendoryx-agent-windows install | uninstall
  cendoryx-agent-windows run [-state <file>] [-interval 15m]
  cendoryx-agent-windows version`)
	os.Exit(2)
}

func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func enrollCmd(args []string) {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	server := fs.String("server", "", "agent listener base URL, e.g. https://mdm.example:8443")
	token := fs.String("token", "", "one-time enrollment token")
	pins := fs.String("pin", "", "comma-separated base64 SHA-256 SPKI pins of the server CA")
	systemTrust := fs.Bool("system-trust", false, "trust the Windows certificate store instead of pins")
	allowHTTP := fs.Bool("allow-insecure-http", false, "permit plain http (lab only)")
	state := fs.String("state", defaultStatePath(), "state file (holds the device key; restricted to SYSTEM/Administrators)")
	_ = fs.Parse(args)
	if *server == "" || *token == "" {
		fs.Usage()
		os.Exit(2)
	}
	pinList := splitList(*pins)
	base, err := validateServer(*server, pinList, *systemTrust, *allowHTTP)
	exitOn(err)
	if _, err := parsePins(pinList); err != nil {
		exitOn(err)
	}
	host, _ := os.Hostname()
	s := agentState{Server: base, Pins: pinList, SystemTrust: *systemTrust, AllowHTTP: *allowHTTP, DeviceKey: deviceKey()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err = enroll(ctx, newPlatform(), s, strings.TrimSpace(*token), host, "Windows "+runtime.GOARCH)
	exitOn(err)
	exitOn(saveState(*state, s))
	kind := "client certificate (mTLS)"
	if s.CertPEM == "" {
		kind = "bearer credential (server has no Device Issuing CA)"
	}
	// Never print the token, the bearer or the key.
	fmt.Printf("enrolled: device=%s credential=%s state=%s\n", s.DeviceID, kind, *state)
}

func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	state := fs.String("state", defaultStatePath(), "state file")
	interval := fs.Duration("interval", 15*time.Minute, "heartbeat interval")
	_ = fs.Parse(args)
	runLoop(context.Background(), newPlatform(), *state, *interval)
}

// runLoop is the agent's life: wait for enrollment, then one pass per interval. Each pass
// has its own deadline, and a stop request (service stop, Ctrl-C) ends the wait at once.
func runLoop(ctx context.Context, p platform, statePath string, interval time.Duration) {
	waitingLogged := false
	for {
		s, err := loadState(statePath)
		wait := interval
		switch {
		case errors.Is(err, errNotEnrolled):
			if !waitingLogged {
				log.Printf("not enrolled yet; waiting for %s (run `cendoryx-agent-windows enroll`)", statePath)
				waitingLogged = true
			}
			wait = time.Minute
		case err != nil:
			log.Printf("read state: %v", err)
			wait = time.Minute
		default:
			waitingLogged = false
			passCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			next, changed, perr := onePass(passCtx, p, s, time.Now())
			cancel()
			if changed {
				if err := saveState(statePath, next); err != nil {
					log.Printf("save renewed state: %v", err)
				} else {
					log.Printf("client certificate renewed (valid until %s)", next.CertExpiresAt)
				}
			}
			if perr != nil {
				log.Printf("pass error: %v", perr)
				wait = minDuration(interval, 2*time.Minute)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func splitList(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
