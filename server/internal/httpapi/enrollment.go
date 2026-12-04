package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Enrollment token bounds (ADR 0029). The mockup offered 30/90 days and "no limit"; a
// bearer secret printed as a QR is now capped at a week and defaults to a single use.
const (
	defaultEnrollmentTTL = 24 * time.Hour
	maxEnrollmentTTL     = 7 * 24 * time.Hour
	minEnrollmentTTL     = time.Minute
	maxEnrollmentUses    = 10000
)

type enrollmentTokenDTO struct {
	ID            string  `json:"id"`
	GroupID       string  `json:"group_id"`
	ServerAddress string  `json:"server_address"`
	Status        string  `json:"status"`
	ExpiresAt     *string `json:"expires_at,omitempty"`
	MaxUses       *int    `json:"max_uses,omitempty"`
	UsesCount     int     `json:"uses_count"`
	RevokedAt     *string `json:"revoked_at,omitempty"`
	CreatedAt     string  `json:"created_at"`
	WifiSSID      string  `json:"wifi_ssid,omitempty"`
	WifiSecurity  string  `json:"wifi_security,omitempty"`
	WifiHidden    bool    `json:"wifi_hidden,omitempty"`
}

// issueEnrollmentResponse is the only place the raw token ever appears.
type issueEnrollmentResponse struct {
	enrollmentTokenDTO
	Token string `json:"token"`
	// ServerSPKIPins are the Agent Server CA pins the QR must carry (ADR 0042): a release
	// agent refuses https without them. Empty when the deployment did not configure them.
	ServerSPKIPins []string `json:"server_spki_pins,omitempty"`
	// AgentAPKURL/AgentAPKSignatureChecksum let the QR provision a factory-reset handset.
	// Omitted when the deployment hosts no release APK.
	AgentAPKURL               string `json:"agent_apk_url,omitempty"`
	AgentAPKSignatureChecksum string `json:"agent_apk_signature_checksum,omitempty"`
	// WifiPassword is echoed once, like the token, so the QR can carry it (Task 4). The
	// stored copy is sealed and never returned again.
	WifiPassword string `json:"wifi_password,omitempty"`
}

type listEnrollmentResponse struct {
	Tokens        []enrollmentTokenDTO `json:"tokens"`
	NextPageToken string               `json:"next_page_token"`
}

type issueEnrollmentRequest struct {
	GroupID    string `json:"group_id"`
	TTLSeconds *int64 `json:"ttl_seconds"`
	MaxUses    *int   `json:"max_uses"`
	// Wi-Fi the setup wizard joins before it downloads the agent (Task 4). Optional.
	WifiSSID     string `json:"wifi_ssid"`
	WifiPassword string `json:"wifi_password"`
	WifiSecurity string `json:"wifi_security"`
	WifiHidden   bool   `json:"wifi_hidden"`
}

// validateWifi checks the Wi-Fi fields against what Android's provisioning accepts and
// fills the security type: WPA with a password, open without.
func validateWifi(req *issueEnrollmentRequest) string {
	if req.WifiSSID == "" {
		if req.WifiPassword != "" || req.WifiSecurity != "" || req.WifiHidden {
			return "wifi_ssid is required with the other Wi-Fi fields"
		}
		return ""
	}
	if len(req.WifiSSID) > 32 || strings.ContainsFunc(req.WifiSSID, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "wifi_ssid must be 1-32 bytes without control characters"
	}
	if req.WifiSecurity == "" {
		req.WifiSecurity = "NONE"
		if req.WifiPassword != "" {
			req.WifiSecurity = "WPA"
		}
	}
	switch req.WifiSecurity {
	case "NONE":
		if req.WifiPassword != "" {
			return "an open network (wifi_security NONE) takes no password"
		}
	case "WPA":
		if len(req.WifiPassword) < 8 || len(req.WifiPassword) > 63 {
			return "a WPA password must be 8-63 characters"
		}
	case "WEP":
		if req.WifiPassword == "" || len(req.WifiPassword) > 64 {
			return "a WEP key must be 1-64 characters"
		}
	default:
		return "wifi_security must be WPA, WEP or NONE"
	}
	return ""
}

