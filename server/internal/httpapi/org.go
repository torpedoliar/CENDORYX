package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// OrgStore manages sites, groups and admins inside the session tenant (pilot plan Task 6).
type OrgStore interface {
	CreateSiteWithGeofence(ctx context.Context, tenantID, name, timeZone string, fence *store.SiteGeofence, actor store.AuditActor) (store.Site, error)
	UpdateSite(ctx context.Context, tenantID, siteID string, ch store.SiteChange, actor store.AuditActor) (store.Site, error)
	DeleteSite(ctx context.Context, tenantID, siteID string, actor store.AuditActor) error
	CreateGroup(ctx context.Context, tenantID, siteID, name, deviceMode string, actor store.AuditActor) (store.Bootstrapped, store.Bootstrapped, error)
	UpdateGroup(ctx context.Context, tenantID, groupID string, name, deviceMode *string, actor store.AuditActor) (store.Group, error)
	DeleteGroup(ctx context.Context, tenantID, groupID string, actor store.AuditActor) error
	ListTenantAdmins(ctx context.Context, tenantID string) ([]store.TenantAdmin, error)
	CreateAdmin(ctx context.Context, tenantID, email, displayName, role, passwordHash string, actor store.AuditActor) (store.Bootstrapped, error)
	UpdateAdmin(ctx context.Context, tenantID, adminID string, ch store.AdminChange, actor store.AuditActor) (store.TenantAdmin, error)
	ResetAdminTwoFactor(ctx context.Context, tenantID, adminID string, actor store.AuditActor) error
	CreatePasswordReset(ctx context.Context, tenantID, adminID string, tokenHash []byte, expires time.Time, actor store.AuditActor) (string, error)
	UsePasswordReset(ctx context.Context, tokenHash []byte, passwordHash string, now time.Time) (string, error)
}

// Reset link lifetimes: an invitation waits longer than a reset.
const (
	resetLinkTTL  = 24 * time.Hour
	inviteLinkTTL = 72 * time.Hour
)

func registerOrgRoutes(mux *http.ServeMux, opts Options) {
	if opts.Org == nil || opts.Auth == nil {
		return
	}
	org := func(h func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
		return requireWriteOrigin(requireCap(opts, auth.CapOrgManage, "role cannot manage sites and groups", h), opts)
	}
	admins := func(h func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
		return requireWriteOrigin(requireCap(opts, auth.CapAdminsManage, "only an owner can manage admins", h), opts)
	}
	mux.Handle("POST /v1/sites", org(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleCreateSite(w, r, opts, s) }))
	mux.Handle("PATCH /v1/sites/{id}", org(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleUpdateSite(w, r, opts, s) }))
	mux.Handle("DELETE /v1/sites/{id}", org(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		orgResult(w, opts.Org.DeleteSite(r.Context(), s.TenantID, r.PathValue("id"), sessionActor(s)), "site")
	}))
	mux.Handle("POST /v1/groups", org(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleCreateGroup(w, r, opts, s) }))
	mux.Handle("PATCH /v1/groups/{id}", org(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleUpdateGroup(w, r, opts, s) }))
	mux.Handle("DELETE /v1/groups/{id}", org(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		orgResult(w, opts.Org.DeleteGroup(r.Context(), s.TenantID, r.PathValue("id"), sessionActor(s)), "group")
	}))
	mux.Handle("GET /v1/admins", requireCap(opts, auth.CapAdminsManage, "only an owner can manage admins", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		list, err := opts.Org.ListTenantAdmins(r.Context(), s.TenantID)
		if err != nil {
			writeStoreError(w, "list admins", err)
			return
		}
		out := struct {
			Admins []tenantAdminDTO `json:"admins"`
		}{Admins: make([]tenantAdminDTO, 0, len(list))}
		for _, a := range list {
			out.Admins = append(out.Admins, toTenantAdminDTO(a, opts.Now()))
		}
		writeJSON(w, http.StatusOK, out)
	}))
	mux.Handle("POST /v1/admins", admins(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleCreateAdmin(w, r, opts, s) }))
	mux.Handle("PATCH /v1/admins/{id}", admins(func(w http.ResponseWriter, r *http.Request, s store.Session) { handleUpdateAdmin(w, r, opts, s) }))
	mux.Handle("POST /v1/admins/{id}/password-reset", admins(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		link, emailed, mailErr, err := issueResetLink(r, opts, s, r.PathValue("id"), resetLinkTTL, false)
		if err != nil {
			orgResult(w, err, "admin")
			return
		}
		writeJSON(w, http.StatusOK, resetLinkResponse{ResetURL: link, Emailed: emailed, EmailError: mailErr})
	}))
	mux.Handle("POST /v1/admins/{id}/2fa/reset", admins(func(w http.ResponseWriter, r *http.Request, s store.Session) {
		orgResult(w, opts.Org.ResetAdminTwoFactor(r.Context(), s.TenantID, r.PathValue("id"), sessionActor(s)), "admin")
	}))
	// The link's owner has no session; the token is the credential.
	mux.Handle("POST /v1/auth/password-reset", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleUsePasswordReset(w, r, opts)
	}), opts))
}

