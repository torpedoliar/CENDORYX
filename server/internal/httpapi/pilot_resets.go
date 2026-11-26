package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func registerPilotResetRoutes(mux *http.ServeMux, opts Options) {
	resets, ok := opts.Devices.(store.PilotResetStore)
	if !ok || opts.Auth == nil {
		return
	}
	const path = "/v1/reports/pilot/resets"
	wrap := func(handler func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
		return requireCap(opts, auth.CapDevicesRetire, "role cannot manage pilot reset incidents", handler)
	}
	mux.Handle("GET "+path, wrap(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		from, to, ok := parseReportDateRange(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rows, err := resets.ListPilotResets(ctx, s.TenantID, from, to)
		if err != nil {
			writePilotResetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rows)
	}))
	mux.Handle("PUT "+path+"/{id}", requireWriteOrigin(wrap(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		var item store.PilotResetIncident
		if !decodeStrict(w, r, &item) {
			return
		}
		item.ID = r.PathValue("id")
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		saved, err := resets.SavePilotReset(ctx, s.TenantID, item, store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}, opts.Now())
		if err != nil {
			writePilotResetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	}), opts))
	mux.Handle("PUT "+path+"/review", requireWriteOrigin(wrap(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		from, to, ok := parseReportDateRange(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := resets.ReviewPilotResets(ctx, s.TenantID, from, to, store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}, opts.Now()); err != nil {
			writePilotResetError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}), opts))
}

func writePilotResetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrPilotResetInput):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid pilot reset incident or review period"})
	case errors.Is(err, store.ErrDeviceNotFound):
		deviceNotFound(w)
	default:
		writeStoreError(w, "pilot reset", err)
	}
}