func toEnrollmentDTO(t store.EnrollmentToken, now time.Time) enrollmentTokenDTO {
	d := enrollmentTokenDTO{ID: t.ID, GroupID: t.GroupID, ServerAddress: t.ServerAddress, Status: t.Status(now),
		MaxUses: t.MaxUses, UsesCount: t.UsesCount, CreatedAt: formatTime(t.CreatedAt),
		WifiSSID: t.WifiSSID, WifiSecurity: t.WifiSecurity, WifiHidden: t.WifiHidden}
	if t.ExpiresAt != nil {
		s := formatTime(*t.ExpiresAt)
		d.ExpiresAt = &s
	}
	if t.RevokedAt != nil {
		s := formatTime(*t.RevokedAt)
		d.RevokedAt = &s
	}
	return d
}

func registerEnrollmentRoutes(mux *http.ServeMux, opts Options) {
	if opts.Enrollment == nil || opts.Auth == nil {
		return
	}
	const reason = "role cannot manage enrollment tokens"
	mux.Handle("GET /v1/enrollment/config", requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
		handleGetEnrollmentConfig(w, r, opts)
	}))
	mux.Handle("GET /v1/enrollment-tokens", requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListEnrollmentTokens(w, r, opts, s.TenantID)
	}))
	mux.Handle("GET /v1/enrollment-tokens/{id}/progress", requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		reader, ok := opts.Enrollment.(interface {
			EnrollmentBatchProgress(context.Context, string, string, int, string) (store.EnrollmentBatchProgress, error)
		})
		if !ok {
			writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "unavailable", Reason: "batch progress unavailable"})
			return
		}
		if id := r.PathValue("id"); !ids.IsUUID(id) {
			// Not found, not bad request: the same answer the token route gives, so a
			// malformed id cannot distinguish itself from a foreign one.
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "enrollment token not found"})
			return
		}
		q := r.URL.Query()
		size, err := parsePageSize(q.Get("page_size"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		page, err := reader.EnrollmentBatchProgress(ctx, s.TenantID, r.PathValue("id"), size, q.Get("page_token"))
		switch {
		case errors.Is(err, store.ErrEnrollmentNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "enrollment token not found"})
		case errors.Is(err, store.ErrInvalidToken):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
		case err != nil:
			writeStoreError(w, "read batch progress", err)
		default:
			rejections := page.RecentRejections
			if rejections == nil {
				rejections = []store.EnrollmentRejection{}
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, struct {
				Token             enrollmentTokenDTO            `json:"token"`
				ActiveDeviceCount int                           `json:"active_device_count"`
				Devices           []store.EnrollmentBatchDevice `json:"devices"`
				Rejections        []store.EnrollmentRejection   `json:"rejections"`
				NextPageToken     string                        `json:"next_page_token"`
			}{toEnrollmentDTO(page.Token, opts.Now()), page.ActiveDeviceCount, page.Devices, rejections, page.NextToken})
		}
	}))
	mux.Handle("POST /v1/enrollment-tokens", requireWriteOrigin(requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleIssueEnrollmentToken(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/enrollment-scripts", requireWriteOrigin(requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleIssueEnrollmentScript(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/enrollment-tokens/{id}/revoke", requireWriteOrigin(requireCap(opts, auth.CapEnrollmentIssue, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleRevokeEnrollmentToken(w, r, opts, s)
	}), opts))
}

func handleListEnrollmentTokens(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Enrollment.ListEnrollmentTokens(ctx, tenantID, pageSize, q.Get("page_token"))
	if err != nil {
		writeStoreError(w, "list enrollment tokens", err)
		return
	}
	now := opts.Now()
	out := listEnrollmentResponse{Tokens: make([]enrollmentTokenDTO, 0, len(page.Tokens)), NextPageToken: page.NextToken}
	for _, t := range page.Tokens {
		out.Tokens = append(out.Tokens, toEnrollmentDTO(t, now))
	}
	writeJSON(w, http.StatusOK, out)
}