type tenantAdminDTO struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	DisplayName   string `json:"display_name"`
	Role          string `json:"role"`
	Active        bool   `json:"active"`
	TwoFactor     bool   `json:"two_factor"`
	InstanceAdmin bool   `json:"instance_admin"`
	Locked        bool   `json:"locked"`
	CreatedAt     string `json:"created_at"`
}

func toTenantAdminDTO(a store.TenantAdmin, now time.Time) tenantAdminDTO {
	return tenantAdminDTO{ID: a.ID, Email: a.Email, DisplayName: a.DisplayName, Role: a.Role, Active: a.Active,
		TwoFactor: a.TwoFactor, InstanceAdmin: a.InstanceAdm, Locked: a.LockedUntil != nil && now.Before(*a.LockedUntil),
		CreatedAt: formatTime(a.CreatedAt)}
}

type resetLinkResponse struct {
	// ResetURL is shown once, and only when the link could not be emailed.
	ResetURL   string `json:"reset_url,omitempty"`
	Emailed    bool   `json:"emailed"`
	EmailError string `json:"email_error,omitempty"`
}

// orgResult answers a write that returns only an error.
func orgResult(w http.ResponseWriter, err error, what string) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrSiteNotFound), errors.Is(err, store.ErrGroupNotFound), errors.Is(err, store.ErrAdminNotFound):
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: what + " not found"})
	case errors.Is(err, store.ErrInUse):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "in_use", Reason: "the " + what + " is still in use (devices, groups, operators, tokens or policy history point at it)"})
	case errors.Is(err, store.ErrDuplicate):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "a " + what + " with this name already exists"})
	case errors.Is(err, store.ErrLastOwner):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "last_owner", Reason: "the last active owner cannot be demoted or deactivated; make another admin owner first"})
	default:
		writeStoreError(w, "manage "+what, err)
	}
}

func decodeStrict(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a known JSON object"})
		return false
	}
	return true
}

func badRequest(w http.ResponseWriter, reason string) {
	writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
}

func validName(v string) bool { n := len(strings.TrimSpace(v)); return n > 0 && n <= 200 }

