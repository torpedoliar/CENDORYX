package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// requireDevice authenticates the agent by its device credential, never by a cookie. An
// mTLS client certificate wins over a bearer header when both could be present: the cert
// is the stronger credential and its fingerprint resolves the device (ADR 0043); the
// bearer remains the fallback during the sunset. Every failure is the same 401 so a
// caller cannot tell an unknown credential from a revoked one.
//
// A device under release is refused here by default (ADR 0067). The answer is 409 because a
// 401, 403, 404 or 410 would make the agent give up before it lifted its restrictions.
func requireDevice(opts Options, next func(http.ResponseWriter, *http.Request, store.EnrolledDevice)) http.Handler {
	return requireDeviceOrReleasing(opts, func(w http.ResponseWriter, r *http.Request, dev store.EnrolledDevice) {
		if dev.Releasing {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "releasing", Reason: "the device is being released"})
			return
		}
		next(w, r, dev)
	})
}

// requireDeviceOrReleasing is the allowlist: only the policy, heartbeat, signal and command
// poll may use it.
func requireDeviceOrReleasing(opts Options, next func(http.ResponseWriter, *http.Request, store.EnrolledDevice)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release, ok := enterAgentGate(r.Context(), opts.agentSlots)
		if !ok && r.Pattern != agentAckPattern {
			w.Header().Set("Retry-After", "5")
			writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "server is busy; try again later"})
			return
		}
		defer release()
		r = r.WithContext(context.WithValue(r.Context(), agentSlotKey{}, release))
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var dev store.EnrolledDevice
		var err error
		if certDER := deviceCertDER(r); len(certDER) > 0 {
			if os.Getenv("CENDORYX_DEBUG_CERT_AUTH") == "1" {
				sum := sha256.Sum256(certDER)
				slog.Info("device cert presented", "sha256", hex.EncodeToString(sum[:]))
			}
			dev, err = opts.Enrollment.AuthenticateDeviceByCert(ctx, certDER, opts.Now())
		} else {
			if os.Getenv("CENDORYX_DEBUG_CERT_AUTH") == "1" {
				slog.Info("device request WITHOUT a client certificate")
			}
			if opts.RequireAgentCert {
				// The bearer path is retired: enrollment is the only token-based step, and
				// every device endpoint under requireDevice needs mTLS (ADR 0032 §5).
				writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "client certificate required"})
				return
			}
			raw := bearerToken(r)
			if raw == "" {
				writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "device credential required"})
				return
			}
			dev, err = opts.Enrollment.AuthenticateDevice(ctx, raw, opts.Now())
		}
		if err != nil {
			if !errors.Is(err, store.ErrDeviceUnauthenticated) {
				// Our fault (database restart, pool exhausted, timeout), not the device's: a
				// 401 here would make every agent drop its credential and strand the fleet.
				// 503 is retryable; the agent keeps its identity and tries again.
				slog.Error("device authentication failed", "error", err)
				w.Header().Set("Retry-After", "30")
				writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "try again later"})
				return
			}
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "device credential required"})
			return
		}
		next(w, r, dev)
	})
}

// deviceCertDER returns the verified peer certificate DER, empty when the request did not
// negotiate mTLS or carried no client certificate.
func deviceCertDER(r *http.Request) []byte {
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		return r.TLS.PeerCertificates[0].Raw
	}
	return nil
}

