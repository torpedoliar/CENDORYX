package attestation

import (
	"context"
	"crypto/x509"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

// StatusCache holds the current attestation status list and lets a background refresher
// swap it without blocking verification (ADR 0032 §1, ADR 0045). A cache without a list
// checks nothing, which is the pre-existing behaviour when the feature is off.
type StatusCache struct {
	cur atomic.Pointer[RevocationList]
}

// NewStatusCache wraps an initial list (nil is fine: checks pass until a refresh lands).
func NewStatusCache(list *RevocationList) *StatusCache {
	c := &StatusCache{}
	c.Replace(list)
	return c
}

// Replace swaps the current list; a nil list turns checking off until the next refresh.
func (c *StatusCache) Replace(list *RevocationList) {
	if c == nil {
		return
	}
	c.cur.Store(list)
}

// Current returns the list in force right now (nil when none has loaded yet).
func (c *StatusCache) Current() *RevocationList {
	if c == nil {
		return nil
	}
	return c.cur.Load()
}

// Check is the nil-safe verification hook: no cache or no list means "nothing known bad".
func (c *StatusCache) Check(chain []*x509.Certificate) error {
	return c.Current().Check(chain)
}

// StartStatusRefresher fetches the published status list immediately and then every
// interval, swapping it into the cache. A failed fetch keeps the previous list — a network
// blip must never turn the check off silently or lock a fleet out. The context ends the
// loop; the caller starts this with `go` from the server's main.
func StartStatusRefresher(ctx context.Context, url string, interval time.Duration, cache *StatusCache) {
	if url == "" || cache == nil {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	client := &http.Client{Timeout: 20 * time.Second}
	refresh := func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			slog.Warn("attestation status refresh failed; keeping the previous list", "error", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			slog.Warn("attestation status refresh returned a non-200; keeping the previous list", "status", resp.StatusCode)
			return
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			slog.Warn("attestation status refresh unreadable; keeping the previous list", "error", err)
			return
		}
		list, err := LoadRevocationStatus(data)
		if err != nil {
			slog.Warn("attestation status refresh unusable; keeping the previous list", "error", err)
			return
		}
		cache.Replace(list)
	}
	refresh()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
