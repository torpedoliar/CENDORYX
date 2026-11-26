package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerPilotReportRoutes mounts GET /v1/reports/pilot for fleet phase-gate metrics
// (pilot plan Task 26). Read-only and aggregate-only, so every CapDevicesRead role fits.
func registerPilotReportRoutes(mux *http.ServeMux, opts Options) {
	registerPilotResetRoutes(mux, opts)
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.PilotReportReader); !ok {
		return
	}
	mux.Handle("GET /v1/reports/pilot", requireCap(opts, auth.CapDevicesRead, "role cannot read pilot reports", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handlePilotReport(w, r, opts, s.TenantID)
	}))
}

type pilotReportResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
	store.PilotMetrics
}

func handlePilotReport(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	reader := opts.Devices.(store.PilotReportReader)
	from, to, ok := parseReportDateRange(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	metrics, err := reader.PilotReport(ctx, tenantID, from, to, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
			return
		}
		writeStoreError(w, "pilot report", err)
		return
	}
	writeJSON(w, http.StatusOK, pilotReportResponse{
		From:         from.Format(time.DateOnly),
		To:           to.Format(time.DateOnly),
		PilotMetrics: metrics,
	})
}