type heartbeatRequest struct {
	BatteryPercent   *int   `json:"battery_percent"`
	StorageFreeBytes *int64 `json:"storage_free_bytes"`
	AgentVersion     string `json:"agent_version"`
	// Hardware refresh facts (roadmap Fase 1): nil means the device did not report it, so
	// an older agent never erases the last known value.
	OsVersion         *string `json:"os_version"`
	SecurityPatch     *string `json:"security_patch"`
	BatteryCycleCount *int    `json:"battery_cycle_count"`
	Charging          *bool   `json:"charging"`
	// AgentVersionCode (T8): the numeric build the device runs; the server compares it
	// against the stable agent lane to decide agent_update_required.
	AgentVersionCode  *int64 `json:"agent_version_code"`
	PolicyVersionSeen *int64 `json:"policy_version_seen"`
	// AppliedPolicyVersion, PolicyApplyState and PolicyRuleStatus carry the enforcement
	// report (ADR 0041). PolicyRuleStatus is validated here and stored as the device's
	// policy_apply_detail, so the dashboard never renders agent-authored JSON verbatim.
	AppliedPolicyVersion *int64               `json:"applied_policy_version"`
	PolicyApplyState     string               `json:"policy_apply_state"`
	PolicyRuleStatus     []policyRuleStatusIn `json:"policy_rule_status"`
	// Identity and network inventory (Task 19). Nil = not readable on this device.
	IMEI      *string `json:"imei"`
	MEID      *string `json:"meid"`
	WifiMAC   *string `json:"wifi_mac"`
	WifiSSID  *string `json:"wifi_ssid"`
	IPAddress *string `json:"ip_address"`
	Carrier   *string `json:"carrier"`
	SignalDBM *int    `json:"signal_dbm"`
	// ControlAvailable (Task 23) indicates accessibility remote control readiness.
	ControlAvailable *bool `json:"control_available"`
	// AgentCapabilities (migration 0057) declares explicit agent feature tokens.
	AgentCapabilities []string `json:"agent_capabilities"`
	// SDKInt and SupportedABIs (migration 0058) carry device SDK and ABI facts.
	SDKInt        *int     `json:"sdk_int"`
	SupportedABIs []string `json:"supported_abis"`
	// KioskPauseRemainingMs (migration 0060) carries remaining kiosk exit pause ms (0 = unpaused).
	KioskPauseRemainingMs *int64 `json:"kiosk_pause_remaining_ms"`
}

