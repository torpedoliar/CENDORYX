package attestation

import (
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RevocationList is Google's attestation certificate status list
// (https://android.googleapis.com/attestation/status): serial numbers that are REVOKED or
// SUSPENDED. A healthy chain touches none of them; the list is loaded out of band and
// checked at every verified attestation (ADR 0032 §1). The live file keys entries by
// DECIMAL serial even though the documentation says lowercase hex, so Check matches BOTH
// representations — a mismatch here would silently disable the check (2026-11-04 audit,
// found by fetching the real list).
type RevocationList struct {
	entries map[string]statusEntry
}

type statusEntry struct {
	Status  string `json:"status"`
	Expires string `json:"expires,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Comment string `json:"comment,omitempty"`
}

type statusFile struct {
	Entries map[string]statusEntry `json:"entries"`
}

// ErrAttestationRevoked marks a chain whose serial appears as REVOKED or SUSPENDED.
var ErrAttestationRevoked = errors.New("attestation certificate is revoked or suspended")

// LoadRevocationStatus parses the published status list. An empty file (no entries yet) is
// a valid, empty list — checking against it never fails.
func LoadRevocationStatus(data []byte) (*RevocationList, error) {
	var parsed statusFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse attestation status list: %w", err)
	}
	list := &RevocationList{entries: make(map[string]statusEntry, len(parsed.Entries))}
	for serial, entry := range parsed.Entries {
		list.entries[strings.ToLower(strings.TrimSpace(serial))] = entry
	}
	return list, nil
}

// Check walks the chain and fails on the first revoked or suspended certificate. Unknown
// serials are fine — the list only ever names bad keys.
func (l *RevocationList) Check(chain []*x509.Certificate) error {
	if l == nil || len(chain) == 0 {
		return nil
	}
	for _, cert := range chain {
		// The published file uses decimal serials; the documented format is lowercase hex.
		// Match both so neither representation can silently miss a revoked key.
		hexSerial := strings.ToLower(hex.EncodeToString(cert.SerialNumber.Bytes()))
		decSerial := cert.SerialNumber.String()
		for _, serial := range []string{hexSerial, decSerial} {
			entry, ok := l.entries[strings.ToLower(serial)]
			if !ok {
				continue
			}
			switch entry.Status {
			case "REVOKED", "SUSPENDED":
				return fmt.Errorf("%w: serial %s (%s)", ErrAttestationRevoked, serial, entry.Status)
			}
		}
	}
	return nil
}
