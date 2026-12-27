package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerOverviewRoutes mounts the landing page's aggregate. Counts are dashboard facts,
// so every role that may read devices may read them; the tenant comes from the session and
// RLS scopes every subquery.
func registerOverviewRoutes(mux *http.ServeMux, opts Options) {
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.OverviewReader); !ok {
		return
	}
	mux.Handle("GET /v1/overview", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleOverview(w, r, opts, s.TenantID)
	}))
}

type overviewDTO struct {
	DevicesTotal       int64 `json:"devices_total"`
	DevicesOnline      int64 `json:"devices_online"`
	DevicesOffline     int64 `json:"devices_offline"`
	AlertsOpen         int64 `json:"alerts_open"`
	AlertsAcknowledged int64 `json:"alerts_acknowledged"`
	ShiftsActive       int64 `json:"shifts_active"`
	AppReleases        int64 `json:"app_releases"`
	// Sites lists only locations that have phones.
	Sites []store.SiteCounts `json:"sites"`
}

func handleOverview(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	counts, err := opts.Devices.(store.OverviewReader).Overview(ctx, tenantID, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
			return
		}
		writeStoreError(w, "overview", err)
		return
	}
	if counts.Sites == nil {
		counts.Sites = []store.SiteCounts{}
	}
	writeJSON(w, http.StatusOK, overviewDTO{
		DevicesTotal: counts.DevicesTotal, DevicesOnline: counts.DevicesOnline, DevicesOffline: counts.DevicesOffline,
		AlertsOpen: counts.AlertsOpen, AlertsAcknowledged: counts.AlertsAcknowledged,
		ShiftsActive: counts.ShiftsActive, AppReleases: counts.AppReleases, Sites: counts.Sites,
	})
}
