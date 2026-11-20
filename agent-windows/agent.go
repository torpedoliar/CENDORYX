package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const agentVersion = "0.2.0-windows"

// renewWindow renews the 30-day client certificate a week before it lapses, so a device
// that is off for a few days still comes back with a valid identity.
const renewWindow = 7 * 24 * time.Hour

// platform is what the agent needs from the operating system. The Windows implementation
// talks to the interactive console session from the service; tests use a fake, so running
// the test suite never locks, messages or reboots the machine it runs on.
type platform interface {
	ShowMessage(title, text string) error
	Lock() error
	Reboot(delay time.Duration, reason string) error
	OSVersion() string
	SystemDriveFreeBytes() (int64, bool)
}

type enrollResponse struct {
	DeviceID             string `json:"device_id"`
	TenantID             string `json:"tenant_id"`
	GroupID              string `json:"group_id"`
	Credential           string `json:"credential"`
	CredentialExpiresAt  string `json:"credential_expires_at"`
	Certificate          string `json:"certificate"`
	CertificateExpiresAt string `json:"certificate_expires_at"`
}

// enroll redeems a one-time token. It always sends a CSR: a server with a Device Issuing CA
// answers with a client certificate (mTLS, ADR 0032) and revokes the bearer; a server
// without one degrades to a bearer credential, which the state records honestly.
func enroll(ctx context.Context, p platform, s agentState, token, serial, model string) (agentState, error) {
	client, err := newClient(s)
	if err != nil {
		return s, err
	}
	keyPEM, csr, err := newKeyAndCSR(s.DeviceKey)
	if err != nil {
		return s, err
	}
	body := map[string]any{
		"device_key":         s.DeviceKey,
		"platform":           "windows",
		"serial_number":      serial,
		"model":              model,
		"csr_der":            csr,
		"key_security_level": "software",
		"device":             map[string]any{"manufacturer": "Microsoft", "android_release": p.OSVersion(), "agent_version": agentVersion},
	}
	resp, err := doJSON(ctx, client, http.MethodPost, s.Server+"/v1/agent/enroll", "bearer "+token, body)
	if err != nil {
		return s, err
	}
	if resp.Code != http.StatusCreated {
		return s, fmt.Errorf("enrollment refused (HTTP %d): %s", resp.Code, truncate(string(resp.Body), 200))
	}
	var out enrollResponse
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return s, fmt.Errorf("parse enrollment response: %w", err)
	}
	s.DeviceID, s.TenantID, s.GroupID = out.DeviceID, out.TenantID, out.GroupID
	if out.Certificate != "" {
		s.CertPEM, s.KeyPEM, s.CertExpiresAt = out.Certificate, keyPEM, out.CertificateExpiresAt
		s.Bearer, s.BearerExpiresAt = "", ""
	} else {
		s.Bearer, s.BearerExpiresAt = out.Credential, out.CredentialExpiresAt
		s.CertPEM, s.KeyPEM, s.CertExpiresAt = "", "", ""
	}
	if s.Bearer == "" && s.CertPEM == "" {
		return s, errors.New("enrollment answered without any credential")
	}
	return s, nil
}

// authHeader is empty with a certificate (the TLS handshake authenticates) and the bearer
// otherwise.
func authHeader(s agentState) string {
	if s.CertPEM != "" {
		return ""
	}
	return "bearer " + s.Bearer
}