var (
	imeiPattern       = regexp.MustCompile(`^[0-9]{14,16}$`)
	meidPattern       = regexp.MustCompile(`^[0-9A-F]{14}$`)
	macPattern        = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
	capabilityPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	abiPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

const (
	maxAgentCapabilities = 32
	maxSupportedABIs     = 16
)

func validateSupportedABIs(raw []string) ([]string, string) {
	if raw == nil {
		return nil, ""
	}
	if len(raw) > maxSupportedABIs {
		return nil, "supported_abis must hold at most 16 entries"
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, abi := range raw {
		if !abiPattern.MatchString(abi) {
			return nil, "supported_abis entry must match ^[A-Za-z0-9_-]{1,32}$"
		}
		if seen[abi] {
			continue
		}
		seen[abi] = true
		out = append(out, abi)
	}
	return out, ""
}

func validateAgentCapabilities(raw []string) ([]string, string) {
	if len(raw) == 0 {
		return []string{}, ""
	}
	if len(raw) > maxAgentCapabilities {
		return nil, "agent_capabilities must hold at most 32 entries"
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, capName := range raw {
		if !capabilityPattern.MatchString(capName) {
			return nil, "agent_capabilities entry must match ^[a-z][a-z0-9_]{0,63}$"
		}
		if seen[capName] {
			continue
		}
		seen[capName] = true
		out = append(out, capName)
	}
	return out, ""
}

// validateNetworkInventory checks the Task 19 facts at the trust boundary and normalises
// the MAC and MEID case, so search and the column constraints see one canonical form.
func validateNetworkInventory(req *heartbeatRequest) string {
	if req.IMEI != nil && !imeiPattern.MatchString(*req.IMEI) {
		return "imei must be 14 to 16 digits"
	}
	if req.MEID != nil {
		v := strings.ToUpper(*req.MEID)
		if !meidPattern.MatchString(v) {
			return "meid must be 14 hexadecimal characters"
		}
		req.MEID = &v
	}
	if req.WifiMAC != nil {
		v := strings.ToLower(*req.WifiMAC)
		if !macPattern.MatchString(v) {
			return "wifi_mac must be six colon-separated hex octets"
		}
		req.WifiMAC = &v
	}
	if req.WifiSSID != nil && (*req.WifiSSID == "" || len(*req.WifiSSID) > 32) {
		// 802.11 caps an SSID at 32 bytes; the agent's "<unknown ssid>" marker fits.
		return "wifi_ssid must be 1..32 bytes"
	}
	if req.IPAddress != nil {
		if _, err := netip.ParseAddr(*req.IPAddress); err != nil {
			return "ip_address must be an IPv4 or IPv6 address"
		}
	}
	if req.Carrier != nil && (strings.TrimSpace(*req.Carrier) == "" || len(*req.Carrier) > 64) {
		return "carrier must be 1..64 characters"
	}
	if req.SignalDBM != nil && (*req.SignalDBM < -150 || *req.SignalDBM > 0) {
		return "signal_dbm must be -150..0"
	}
	return ""
}

// policyRuleStatusIn is one rule outcome the agent reports. Bounds mirror the schema: the
// four supported rules plus forward-compat unknowns must never flood a heartbeat.
type policyRuleStatusIn struct {
	Rule   string `json:"rule"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// policyApplyStates are the version-level states; per-rule states live in ruleStates.
var policyApplyStates = map[string]bool{"pending": true, "applied": true, "partial": true}

var ruleStates = map[string]bool{"applied": true, "unsupported": true, "failed": true, "waiting": true}

// maxReportedRules bounds one report; the supported schema has four rules, and unknown
// future rules are counted generously rather than unbounded.
const maxReportedRules = 32

// buildApplyDetail validates the enforcement report and renders the jsonb the server is
// willing to store: an object of rule outcomes it understands, never raw agent JSON.
func buildApplyDetail(req heartbeatRequest) (detail string, ok bool) {
	if req.PolicyApplyState == "" && req.AppliedPolicyVersion == nil && len(req.PolicyRuleStatus) == 0 {
		return "", true
	}
	if req.AppliedPolicyVersion != nil && *req.AppliedPolicyVersion < 0 {
		return "applied_policy_version must not be negative", false
	}
	if req.PolicyApplyState != "" && !policyApplyStates[req.PolicyApplyState] {
		return "policy_apply_state must be pending, applied or partial", false
	}
	if len(req.PolicyRuleStatus) > maxReportedRules {
		return "policy_rule_status must hold at most 32 entries", false
	}
	rules := make([]map[string]string, 0, len(req.PolicyRuleStatus))
	for _, s := range req.PolicyRuleStatus {
		rule := strings.TrimSpace(s.Rule)
		if rule == "" || len(rule) > 64 {
			return "policy_rule_status rule must be 1..64 characters", false
		}
		if !ruleStates[s.State] {
			return "policy_rule_status state must be applied, unsupported, failed or waiting", false
		}
		reason := strings.TrimSpace(s.Reason)
		if len(reason) > 200 {
			reason = reason[:200]
		}
		entry := map[string]string{"rule": rule, "state": s.State}
		if reason != "" {
			entry["reason"] = reason
		}
		rules = append(rules, entry)
	}
	body, err := json.Marshal(map[string]any{"rules": rules})
	if err != nil {
		return "policy_rule_status could not be encoded", false
	}
	return string(body), true
}

const maxHeartbeatBody = 64 << 10

func handleAgentHeartbeat(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req heartbeatRequest
	// The enforcement report may carry 32 rules with a reason each (truncated to 200 chars
	// only after decoding), which overflows 4 KiB: a cut body failed to decode, the heartbeat
	// answered 400, and a device with several failing rules looked offline.
	dec := json.NewDecoder(io.LimitReader(r.Body, maxHeartbeatBody))
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed body"})
		return
	}
	if req.BatteryPercent != nil && (*req.BatteryPercent < 0 || *req.BatteryPercent > 100) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "battery_percent must be 0..100"})
		return
	}
	if req.StorageFreeBytes != nil && *req.StorageFreeBytes < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "storage_free_bytes must not be negative"})
		return
	}
	if req.PolicyVersionSeen != nil && *req.PolicyVersionSeen < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "policy_version_seen must not be negative"})
		return
	}
	if req.OsVersion != nil && (strings.TrimSpace(*req.OsVersion) == "" || len(*req.OsVersion) > 64) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "os_version must be 1..64 characters"})
		return
	}
	if req.SecurityPatch != nil && (strings.TrimSpace(*req.SecurityPatch) == "" || len(*req.SecurityPatch) > 32) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "security_patch must be 1..32 characters"})
		return
	}
	if req.BatteryCycleCount != nil && *req.BatteryCycleCount < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "battery_cycle_count must not be negative"})
		return
	}
	if req.SDKInt != nil && (*req.SDKInt < 26 || *req.SDKInt > 99) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "sdk_int must be 26..99"})
		return
	}
	if req.KioskPauseRemainingMs != nil && *req.KioskPauseRemainingMs < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "kiosk_pause_remaining_ms must not be negative"})
		return
	}
	if reason := validateNetworkInventory(&req); reason != "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
		return
	}
	caps, capErr := validateAgentCapabilities(req.AgentCapabilities)
	if capErr != "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: capErr})
		return
	}
	abis, abiErr := validateSupportedABIs(req.SupportedABIs)
	if abiErr != "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: abiErr})
		return
	}
	detail, ok := buildApplyDetail(req)
	if !ok {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: detail})
		return
	}
	// Only this report counts: a stored or earlier "applied" never finishes a release.
	released := dev.Releasing && req.AppliedPolicyVersion != nil && *req.AppliedPolicyVersion == store.NoPolicyVersion &&
		req.PolicyApplyState == "applied"
	var statePtr *string
	if req.PolicyApplyState != "" {
		statePtr = &req.PolicyApplyState
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	err := opts.Agent.RecordHeartbeat(ctx, dev.TenantID, dev.DeviceID, store.Heartbeat{
		BatteryPercent: req.BatteryPercent, StorageFreeBytes: req.StorageFreeBytes, AgentVersion: req.AgentVersion,
		OsVersion: req.OsVersion, SecurityPatch: req.SecurityPatch, BatteryCycleCount: req.BatteryCycleCount,
		Charging: req.Charging, AgentVersionCode: req.AgentVersionCode,
		PolicyVersionSeen:    storedPolicyVersion(req.PolicyVersionSeen),
		AppliedPolicyVersion: storedPolicyVersion(req.AppliedPolicyVersion), PolicyApplyState: statePtr,
		PolicyApplyDetail: stringPtr(detail),
		IMEI:              req.IMEI, MEID: req.MEID, WifiMAC: req.WifiMAC, WifiSSID: req.WifiSSID,
		IPAddress: req.IPAddress, Carrier: req.Carrier, SignalDBM: req.SignalDBM,
		ControlAvailable: req.ControlAvailable, AgentCapabilities: caps,
		SDKInt: req.SDKInt, SupportedABIs: abis,
		KioskPauseRemainingMs: req.KioskPauseRemainingMs,
		ReleaseConfirmed:      released,
	}, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("record heartbeat failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "heartbeat failed"})
		return
	}
	// heartbeatResponse answers the agent's heartbeat. DeviceMode drives the operator
	// screen: named Check In is only offered on shared_login groups (ADR 0009).
	// AgentUpdate (T8, ADR 0015): when the stable agent lane is newer than the reporting
	// device's numeric build code, the response carries the trusted update payload — the
	// same shape an install_app command carries, resolved server-side so the agent never
	// trusts a client-named package or hash. Confirmation is version evidence, not an ack:
	// the process dies reinstalling itself, and the NEXT heartbeat reports the new code.
	type agentUpdateDTO struct {
		ReleaseID   string `json:"release_id"`
		Package     string `json:"package"`
		VersionCode int64  `json:"version_code"`
		SHA256      string `json:"sha256"`
		SizeBytes   int64  `json:"size_bytes"`
		URL         string `json:"url"`
	}
	type heartbeatResponse struct {
		Status              string          `json:"status"`
		DeviceMode          string          `json:"device_mode"`
		AgentUpdateRequired bool            `json:"agent_update_required,omitempty"`
		AgentUpdate         *agentUpdateDTO `json:"agent_update,omitempty"`
	}
	resp := heartbeatResponse{Status: "ok", DeviceMode: dev.DeviceMode}
	if !dev.Releasing && opts.Apps != nil && opts.AgentPackage != "" && req.AgentVersionCode != nil {
		channel := "stable"
		rolloutPct := 100
		if opts.InstanceSettings != nil {
			s := opts.InstanceSettings.Current()
			if s.AgentUpdateChannel == "pilot" || s.AgentUpdateChannel == "stable" {
				channel = s.AgentUpdateChannel
			}
			rolloutPct = s.AgentUpdateRolloutPercent
		}
		if rel, ok := selectAgentRelease(ctx, opts.Apps, dev.TenantID, opts.AgentPackage, channel); ok &&
			rel.VersionCode > *req.AgentVersionCode &&
			deviceInRollout(dev.DeviceID, rel.VersionCode, rolloutPct) {
			resp.AgentUpdateRequired = true
			resp.AgentUpdate = &agentUpdateDTO{
				ReleaseID: rel.ID, Package: rel.Package, VersionCode: rel.VersionCode,
				SHA256: rel.SHA256, SizeBytes: rel.SizeBytes,
				URL: "/v1/agent/apps/" + rel.ID + "/apk",
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func selectAgentRelease(ctx context.Context, apps store.AppReleaseStore, tenantID, pkg, channel string) (store.APKRelease, bool) {
	stableRel, stableErr := apps.GetLatestReleaseForChannel(ctx, tenantID, pkg, "stable")
	if channel != "pilot" {
		return stableRel, stableErr == nil
	}
	pilotRel, pilotErr := apps.GetLatestReleaseForChannel(ctx, tenantID, pkg, "pilot")
	if pilotErr != nil {
		return stableRel, stableErr == nil
	}
	if stableErr != nil || pilotRel.VersionCode >= stableRel.VersionCode {
		return pilotRel, true
	}
	return stableRel, true
}

func deviceInRollout(deviceID string, versionCode int64, percent int) bool {
	if percent <= 0 {
		return false
	}
	if percent >= 100 {
		return true
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", ids.Normalize(deviceID), versionCode)))
	bucket := int(binary.BigEndian.Uint32(sum[:4]) % 100)
	return bucket < percent
}

type agentCommandDTO struct {
	ID        string         `json:"id"`
	DeviceID  string         `json:"device_id,omitempty"`
	Type      string         `json:"type"`
	Status    string         `json:"status,omitempty"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
	ExpiresAt string         `json:"expires_at"`
}

type claimCommandsResponse struct {
	Commands []agentCommandDTO `json:"commands"`
}

func toAgentCommandDTO(c store.AgentCommand) agentCommandDTO {
	payload := c.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return agentCommandDTO{ID: c.ID, DeviceID: c.DeviceID, Type: c.Type, Status: c.Status, Payload: payload,
		CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: c.ExpiresAt.UTC().Format(time.RFC3339)}
}

// handleClaimCommands hands over queued work and marks it sent, so a second poll does not
// deliver it again while the agent is executing it.
func handleClaimCommands(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "limit must be a positive integer"})
			return
		}
		if n > 50 {
			n = 50
		}
		limit = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if dev.Releasing {
		writeJSON(w, http.StatusOK, claimCommandsResponse{Commands: []agentCommandDTO{}})
		return
	}
	cmds, err := opts.Agent.ClaimCommands(ctx, dev.TenantID, dev.DeviceID, limit, opts.Now())
	if err != nil {
		slog.Error("claim commands failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not fetch commands"})
		return
	}
	out := claimCommandsResponse{Commands: make([]agentCommandDTO, 0, len(cmds))}
	for _, c := range cmds {
		out.Commands = append(out.Commands, toAgentCommandDTO(c))
	}
	writeJSON(w, http.StatusOK, out)
}