// sha256Of is the stored form of a one-time link token.
func sha256Of(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func validZone(v string) bool {
	_, err := time.LoadLocation(v)
	return err == nil && v != "" && v != "Local"
}

type optionalField[T any] struct {
	Set bool
	Val *T
}

func (o *optionalField[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		o.Val = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Val = &v
	return nil
}

func handleCreateSite(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		Name      string   `json:"name"`
		TimeZone  string   `json:"time_zone"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		RadiusM   *int     `json:"radius_m"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if !validName(in.Name) || !validZone(in.TimeZone) {
		badRequest(w, "name must be 1-200 characters and time_zone an IANA name such as Asia/Jakarta")
		return
	}
	var fence *store.SiteGeofence
	if in.Latitude != nil || in.Longitude != nil || in.RadiusM != nil {
		if in.Latitude == nil || in.Longitude == nil || in.RadiusM == nil {
			badRequest(w, "latitude, longitude, and radius_m must all be set together or all omitted")
			return
		}
		g := store.SiteGeofence{Latitude: *in.Latitude, Longitude: *in.Longitude, RadiusM: *in.RadiusM}
		if err := store.ValidSiteGeofence(g); err != nil {
			badRequest(w, err.Error())
			return
		}
		fence = &g
	}
	if fence != nil && !editionGate(opts, w, r, s, "geofence") {
		return
	}
	site, err := opts.Org.CreateSiteWithGeofence(r.Context(), s.TenantID, in.Name, in.TimeZone, fence, sessionActor(s))
	if err != nil {
		orgResult(w, err, "site")
		return
	}
	writeJSON(w, http.StatusCreated, toSiteDTO(site))
}

func handleUpdateSite(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		Name      *string                `json:"name"`
		TimeZone  *string                `json:"time_zone"`
		Latitude  optionalField[float64] `json:"latitude"`
		Longitude optionalField[float64] `json:"longitude"`
		RadiusM   optionalField[int]     `json:"radius_m"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if (in.Name != nil && !validName(*in.Name)) || (in.TimeZone != nil && !validZone(*in.TimeZone)) {
		badRequest(w, "name must be 1-200 characters and time_zone an IANA name such as Asia/Jakarta")
		return
	}
	ch := store.SiteChange{Name: in.Name, TimeZone: in.TimeZone}
	if in.Latitude.Set || in.Longitude.Set || in.RadiusM.Set {
		if !in.Latitude.Set || !in.Longitude.Set || !in.RadiusM.Set {
			badRequest(w, "latitude, longitude, and radius_m must all be provided together")
			return
		}
		switch {
		case in.Latitude.Val == nil && in.Longitude.Val == nil && in.RadiusM.Val == nil:
			ch.ClearGeofence = true
		case in.Latitude.Val != nil && in.Longitude.Val != nil && in.RadiusM.Val != nil:
			g := store.SiteGeofence{Latitude: *in.Latitude.Val, Longitude: *in.Longitude.Val, RadiusM: *in.RadiusM.Val}
			if err := store.ValidSiteGeofence(g); err != nil {
				badRequest(w, err.Error())
				return
			}
			ch.Geofence = &g
		default:
			badRequest(w, "latitude, longitude, and radius_m must all be set together or all null")
			return
		}
	}
	if ch.Geofence != nil && !editionGate(opts, w, r, s, "geofence") {
		return
	}
	site, err := opts.Org.UpdateSite(r.Context(), s.TenantID, r.PathValue("id"), ch, sessionActor(s))
	if err != nil {
		orgResult(w, err, "site")
		return
	}
	writeJSON(w, http.StatusOK, toSiteDTO(site))
}

func handleCreateGroup(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		SiteID     string `json:"site_id"`
		Name       string `json:"name"`
		DeviceMode string `json:"device_mode"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if in.DeviceMode == "" {
		in.DeviceMode = "dedicated"
	}
	if !ids.IsUUID(in.SiteID) || !validName(in.Name) || !slices.Contains(store.DeviceModes, in.DeviceMode) {
		badRequest(w, "site_id must be a UUID, name 1-200 characters, device_mode one of "+strings.Join(store.DeviceModes, ", "))
		return
	}
	// Shared devices are Shift Mode (editions.md).
	if in.DeviceMode != "dedicated" && !requireEdition(opts, w, r, s, "shift_mode") {
		return
	}
	g, _, err := opts.Org.CreateGroup(r.Context(), s.TenantID, in.SiteID, in.Name, in.DeviceMode, sessionActor(s))
	if err != nil {
		if strings.Contains(err.Error(), "referenced row does not exist") {
			badRequest(w, "site not found")
			return
		}
		orgResult(w, err, "group")
		return
	}
	writeJSON(w, http.StatusCreated, groupDTO{ID: g.ID, SiteID: ids.Normalize(in.SiteID), Name: g.Name, DeviceMode: in.DeviceMode})
}

func handleUpdateGroup(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		Name       *string `json:"name"`
		DeviceMode *string `json:"device_mode"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if (in.Name != nil && !validName(*in.Name)) || (in.DeviceMode != nil && !slices.Contains(store.DeviceModes, *in.DeviceMode)) {
		badRequest(w, "name must be 1-200 characters and device_mode one of "+strings.Join(store.DeviceModes, ", "))
		return
	}
	if in.DeviceMode != nil && *in.DeviceMode != "dedicated" {
		same, err := keepsDeviceMode(r, opts, s.TenantID, r.PathValue("id"), *in.DeviceMode)
		if err != nil {
			writeStoreError(w, "read group", err)
			return
		}
		if !same && !requireEdition(opts, w, r, s, "shift_mode") {
			return
		}
	}
	g, err := opts.Org.UpdateGroup(r.Context(), s.TenantID, r.PathValue("id"), in.Name, in.DeviceMode, sessionActor(s))
	if err != nil {
		orgResult(w, err, "group")
		return
	}
	writeJSON(w, http.StatusOK, groupDTO{ID: g.ID, SiteID: g.SiteID, Name: g.Name, DeviceMode: g.DeviceMode})
}

// handleCreateAdmin invites an admin: the account starts with a random password nobody
// knows, and a one-time link (emailed when SMTP is set, otherwise shown once) lets the new
// admin choose one. The inviting owner never learns the password.
func handleCreateAdmin(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	email := auth.NormalizeEmail(in.Email)
	if !adminEmailRE.MatchString(email) || !validName(in.DisplayName) || !slices.Contains(store.AdminRoles, in.Role) {
		badRequest(w, "email must be a valid address, display_name 1-200 characters, role one of "+strings.Join(store.AdminRoles, ", "))
		return
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		writeStoreError(w, "generate password", err)
		return
	}
	hash, err := auth.HashPassword(base64.RawURLEncoding.EncodeToString(random))
	if err != nil {
		writeStoreError(w, "hash password", err)
		return
	}
	created, err := opts.Org.CreateAdmin(r.Context(), s.TenantID, email, strings.TrimSpace(in.DisplayName), in.Role, hash, sessionActor(s))
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "an admin with this email already exists"})
			return
		}
		orgResult(w, err, "admin")
		return
	}
	link, emailed, mailErr, err := issueResetLink(r, opts, s, created.ID, inviteLinkTTL, true)
	if err != nil {
		orgResult(w, err, "admin")
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Admin tenantAdminDTO `json:"admin"`
		resetLinkResponse
	}{Admin: tenantAdminDTO{ID: created.ID, Email: email, DisplayName: strings.TrimSpace(in.DisplayName), Role: in.Role, Active: true,
		CreatedAt: formatTime(opts.Now())}, resetLinkResponse: resetLinkResponse{ResetURL: link, Emailed: emailed, EmailError: mailErr}})
}

func handleUpdateAdmin(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var in struct {
		Role        *string `json:"role"`
		DisplayName *string `json:"display_name"`
		Active      *bool   `json:"active"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	if (in.Role != nil && !slices.Contains(store.AdminRoles, *in.Role)) || (in.DisplayName != nil && !validName(*in.DisplayName)) {
		badRequest(w, "role must be one of "+strings.Join(store.AdminRoles, ", ")+" and display_name 1-200 characters")
		return
	}
	a, err := opts.Org.UpdateAdmin(r.Context(), s.TenantID, r.PathValue("id"), store.AdminChange{Role: in.Role, DisplayName: in.DisplayName, Active: in.Active}, sessionActor(s))
	if err != nil {
		orgResult(w, err, "admin")
		return
	}
	writeJSON(w, http.StatusOK, toTenantAdminDTO(a, opts.Now()))
}

// issueResetLink records a one-time link and delivers it: by email when SMTP is set (the
// link is then not returned), otherwise it is returned once for the owner to hand over.
func issueResetLink(r *http.Request, opts Options, s store.Session, adminID string, ttl time.Duration, invite bool) (link string, emailed bool, mailErr string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", false, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	email, err := opts.Org.CreatePasswordReset(ctx, s.TenantID, adminID, sha256Of(token), opts.Now().Add(ttl), sessionActor(s))
	if err != nil {
		return "", false, "", err
	}
	link = dashboardBase(r, opts) + "/#/reset-password?token=" + token
	if opts.InstanceSettings != nil && opts.InstanceSettings.Current().EmailReady() {
		cur := opts.InstanceSettings.Current()
		sender := notify.Live(func() notify.Transports {
			return notify.Transports{SMTPAddr: cur.SMTPAddr, SMTPFrom: cur.SMTPFrom, SMTPUser: cur.SMTPUser, SMTPPass: cur.SMTPPassword}
		})
		subject, intro := "[Cendoryx] Reset your password", "A password reset was requested for your Cendoryx account by "+s.Email+"."
		if invite {
			subject, intro = "[Cendoryx] Your administrator account", s.Email+" created a Cendoryx administrator account for you."
		}
		// The expiry reads on the organisation's clock, like its other messages.
		zone := time.FixedZone("WIB", 7*3600)
		if z, ok := opts.Org.(interface {
			NoticeLocation(context.Context, string) *time.Location
		}); ok {
			zone = z.NoticeLocation(ctx, s.TenantID)
		}
		body := intro + "\n\nChoose your password here (the link works once and expires " + opts.Now().Add(ttl).In(zone).Format("2006-01-02 15:04 MST") + "):\n\n" + link + "\n"
		mctx, mcancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer mcancel()
		if err := sender.Send(mctx, notify.Message{Channel: "email", Destination: email, Subject: subject, Body: body}); err != nil {
			slog.Warn("reset link email failed; showing the link instead", "error", err)
			return link, false, err.Error(), nil
		}
		return "", true, "", nil
	}
	return link, false, "", nil
}

// dashboardBase is where links point: the configured dashboard URL, else the admin's own
// browser origin, else this request's host.
func dashboardBase(r *http.Request, opts Options) string {
	if opts.Network != nil {
		if u := strings.TrimRight(opts.Network.DashboardURL(), "/"); u != "" {
			return u
		}
	}
	if o := r.Header.Get("Origin"); o != "" {
		return strings.TrimRight(o, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + strings.ToLower(r.Host)
}

func handleUsePasswordReset(w http.ResponseWriter, r *http.Request, opts Options) {
	key := "reset:" + clientKey(r, opts)
	if opts.LoginLimiter != nil {
		if ok, retry := opts.LoginLimiter.Take(key); !ok {
			writeTooManyRequests(w, retry)
			return
		}
	}
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	email, err := opts.Org.UsePasswordReset(ctx, sha256Of(strings.TrimSpace(in.Token)), hash, opts.Now())
	if errors.Is(err, store.ErrResetInvalid) {
		writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "this link is not valid any more; ask an owner for a new one"})
		return
	}
	if err != nil {
		writeStoreError(w, "use password reset", err)
		return
	}
	if opts.LoginLimiter != nil {
		opts.LoginLimiter.Refund(key)
	}
	writeJSON(w, http.StatusOK, struct {
		Status string `json:"status"`
		Email  string `json:"email"`
	}{Status: "password_set", Email: email})
}

// keepsDeviceMode reports whether the group already has this mode, so resending it is not
// a new use of Shift Mode. A failed read is reported, never turned into an edition refusal.
func keepsDeviceMode(r *http.Request, opts Options, tenantID, groupID, mode string) (bool, error) {
	if opts.Taxonomy == nil {
		return false, nil
	}
	g, err := findGroup(r.Context(), opts, tenantID, groupID)
	if errors.Is(err, store.ErrGroupNotFound) {
		return false, nil
	}
	return err == nil && g.DeviceMode == mode, err
}
