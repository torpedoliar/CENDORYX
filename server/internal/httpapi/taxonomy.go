package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Names behind the opaque ids the device list returns. Without these the dashboard can
// only show a UUID prefix, which is honest but useless to an operator.
//
// Every handler takes the tenant from the **session**; a query parameter is only ever a
// filter (site_id) and is validated as a UUID before it reaches SQL.

type tenantDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type siteDTO struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	TimeZone  string   `json:"time_zone"`
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	RadiusM   *int     `json:"radius_m,omitempty"`
}

func toSiteDTO(s store.Site) siteDTO {
	return siteDTO{ID: s.ID, Name: s.Name, TimeZone: s.TimeZone, Latitude: s.Latitude, Longitude: s.Longitude, RadiusM: s.RadiusM}
}

type groupDTO struct {
	ID         string `json:"id"`
	SiteID     string `json:"site_id"`
	Name       string `json:"name"`
	DeviceMode string `json:"device_mode"`
}

type listSitesResponse struct {
	Sites         []siteDTO `json:"sites"`
	NextPageToken string    `json:"next_page_token"`
}

type listGroupsResponse struct {
	Groups        []groupDTO `json:"groups"`
	NextPageToken string     `json:"next_page_token"`
}

func handleTenant(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	t, err := opts.Taxonomy.Tenant(ctx, tenantID)
	if err != nil {
		writeStoreError(w, "read tenant", err)
		return
	}
	writeJSON(w, http.StatusOK, tenantDTO{ID: t.ID, Name: t.Name})
}

func handleListSites(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Taxonomy.ListSites(ctx, tenantID, pageSize, q.Get("page_token"))
	if err != nil {
		writeStoreError(w, "list sites", err)
		return
	}
	out := listSitesResponse{Sites: make([]siteDTO, 0, len(page.Sites)), NextPageToken: page.NextToken}
	for _, s := range page.Sites {
		out.Sites = append(out.Sites, toSiteDTO(s))
	}
	writeJSON(w, http.StatusOK, out)
}

func handleListGroups(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	siteID := q.Get("site_id")
	if siteID != "" && !ids.IsUUID(siteID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "site_id must be a UUID"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Taxonomy.ListGroups(ctx, tenantID, siteID, pageSize, q.Get("page_token"))
	if err != nil {
		writeStoreError(w, "list groups", err)
		return
	}
	out := listGroupsResponse{Groups: make([]groupDTO, 0, len(page.Groups)), NextPageToken: page.NextToken}
	for _, g := range page.Groups {
		out.Groups = append(out.Groups, groupDTO{ID: g.ID, SiteID: g.SiteID, Name: g.Name, DeviceMode: g.DeviceMode})
	}
	writeJSON(w, http.StatusOK, out)
}

// writeStoreError maps storage failures to statuses. Tenant misconfiguration and a
// session that outlived its tenant are server-side problems: the caller learns nothing
// beyond "failed" and the detail stays in the log.
func writeStoreError(w http.ResponseWriter, op string, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidToken):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
	default:
		slog.Error("storage failure", "op", op, "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "lookup failed"})
	}
}
