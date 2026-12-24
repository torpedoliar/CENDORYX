package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerInstanceSettingsRoutes mounts the installation settings (pilot plan Task 2).
// Only an instance admin may read or change them: they configure the server itself, not
// one tenant. Secrets are write-only — GET reports whether they are set, never the value.
func registerInstanceSettingsRoutes(mux *http.ServeMux, opts Options) {
	if opts.InstanceSettings == nil || opts.Auth == nil {
		return
	}
	svc := opts.InstanceSettings
	mux.Handle("GET /v1/instance/settings", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		writeJSON(w, http.StatusOK, svc.Public())
	}))
	mux.Handle("PUT /v1/instance/settings", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handlePutInstanceSettings(w, r, svc, s)
	}), opts))
	mux.Handle("POST /v1/instance/settings/test", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleTestNotification(w, r, svc, s)
	}), opts))
}

// requireInstanceAdmin fails closed: a session without the flag is refused before any
// handler work.
func requireInstanceAdmin(opts Options, next func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
	return requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !s.InstanceAdmin {
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "only an instance admin can change the installation settings"})
			return
		}
		next(w, r, s)
	})
}

// instanceSettingsPatch is the PUT body: every field optional; a secret set to "" clears it.
type instanceSettingsPatch struct {
	SMTPAddr             *string `json:"smtp_addr"`
	SMTPFrom             *string `json:"smtp_from"`
	SMTPUser             *string `json:"smtp_user"`
	SMTPPassword         *string `json:"smtp_password"`
	TelegramBotToken     *string `json:"telegram_bot_token"`
	AlertEmailTo         *string `json:"alert_email_to"`
	AlertTelegramChatID  *string `json:"alert_telegram_chat_id"`
	SessionHours         *int    `json:"session_hours"`
	LoginMaxAttempts     *int    `json:"login_max_attempts"`
	LoginLockSeconds     *int    `json:"login_lock_seconds"`
	LoginLockMaxSeconds  *int    `json:"login_lock_max_seconds"`
	LoginIPBurst         *int    `json:"login_ip_burst"`
	LoginIPPerMinute     *int    `json:"login_ip_per_minute"`
	CustodyRetentionDays *int    `json:"custody_retention_days"`
	// Network (Task 3).
	DashboardURL            *string `json:"dashboard_url"`
	DashboardInternalURL    *string `json:"dashboard_internal_url"`
	AgentHost               *string `json:"agent_host"`
	AgentExtraHosts         *string `json:"agent_extra_hosts"`
	TrustedProxies          *string `json:"trusted_proxies"`
	AgentAPKCAPEM           *string `json:"agent_apk_ca_pem"`
	EnrollPerTokenPerMinute *int    `json:"enroll_per_token_per_minute"`
	EnrollGlobalPerMinute   *int    `json:"enroll_global_per_minute"`
	// Backup (Task 9).
	BackupEnabled        *bool   `json:"backup_enabled"`
	BackupTime           *string `json:"backup_time"`
	BackupDir            *string `json:"backup_dir"`
	BackupRetentionCount *int    `json:"backup_retention_count"`
	BackupPassphrase     *string `json:"backup_passphrase"`
	// Updates & agent rollout (Task 16).
	UpdatesWindowEnabled      *bool   `json:"updates_window_enabled"`
	UpdatesWindowTime         *string `json:"updates_window_time"`
	UpdatesChannel            *string `json:"updates_channel"`
	AgentUpdateChannel        *string `json:"agent_update_channel"`
	AgentUpdateRolloutPercent *int    `json:"agent_update_rollout_percent"`
	// Central console task policy (Item 258, Task 9).
	CentralAutoApproveSyncLicense *bool   `json:"central_auto_approve_sync_license"`
	CentralAutoApproveBackup      *bool   `json:"central_auto_approve_backup"`
	CentralAutoApproveUpgrade     *bool   `json:"central_auto_approve_upgrade"`
	CentralMaintenanceWindowOn    *bool   `json:"central_maintenance_window_enabled"`
	CentralMaintenanceWindowStart *string `json:"central_maintenance_window_start"`
	CentralMaintenanceWindowEnd   *string `json:"central_maintenance_window_end"`
	CentralMaintenanceWindowTZ    *string `json:"central_maintenance_window_timezone"`
}

