// Command cendoryx-agent-windows is the Windows agent MVP (roadmap Fase 5, T16): it
// enrolls a corporate Windows endpoint with a one-time token — exactly the device path the
// Android agent uses — then loops heartbeat + command claim + execute + ack against the
// same agent endpoints. Lock/reboot/message map onto a workstation lock, a reboot, and a
// logged message (a GUI dialog needs an interactive session; the log is the durable record).
//
//	cendoryx-agent-windows enroll -server https://mdm.example -token <token>
//	cendoryx-agent-windows run -server https://mdm.example [-state .cendoryx-agent.json]
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const agentVersion = "0.1.0-windows"

type credential struct {
	DeviceID  string `json:"device_id"`
	TenantID  string `json:"tenant_id"`
	GroupID   string `json:"group_id"`
	Secret    string `json:"credential"`
	ExpiresAt string `json:"credential_expires_at"`
}

type serverError struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "enroll":
		enrollCmd(os.Args[2:])
	case "run":
		runCmd(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage:\n  cendoryx-agent-windows enroll -server <url> -token <token>\n  cendoryx-agent-windows run -server <url>")
	os.Exit(2)
}

func enrollCmd(args []string) {
	fs := flag.NewFlagSet("enroll", flag.ExitOnError)
	server := fs.String("server", "", "agent server base URL")
	token := fs.String("token", "", "one-time enrollment token")
	_ = fs.Parse(args)
	if *server == "" || *token == "" {
		fs.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	host, _ := os.Hostname()
	body := map[string]any{
		"device_key":    "win:" + sha256Hex(host),
		"platform":      "windows",
		"serial_number": host,
		"model":         "Windows " + runtime.GOARCH,
		"device": map[string]any{
			"manufacturer":    "Microsoft",
			"android_release": osVersion(),
		},
	}
	// The enrollment token travels in the Authorization header (the one unauthenticated
	// product endpoint; the token is the identity, exactly as the Android agent sends it).
	resp, err := postJSON(ctx, strings.TrimRight(*server, "/")+"/v1/agent/enroll", "bearer "+*token, body)
	if err != nil {
		log.Fatalf("enroll: %v", err)
	}
	if resp.Code != http.StatusCreated {
		log.Fatalf("enroll refused (HTTP %d): %s", resp.Code, resp.Body)
	}
	var cred credential
	if err := json.Unmarshal(resp.Body, &cred); err != nil {
		log.Fatalf("parse enroll response: %v", err)
	}
	fmt.Printf("enrolled: device=%s\n", cred.DeviceID)
	// The bearer secret is the agent identity (mTLS lands with a CSR later); store it where
	// run can read it back. Never log it.
	out, _ := json.MarshalIndent(cred, "", "  ")
	if err := os.WriteFile(".cendoryx-agent.json", out, 0o600); err != nil {
		log.Fatalf("save credential: %v", err)
	}
	fmt.Println("credential saved to .cendoryx-agent.json")
}

func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	server := fs.String("server", "", "agent server base URL")
	state := fs.String("state", ".cendoryx-agent.json", "credential state file")
	interval := fs.Duration("interval", 15*time.Minute, "heartbeat interval")
	_ = fs.Parse(args)
	raw, err := os.ReadFile(*state)
	if err != nil {
		log.Fatalf("read credential (%s): %v — run `enroll` first", *state, err)
	}
	var cred credential
	if err := json.Unmarshal(raw, &cred); err != nil {
		log.Fatalf("parse credential: %v", err)
	}
	if cred.Secret == "" {
		log.Fatal("credential holds no bearer secret (mTLS-only credentials are not yet supported)")
	}
	base := strings.TrimRight(*server, "/")
	auth := "bearer " + cred.Secret
	log.Printf("agent running: device=%s interval=%s", cred.DeviceID, *interval)
	for {
		if err := onePass(context.Background(), base, auth); err != nil {
			log.Printf("pass error: %v", err)
		}
		time.Sleep(*interval)
	}
}

func onePass(ctx context.Context, base, auth string) error {
	// Heartbeat first: the server refreshes presence and answers device mode.
	// Storage is deliberately UNREPORTED until a real GetDiskFreeSpaceEx call: the server
	// treats a missing fact as "unknown" and never fires a storage alert from a number this
	// agent did not measure. Honesty over completeness (T16, MVP).
	hb := map[string]any{
		"agent_version": agentVersion,
		"os_version":    osVersion(),
	}
	if resp, err := postJSON(ctx, base+"/v1/agent/heartbeat", auth, hb); err != nil {
		return err
	} else if resp.Code != http.StatusOK {
		return fmt.Errorf("heartbeat HTTP %d: %s", resp.Code, resp.Body)
	}
	// Claim and execute non-final commands, reporting each result.
	cmds, err := getJSON(ctx, base+"/v1/agent/commands", auth)
	if err != nil {
		return err
	}
	for _, c := range cmds {
		id, _ := c["id"].(string)
		typ, _ := c["type"].(string)
		payload, _ := c["payload"].(map[string]any)
		outcome, reason := execute(typ, payload)
		if err := ack(ctx, base, auth, id, outcome, reason); err != nil {
			log.Printf("ack %s: %v", id, err)
		}
	}
	return nil
}

func execute(typ string, payload map[string]any) (result string, reason string) {
	switch typ {
	case "lock":
		// LockWorkStation: returns immediately; the console locks.
		if err := exec.Command("rundll32.exe", "user32.dll,LockWorkStation").Run(); err != nil {
			return "failed", "lock: " + err.Error()
		}
		log.Printf("executed lock")
		return "succeeded", ""
	case "reboot":
		go func() { _ = exec.Command("shutdown", "/r", "/t", "5", "/c", "Cendoryx remote reboot").Run() }()
		log.Printf("executed reboot (scheduled)")
		return "succeeded", ""
	case "message":
		text, _ := payload["text"].(string)
		log.Printf("message from admin: %s", text)
		return "succeeded", ""
	default:
		return "failed", "unsupported command type: " + typ
	}
}

func ack(ctx context.Context, base, auth, id, result, reason string) error {
	body := map[string]string{"result": result}
	if reason != "" {
		body["reason"] = reason
	}
	resp, err := postJSON(ctx, base+"/v1/agent/commands/"+id+"/ack", auth, body)
	if err != nil {
		return err
	}
	if resp.Code != http.StatusOK && resp.Code != http.StatusNotFound {
		return fmt.Errorf("ack HTTP %d", resp.Code)
	}
	return nil
}

// ---- wire helpers ----

type httpResp struct {
	Code int
	Body []byte
}

func postJSON(ctx context.Context, url, auth string, body any) (httpResp, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return httpResp{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return httpResp{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return httpResp{Code: resp.StatusCode, Body: raw}, nil
}

func getJSON(ctx context.Context, url, auth string) ([]map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("HTTP " + resp.Status + ": " + string(raw))
	}
	var out struct {
		Commands []map[string]any `json:"commands"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Commands, nil
}

func osVersion() string {
	// A Windows release + build; no syscall dep needed for the MVP's inventory fact.
	return runtime.GOOS + "/" + runtime.GOARCH + " " + versionHead()
}

func versionHead() string {
	// cmd /c ver prints "Microsoft Windows [Version 10.0.x.y]" — keep it short for the DB
	// CHECK (os_version <= 64 chars) by truncating defensively.
	out, err := exec.Command("cmd", "/c", "ver").CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil || s == "" {
		return "unknown build"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
