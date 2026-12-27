package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type notificationSiteDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type notificationSubjectDTO struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Retired  bool   `json:"retired"`
}

type notificationGroupDTO struct {
	Key      string                  `json:"key"`
	Type     string                  `json:"type"`
	Category string                  `json:"category"`
	Severity string                  `json:"severity"`
	Count    int                     `json:"count"`
	LatestAt string                  `json:"latest_at"`
	Unread   bool                    `json:"unread"`
	Site     *notificationSiteDTO    `json:"site"`
	Subject  *notificationSubjectDTO `json:"subject"`
	// ExpiresAt is the deadline of an approval task.
	ExpiresAt string `json:"expires_at,omitempty"`
}

type notificationsResponse struct {
	GeneratedAt string                 `json:"generated_at"`
	Unread      int                    `json:"unread"`
	Truncated   bool                   `json:"truncated"`
	Groups      []notificationGroupDTO `json:"groups"`
}

type markReadRequest struct {
	Groups []struct {
		Key  string `json:"key"`
		UpTo string `json:"up_to"`
	} `json:"groups"`
	AllUpTo string `json:"all_up_to"`
}

// maxReadGroups matches the number of groups one GET can show.
const maxReadGroups = 100

// notificationViewer takes everything that decides visibility from the session and the
// server itself, never from the request.
func notificationViewer(opts Options, s store.Session) store.NotificationViewer {
	v := store.NotificationViewer{AdminID: s.AdminID, InstanceAdmin: s.InstanceAdmin,
		EnrollmentIssue: auth.Role(s.Role).Can(auth.CapEnrollmentIssue)}
	if opts.TaskInstallationID != nil {
		v.InstallationID = opts.TaskInstallationID()
	}
	return v
}

func registerNotificationRoutes(mux *http.ServeMux, opts Options) {
	if opts.Notifications == nil || opts.Auth == nil {
		return
	}
	const reason = "role cannot read alerts"
	mux.Handle("GET /v1/notifications", requireCap(opts, auth.CapAlertsRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListNotifications(w, r, opts, s)
	}))
	// Reading is personal state, so every role that sees the bell may mark it.
	mux.Handle("POST /v1/notifications/read", requireWriteOrigin(requireCap(opts, auth.CapAlertsRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMarkNotificationsRead(w, r, opts, s)
	}), opts))
}

func handleListNotifications(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	scope := r.URL.Query().Get("scope")
	if scope != "" && scope != "active" && scope != "resolved" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "scope must be active or resolved"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// Taken before the query, so "read all up to" never covers what came in during it.
	now := opts.Now().UTC().Truncate(time.Microsecond)
	feed, err := opts.Notifications.ListNotifications(ctx, s.TenantID, notificationViewer(opts, s), scope == "resolved", now)
	if err != nil {
		writeStoreError(w, "list notifications", err)
		return
	}
	// Nano precision: a time cut to seconds would never compare as read.
	out := notificationsResponse{GeneratedAt: now.Format(time.RFC3339Nano), Unread: feed.Unread, Truncated: feed.Truncated,
		Groups: make([]notificationGroupDTO, 0, len(feed.Groups))}
	for _, g := range feed.Groups {
		d := notificationGroupDTO{Key: g.Key, Type: g.Type, Category: g.Category, Severity: g.Severity, Count: g.Count,
			LatestAt: g.LatestAt.UTC().Format(time.RFC3339Nano), Unread: g.Unread}
		if g.SiteID != nil && g.SiteName != nil {
			d.Site = &notificationSiteDTO{ID: *g.SiteID, Name: *g.SiteName}
		}
		if g.Subject != nil {
			d.Subject = &notificationSubjectDTO{DeviceID: g.Subject.DeviceID, Name: g.Subject.Name, Retired: g.Subject.Retired}
		}
		if g.ExpiresAt != nil {
			d.ExpiresAt = g.ExpiresAt.UTC().Format(time.RFC3339Nano)
		}
		out.Groups = append(out.Groups, d)
	}
	writeJSON(w, http.StatusOK, out)
}

func handleMarkNotificationsRead(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	invalid := func(reason string) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
	}
	var req markReadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		invalid("body must be JSON with groups or all_up_to")
		return
	}
	if (req.AllUpTo == "") == (len(req.Groups) == 0) || len(req.Groups) > maxReadGroups {
		invalid("send either all_up_to or 1 to 100 groups")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var err error
	if req.AllUpTo != "" {
		upTo, perr := time.Parse(time.RFC3339Nano, req.AllUpTo)
		if perr != nil {
			invalid("all_up_to must be RFC3339")
			return
		}
		err = opts.Notifications.MarkAllNotificationsRead(ctx, s.TenantID, notificationViewer(opts, s), upTo, opts.Now())
	} else {
		reads := make([]store.NotificationRead, 0, len(req.Groups))
		for _, g := range req.Groups {
			upTo, perr := time.Parse(time.RFC3339Nano, g.UpTo)
			if perr != nil || g.Key == "" || len(g.Key) > 160 {
				invalid("each group needs a key of 1 to 160 bytes and an RFC3339 up_to")
				return
			}
			reads = append(reads, store.NotificationRead{Key: g.Key, UpTo: upTo})
		}
		err = opts.Notifications.MarkNotificationsRead(ctx, s.TenantID, notificationViewer(opts, s), reads, opts.Now())
	}
	if err != nil {
		writeStoreError(w, "mark notifications read", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
