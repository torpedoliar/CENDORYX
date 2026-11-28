package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// agentState is everything the agent persists between runs. It holds secrets (the bearer
// fallback and the private key of the client certificate), so it is only ever written
// through writeSecretFile, which restricts the file to SYSTEM and Administrators on Windows.
type agentState struct {
	Server      string   `json:"server"`
	Pins        []string `json:"server_spki_pins,omitempty"`
	SystemTrust bool     `json:"system_trust,omitempty"`
	AllowHTTP   bool     `json:"allow_insecure_http,omitempty"`

	DeviceKey string `json:"device_key"`
	DeviceID  string `json:"device_id"`
	TenantID  string `json:"tenant_id"`
	GroupID   string `json:"group_id"`

	// Bearer is only set when the server could not issue a certificate (no Device Issuing
	// CA). With a certificate, the server revokes the bearer and this stays empty.
	Bearer          string `json:"credential,omitempty"`
	BearerExpiresAt string `json:"credential_expires_at,omitempty"`

	CertPEM       string `json:"certificate,omitempty"`
	KeyPEM        string `json:"private_key,omitempty"`
	CertExpiresAt string `json:"certificate_expires_at,omitempty"`
}

var errNotEnrolled = errors.New("agent is not enrolled yet")

func loadState(path string) (agentState, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return agentState{}, errNotEnrolled
	}
	if err != nil {
		return agentState{}, err
	}
	var s agentState
	if err := json.Unmarshal(raw, &s); err != nil {
		return agentState{}, fmt.Errorf("parse state: %w", err)
	}
	if s.DeviceID == "" || (s.Bearer == "" && s.CertPEM == "") {
		return agentState{}, errNotEnrolled
	}
	// Revalidate what the file says before trusting it: the file can be planted or raced by
	// a local user, and a stored server is what every later request follows. The same rules
	// that gate enrollment gate the read path, so a cleartext or unpinned target is refused
	// instead of used.
	server, err := validateServer(s.Server, s.Pins, s.SystemTrust, s.AllowHTTP)
	if err != nil {
		return agentState{}, fmt.Errorf("stored state is not trustworthy: %w", err)
	}
	if _, err := parsePins(s.Pins); err != nil {
		return agentState{}, fmt.Errorf("stored state is not trustworthy: %w", err)
	}
	s.Server = server
	return s, nil
}

func saveState(path string, s agentState) error {
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeSecretFile(path, out)
}

// validateServer enforces the transport rules before anything is sent: https only (a
// bearer or enrollment token must never cross the network in clear), unless the operator
// explicitly opted into plain HTTP for a lab; and https needs SPKI pins unless the operator
// explicitly chose the system trust store (ADR 0042: no trust-on-first-use).
func validateServer(server string, pins []string, systemTrust, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(server), "/"))
	if err != nil || u.Host == "" {
		return "", errors.New("server must be an absolute URL such as https://mdm.example:8443")
	}
	switch u.Scheme {
	case "https":
		if len(pins) == 0 && !systemTrust {
			return "", errors.New("https needs -pin (base64 SHA-256 of the server CA's SPKI) or an explicit -system-trust")
		}
	case "http":
		if !allowHTTP {
			return "", errors.New("plain http is refused; use https, or -allow-insecure-http for a lab only")
		}
	default:
		return "", errors.New("server scheme must be https")
	}
	return u.String(), nil
}

// certNeedsRenewal reports whether the client certificate expires within the window. An
// unparsable date renews, which is the safe direction.
func certNeedsRenewal(s agentState, now time.Time, window time.Duration) bool {
	if s.CertPEM == "" {
		return false
	}
	until, err := time.Parse(time.RFC3339, s.CertExpiresAt)
	if err != nil {
		return true
	}
	return until.Sub(now) < window
}
