// Package central is the distribution server's phone-home client (T11): it reports this
// installation's telemetry to the Cendoryx Central authority so the owner can monitor every
// registered server. Empty URL/registration-key means "not registered" — the client never
// phones home and never blocks the API. An empty registration key sent by config is treated
// as unregistered (fail safe), never as an anonymous report.
package central

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// Facts is what this installation reports, exactly what the Central stores.
type Facts struct {
	SeatsUsed    int    `json:"seats_used"`
	DeviceCount  int    `json:"device_count"`
	AgentVersion string `json:"agent_version"`
	LicenseState string `json:"license_state"`
}

// Client posts one telemetry report. Its payload shape must stay in sync with the
// Central's /v1/central/telemetry handler (the contract between the two servers).
type Client struct {
	URL  string
	Key  string
	HTTP *http.Client
}

// Report posts the facts once; a non-2xx is a logged, low-severity failure — telemetry
// must never take the distribution server down.
func (c *Client) Report(ctx context.Context, facts Facts) error {
	if c == nil || c.URL == "" || c.Key == "" {
		return nil
	}
	body, _ := json.Marshal(facts)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/central/telemetry", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "bearer "+c.Key)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("central telemetry HTTP %d", resp.StatusCode)
	}
	return nil
}

// Version the distribution server reports; the Central tolerates any honest string.
const AgentVersionLabel = "cendoryx-server"

// RunLoops posts periodically until the context is cancelled (SIGTERM). A failure is
// logged and the loop waits the full interval again — a brief Central outage must not
// turn into a retry storm.
func RunLoops(ctx context.Context, c *Client, facts func() Facts, interval time.Duration) {
	if c == nil || c.URL == "" || c.Key == "" {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	post := func() {
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := c.Report(pctx, facts()); err != nil {
			slog.Warn("central phone-home failed", "error", err)
		}
	}
	post()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			post()
		}
	}
}