type ackRequest struct {
	Result string `json:"result"`
	Reason string `json:"reason"`
}

// handleAckCommand records what the device says happened. Re-acking an already succeeded
// command with succeeded is idempotent (200); other non-sent states conflict (409).
func handleAckCommand(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req ackRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed body"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c, err := opts.Agent.AcknowledgeCommand(ctx, dev.TenantID, dev.DeviceID, r.PathValue("id"), req.Result, req.Reason, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrCommandResult):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "result must be succeeded or failed"})
		case errors.Is(err, store.ErrCommandNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "command not found for this device"})
		case errors.Is(err, store.ErrCommandConflict):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "command is no longer active"})
		default:
			slog.Error("acknowledge command failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not record the result"})
		}
		return
	}
	writeJSON(w, http.StatusOK, toAgentCommandDTO(c))
}

func uint64Ptr(v *int64) *uint64 {
	if v == nil {
		return nil
	}
	n := uint64(*v)
	return &n
}

// storedPolicyVersion turns the wire marker of the empty policy back into 0, "no policy".
func storedPolicyVersion(v *int64) *uint64 {
	if v != nil && *v == store.NoPolicyVersion {
		return new(uint64)
	}
	return uint64Ptr(v)
}

// stringPtr maps an empty string to nil: an empty detail means "not reported", and the
// store must keep the previous value rather than cast "" to jsonb.
func stringPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