func handlePutInstanceSettings(w http.ResponseWriter, r *http.Request, svc *settings.Service, s store.Session) {
	var in instanceSettingsPatch
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a known settings object"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// The wizard's loopback rule, for new values only: devices cannot reach such an address.
	if in.AgentHost != nil {
		if h := strings.TrimSpace(*in.AgentHost); h != "" && h != svc.Current().AgentHost && isLocalOrUnspecifiedHost(splitHostOptionalPort(h)) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "agent host cannot be localhost, loopback, or an unspecified address"})
			return
		}
	}
	actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
	_, err := svc.Apply(ctx, settings.Patch{
		SMTPAddr: in.SMTPAddr, SMTPFrom: in.SMTPFrom, SMTPUser: in.SMTPUser, SMTPPassword: in.SMTPPassword,
		TelegramBotToken: in.TelegramBotToken, AlertEmailTo: in.AlertEmailTo, AlertTelegramChatID: in.AlertTelegramChatID,
		SessionHours: in.SessionHours, LoginMaxAttempts: in.LoginMaxAttempts, LoginLockSeconds: in.LoginLockSeconds,
		LoginLockMaxSeconds: in.LoginLockMaxSeconds, LoginIPBurst: in.LoginIPBurst, LoginIPPerMinute: in.LoginIPPerMinute,
		CustodyRetentionDays: in.CustodyRetentionDays,
		DashboardURL:         in.DashboardURL, DashboardInternalURL: in.DashboardInternalURL, AgentHost: in.AgentHost,
		AgentExtraHosts: in.AgentExtraHosts, TrustedProxies: in.TrustedProxies, AgentAPKCAPEM: in.AgentAPKCAPEM,
		EnrollPerTokenPerMinute: in.EnrollPerTokenPerMinute, EnrollGlobalPerMinute: in.EnrollGlobalPerMinute,
		BackupEnabled: in.BackupEnabled, BackupTime: in.BackupTime, BackupDir: in.BackupDir,
		BackupRetentionCount: in.BackupRetentionCount, BackupPassphrase: in.BackupPassphrase,
		UpdatesWindowEnabled: in.UpdatesWindowEnabled, UpdatesWindowTime: in.UpdatesWindowTime,
		UpdatesChannel: in.UpdatesChannel, AgentUpdateChannel: in.AgentUpdateChannel,
		AgentUpdateRolloutPercent:     in.AgentUpdateRolloutPercent,
		CentralAutoApproveSyncLicense: in.CentralAutoApproveSyncLicense, CentralAutoApproveBackup: in.CentralAutoApproveBackup,
		CentralAutoApproveUpgrade: in.CentralAutoApproveUpgrade, CentralMaintenanceWindowOn: in.CentralMaintenanceWindowOn,
		CentralMaintenanceWindowStart: in.CentralMaintenanceWindowStart, CentralMaintenanceWindowEnd: in.CentralMaintenanceWindowEnd,
		CentralMaintenanceWindowTimezone: in.CentralMaintenanceWindowTZ,
	}, "admin:"+s.Email, store.SettingsAudit{TenantID: s.TenantID, Actor: actor})
	var ve *settings.ValidationError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, svc.Public())
	case errors.As(err, &ve):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: ve.Reason})
	case errors.Is(err, settings.ErrNoMasterKey):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "this installation has no master key, so secrets cannot be stored"})
	default:
		writeStoreError(w, "update instance settings", err)
	}
}

type testNotificationRequest struct {
	Channel     string `json:"channel"`
	Destination string `json:"destination"`
}

// handleTestNotification sends one message through the CURRENT transport right now and
// answers with the relay's error, so an admin sees "authentication failed" instead of
// waiting for an alert that never arrives. The error text carries no secret (notify).
func handleTestNotification(w http.ResponseWriter, r *http.Request, svc *settings.Service, s store.Session) {
	var in testNotificationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed body"})
		return
	}
	in.Destination = strings.TrimSpace(in.Destination)
	cur := svc.Current()
	switch in.Channel {
	case "email":
		if _, err := mail.ParseAddress(in.Destination); err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "destination must be an email address"})
			return
		}
		if !cur.EmailReady() {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "SMTP server and sender address are not set"})
			return
		}
	case "telegram":
		if in.Destination == "" || len(in.Destination) > 64 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "destination must be a Telegram chat id"})
			return
		}
		if !cur.TelegramReady() {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "the Telegram bot token is not set"})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "channel must be email or telegram"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sender := notify.Live(func() notify.Transports {
		return notify.Transports{SMTPAddr: cur.SMTPAddr, SMTPFrom: cur.SMTPFrom, SMTPUser: cur.SMTPUser,
			SMTPPass: cur.SMTPPassword, TelegramBotToken: cur.TelegramBotToken}
	})
	err := sender.Send(ctx, notify.Message{Channel: in.Channel, Destination: in.Destination,
		Subject: "[Cendoryx] test notification", Body: "This is a test message sent from the Cendoryx settings by " + s.Email + "."})
	if err != nil {
		slog.Info("test notification failed", "channel", in.Channel, "error", err)
		writeJSON(w, http.StatusBadGateway, statusResponse{Status: "delivery_failed", Reason: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "sent"})
}
