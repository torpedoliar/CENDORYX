package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerUsageReportRoutes mounts the custody usage report (wave task 16B). It is read-only
// and gated on custody.read like the custody history itself: the aggregates are derived from
// operator holding data, so viewer/helpdesk do not get them either. RLS still pins the
// tenant; the range is capped at 366 days.
func registerUsageReportRoutes(mux *http.ServeMux, opts Options) {
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.UsageReader); !ok {
		return
	}
	mux.Handle("GET /v1/reports/usage", requireCap(opts, auth.CapCustodyRead, "role cannot read custody reports", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !requireEdition(opts, w, r, s, "shift_mode") {
			return
		}
		handleCustodyUsage(w, r, opts, s.TenantID)
	}))
}

type usageDayDTO struct {
	Date         string  `json:"date"`
	Sessions     int64   `json:"sessions"`
	TotalSeconds float64 `json:"total_seconds"`
	AvgSeconds   float64 `json:"avg_seconds"`
}

type usageReportResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
	// TimeZone is the clock the days are counted in (the sites' zone, or UTC for a
	// mixed-zone tenant), so the dashboard can label the series honestly.
	TimeZone string        `json:"time_zone,omitempty"`
	Days     []usageDayDTO `json:"days"`
}

// parseReportDateRange extracts inclusive YYYY-MM-DD bounds capped at UsageMaxRangeDays.
func parseReportDateRange(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	q := r.URL.Query()
	from, err := time.Parse(time.DateOnly, q.Get("from"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "from must be YYYY-MM-DD"})
		return time.Time{}, time.Time{}, false
	}
	to, err := time.Parse(time.DateOnly, q.Get("to"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "to must be YYYY-MM-DD"})
		return time.Time{}, time.Time{}, false
	}
	if to.Before(from) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "to must not be before from"})
		return time.Time{}, time.Time{}, false
	}
	if to.Sub(from) > time.Duration(store.UsageMaxRangeDays)*24*time.Hour {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "range must be at most 366 days"})
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

// handleCustodyUsage answers one [from, to] daily aggregate. Dates are plain YYYY-MM-DD
// (UTC days, see store.CustodyUsage); the range is inclusive and capped at 366 days.
func handleCustodyUsage(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	// The route is only registered for stores implementing UsageReader; the narrowing
	// assertion cannot fail here (same rule as the custody handler).
	reader := opts.Devices.(store.UsageReader)
	from, to, ok := parseReportDateRange(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	days, err := reader.CustodyUsage(ctx, tenantID, from, to, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
			return
		}
		writeStoreError(w, "custody usage", err)
		return
	}
	out := usageReportResponse{
		From: from.Format(time.DateOnly),
		To:   to.Format(time.DateOnly),
		Days: make([]usageDayDTO, 0, len(days)),
	}
	for _, d := range days {
		out.Days = append(out.Days, usageDayDTO{Date: d.Date, Sessions: d.Sessions, TotalSeconds: d.TotalSeconds, AvgSeconds: d.AvgSeconds})
	}
	if zr, ok := opts.Devices.(store.UsageZoneReader); ok {
		if zone, err := zr.UsageTimeZone(ctx, tenantID); err == nil {
			out.TimeZone = zone
		}
	}
	writeJSON(w, http.StatusOK, out)
}
