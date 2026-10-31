package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	defaultPageSize = 25
	maxPageSize     = 100
	// DemoModeHeader marks responses served without authentication. Clients and proxies
	// must treat these as non-production.
	DemoModeHeader = "X-Cendoryx-Mode"
	DemoModeValue  = "demo-unauthenticated"
)

// Options wires the read API. Devices is nil unless demo mode is explicitly enabled;
// there is no authenticated path yet, so the product endpoint must stay unmounted.
type Options struct {
	Devices  store.Reader
	TenantID string
}

type statusResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type deviceDTO struct {
	ID                   string   `json:"id"`
	TenantID             string   `json:"tenant_id"`
	SiteID               string   `json:"site_id"`
	GroupID              string   `json:"group_id"`
	Name                 string   `json:"name"`
	Platform             string   `json:"platform"`
	ConnectionState      string   `json:"connection_state"`
	ComplianceState      string   `json:"compliance_state"`
	AttentionReasons     []string `json:"attention_reasons"`
	LastSeenAt           *string  `json:"last_seen_at,omitempty"`
	SerialNumber         *string  `json:"serial_number,omitempty"`
	BatteryPercent       *int     `json:"battery_percent,omitempty"`
	AppliedPolicyVersion *uint64  `json:"applied_policy_version,omitempty"`
}

type listDevicesResponse struct {
	Devices       []deviceDTO `json:"devices"`
	NextPageToken string      `json:"next_page_token"`
	Mode          string      `json:"mode"`
}

// New exposes operational endpoints and, only when a device reader is supplied, the
// demo read API.
func New(opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if opts.Devices == nil {
			writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "not_ready", Reason: "database, authentication and agent gateway are not configured"})
			return
		}
		writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "demo read API only; authentication is not implemented"})
	})
	if opts.Devices != nil {
		mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
			handleListDevices(w, r, opts)
		})
		// Demo mode serves an unauthenticated read API, so browser calls are limited to
		// local development origins. Credentials and wildcards are deliberately absent.
		mux.HandleFunc("OPTIONS /v1/devices", func(w http.ResponseWriter, r *http.Request) {
			if !allowDevOrigin(w, r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return mux
}

func handleListDevices(w http.ResponseWriter, r *http.Request, opts Options) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	filter, ferr := parseFilter(q.Get("site_id"), q.Get("group_id"))
	if ferr != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: ferr.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	page, err := opts.Devices.ListDevices(ctx, opts.TenantID, filter, pageSize, q.Get("page_token"))
	if err != nil {
		if errors.Is(err, store.ErrInvalidToken) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
			return
		}
		if errors.Is(err, store.ErrInvalidTenant) {
			// Misconfiguration is a server fault, but the fix is configuration, not retry.
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "tenant scope is not configured correctly"})
			return
		}
		// Storage details are not exposed to clients.
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "device listing failed"})
		return
	}

	out := listDevicesResponse{Devices: make([]deviceDTO, 0, len(page.Devices)), NextPageToken: page.NextToken, Mode: DemoModeValue}
	for _, d := range page.Devices {
		dto := deviceDTO{
			ID: d.ID, TenantID: d.TenantID, SiteID: d.SiteID, GroupID: d.GroupID, Name: d.Name,
			Platform: d.Platform, ConnectionState: d.ConnectionState, ComplianceState: d.ComplianceState,
			AttentionReasons: d.AttentionReasons, SerialNumber: d.SerialNumber,
			BatteryPercent: d.BatteryPercent, AppliedPolicyVersion: d.AppliedPolicyVersion,
		}
		if dto.AttentionReasons == nil {
			dto.AttentionReasons = []string{}
		}
		if d.LastSeenAt != nil {
			s := d.LastSeenAt.UTC().Format(time.RFC3339)
			dto.LastSeenAt = &s
		}
		out.Devices = append(out.Devices, dto)
	}
	w.Header().Set(DemoModeHeader, DemoModeValue)
	allowDevOrigin(w, r)
	writeJSON(w, http.StatusOK, out)
}

// allowDevOrigin echoes back a loopback development origin. It never permits credentials.
func allowDevOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Vary", "Origin")
	return true
}

func parseFilter(siteID, groupID string) (store.Filter, error) {
	f := store.Filter{SiteID: strings.TrimSpace(siteID), GroupID: strings.TrimSpace(groupID)}
	if f.SiteID != "" && !ids.IsUUID(f.SiteID) {
		return store.Filter{}, errors.New("site_id must be a UUID")
	}
	if f.GroupID != "" && !ids.IsUUID(f.GroupID) {
		return store.Filter{}, errors.New("group_id must be a UUID")
	}
	return f, nil
}

func parsePageSize(raw string) (int, error) {
	if raw == "" {
		return defaultPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, errors.New("page_size must be a positive integer")
	}
	if n > maxPageSize {
		return maxPageSize, nil
	}
	return n, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
