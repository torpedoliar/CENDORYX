package attestation

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

// ErrStatusUnavailable reports that enforce mode has no successfully loaded status list.
var ErrStatusUnavailable = errors.New("attestation status list is unavailable")

// StatusCache holds the current attestation status list and lets a background refresher
// swap it without blocking verification (ADR 0032 §1, ADR 0045).
type StatusCache struct {
	cur atomic.Pointer[RevocationList]
}

// NewStatusCache wraps an initial list (nil is fine until a refresh lands).
func NewStatusCache(list *RevocationList) *StatusCache {
	c := &StatusCache{}
	c.Replace(list)
	return c
}

// Replace swaps the current list; a nil list marks the status source unavailable.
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

// Check is the nil-safe verification hook. An unavailable list is not proof that a key is
// healthy; handlers decide whether that means refuse (enforce) or allow (warn).
func (c *StatusCache) Check(chain []*x509.Certificate) error {
	if c == nil {
		return nil // A nil cache means the feature was not configured.
	}
	list := c.Current()
	if list == nil {
		return ErrStatusUnavailable
	}
	return list.Check(chain)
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
			slog.Warn("attestation status refresh failed; keeping the previous list", "error", err)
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