// renew swaps the client certificate for a fresh key before it expires. A failed renewal
// keeps the working identity; the next pass retries.
func renew(ctx context.Context, client *http.Client, s agentState) (agentState, bool, error) {
	keyPEM, csr, err := newKeyAndCSR(s.DeviceKey)
	if err != nil {
		return s, false, err
	}
	resp, err := doJSON(ctx, client, http.MethodPost, s.Server+"/v1/agent/credentials/renew", authHeader(s), map[string]string{"csr_der": csr})
	if err != nil {
		return s, false, err
	}
	if resp.Code != http.StatusOK {
		return s, false, fmt.Errorf("renewal HTTP %d: %s", resp.Code, truncate(string(resp.Body), 200))
	}
	var out struct {
		Certificate string `json:"certificate"`
		ExpiresAt   string `json:"expires_at"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil || out.Certificate == "" {
		return s, false, errors.New("renewal answered without a certificate")
	}
	s.CertPEM, s.KeyPEM, s.CertExpiresAt = out.Certificate, keyPEM, out.ExpiresAt
	return s, true, nil
}

// onePass is heartbeat → claim commands → execute → ack. It returns the (possibly renewed)
// state and whether it changed and must be saved.
func onePass(ctx context.Context, p platform, s agentState, now time.Time) (agentState, bool, error) {
	client, err := newClient(s)
	if err != nil {
		return s, false, err
	}
	changed := false
	if certNeedsRenewal(s, now, renewWindow) {
		if next, ok, err := renew(ctx, client, s); err != nil {
			log.Printf("certificate renewal failed, keeping the current one: %v", err)
		} else if ok {
			s, changed = next, true
			if client, err = newClient(s); err != nil {
				return s, changed, err
			}
		}
	}
	auth := authHeader(s)
	hb := map[string]any{"agent_version": agentVersion, "os_version": truncate(p.OSVersion(), 64)}
	// Storage is reported only when measured: a missing fact is "unknown" to the server.
	if free, ok := p.SystemDriveFreeBytes(); ok {
		hb["storage_free_bytes"] = free
	}
	resp, err := doJSON(ctx, client, http.MethodPost, s.Server+"/v1/agent/heartbeat", auth, hb)
	if err != nil {
		return s, changed, err
	}
	if resp.Code != http.StatusOK {
		return s, changed, fmt.Errorf("heartbeat HTTP %d: %s", resp.Code, truncate(string(resp.Body), 200))
	}
	resp, err = doJSON(ctx, client, http.MethodGet, s.Server+"/v1/agent/commands", auth, nil)
	if err != nil {
		return s, changed, err
	}
	if resp.Code != http.StatusOK {
		return s, changed, fmt.Errorf("commands HTTP %d", resp.Code)
	}
	var cmds struct {
		Commands []struct {
			ID      string         `json:"id"`
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(resp.Body, &cmds); err != nil {
		return s, changed, fmt.Errorf("parse commands: %w", err)
	}
	for _, c := range cmds.Commands {
		result, reason := execute(p, c.Type, c.Payload)
		body := map[string]string{"result": result}
		if reason != "" {
			body["reason"] = truncate(reason, 200)
		}
		ack, err := doJSON(ctx, client, http.MethodPost, s.Server+"/v1/agent/commands/"+c.ID+"/ack", auth, body)
		if err != nil {
			log.Printf("ack %s: %v", c.ID, err)
		} else if ack.Code != http.StatusOK && ack.Code != http.StatusNotFound {
			log.Printf("ack %s: HTTP %d", c.ID, ack.Code)
		}
	}
	return s, changed, nil
}

// execute maps one command onto the platform and reports what really happened: an action
// the OS refused, or one that has no interactive user to show it to, is acked failed with a
// reason, never "succeeded".
func execute(p platform, typ string, payload map[string]any) (result, reason string) {
	switch typ {
	case "lock":
		if err := p.Lock(); err != nil {
			return "failed", "lock: " + err.Error()
		}
		return "succeeded", ""
	case "reboot":
		if err := p.Reboot(30*time.Second, "Cendoryx: restart requested by your IT administrator"); err != nil {
			return "failed", "reboot: " + err.Error()
		}
		return "succeeded", ""
	case "message":
		text, _ := payload["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return "failed", "message: empty text"
		}
		if err := p.ShowMessage("Message from IT", text); err != nil {
			return "failed", "message: " + err.Error()
		}
		return "succeeded", ""
	default:
		return "failed", "unsupported command type on Windows: " + typ
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