func handleIssueEnrollmentToken(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req issueEnrollmentRequest
	if !decodeBody(w, r, 4<<10, &req, "body must be JSON with group_id and optional ttl_seconds, max_uses") {
		return
	}
	if !ids.IsUUID(req.GroupID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group_id must be a UUID"})
		return
	}
	ttl := defaultEnrollmentTTL
	if req.TTLSeconds != nil {
		secs := *req.TTLSeconds
		if secs < int64(minEnrollmentTTL/time.Second) || secs > int64(maxEnrollmentTTL/time.Second) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "ttl_seconds must be between 60 and 604800 (7 days)"})
			return
		}
		ttl = time.Duration(secs) * time.Second
	}
	maxUses := 1
	if req.MaxUses != nil {
		maxUses = *req.MaxUses
		if maxUses < 1 || maxUses > maxEnrollmentUses {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "max_uses must be between 1 and 10000"})
			return
		}
	}
	if reason := validateWifi(&req); reason != "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
		return
	}
	var sealedWifi []byte
	if req.WifiPassword != "" {
		if opts.SecretBox == nil {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "this installation has no master key, so a Wi-Fi password cannot be stored"})
			return
		}
		sealed, err := opts.SecretBox.Seal([]byte(req.WifiPassword), "enrollment_token.wifi_password")
		if err != nil {
			writeStoreError(w, "seal wifi password", err)
			return
		}
		sealedWifi = []byte(sealed)
	}
	raw, err := newEnrollmentToken()
	if err != nil {
		writeStoreError(w, "generate enrollment token", err)
		return
	}
	cfg := resolveProvisioningConfig(r, opts)
	srvAddr := cfg.AgentPublicURL
	if srvAddr == "" {
		srvAddr = serverAddress(r, opts)
	}
	now := opts.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	t, err := opts.Enrollment.IssueEnrollmentToken(ctx, s.TenantID, store.IssueEnrollment{
		GroupID: req.GroupID, ServerAddress: srvAddr, TokenHash: store.HashEnrollmentToken(raw),
		ExpiresAt: now.Add(ttl), MaxUses: maxUses,
		WifiSSID: req.WifiSSID, WifiPasswordSealed: sealedWifi, WifiSecurity: req.WifiSecurity, WifiHidden: req.WifiHidden,
	}, now, sessionActor(s))
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group not found"})
			return
		}
		writeStoreError(w, "issue enrollment token", err)
		return
	}
	writeJSON(w, http.StatusCreated, issueEnrollmentResponse{
		enrollmentTokenDTO: toEnrollmentDTO(t, now), Token: raw, ServerSPKIPins: cfg.ServerSPKIPins,
		AgentAPKURL: cfg.AgentAPKURL, AgentAPKSignatureChecksum: cfg.AgentAPKSignatureChecksum, WifiPassword: req.WifiPassword,
	})
}

func handleRevokeEnrollmentToken(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "enrollment token not found"})
		return
	}
	now := opts.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	t, err := opts.Enrollment.RevokeEnrollmentToken(ctx, s.TenantID, id, now, sessionActor(s))
	if err != nil {
		if errors.Is(err, store.ErrEnrollmentNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "enrollment token not found"})
			return
		}
		writeStoreError(w, "revoke enrollment token", err)
		return
	}
	writeJSON(w, http.StatusOK, toEnrollmentDTO(t, now))
}

// newEnrollmentToken returns a 256-bit random bearer token, URL-safe so it fits a QR
// payload unescaped.
func newEnrollmentToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// serverAddress is the base URL the agent must call. Production configures it
// (CENDORYX_AGENT_PUBLIC_URL, the mTLS device listener such as https://mdm.example:8443),
// because the dashboard request that issues the token arrives through a different
// listener and proxy. Without it (development) it is derived from that request.
func serverAddress(r *http.Request, opts Options) string {
	if u := opts.agentPublicURL(); u != "" {
		return u
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + strings.ToLower(r.Host)
}
