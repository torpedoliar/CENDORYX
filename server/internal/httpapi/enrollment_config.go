package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ProvisioningIssue describes one configuration gap that prevents reliable device
// provisioning (reachable server URL, SPKI pins, HTTPS APK URL, or APK SHA-256).
type ProvisioningIssue struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type provisioningConfig struct {
	AgentPublicURL            string
	ServerSPKIPins            []string
	AgentAPKURL               string
	AgentAPKVersion           string
	AgentAPKSHA256            string
	AgentAPKSignatureChecksum string
	ServerCAPEM               string
	ServerCAPEMError          string
	HasPrivateServerTLS       bool
}

type enrollmentConfigResponse struct {
	ReadyForADBScript bool                `json:"ready_for_adb_script"`
	ReadyForBlankQR   bool                `json:"ready_for_blank_qr"`
	AgentPublicURL    string              `json:"agent_public_url"`
	AgentAPKURL       string              `json:"agent_apk_url"`
	AgentAPKVersion   string              `json:"agent_apk_version"`
	AgentAPKSHA256    string              `json:"agent_apk_sha256"`
	HasSPKIPins       bool                `json:"has_spki_pins"`
	Issues            []ProvisioningIssue `json:"issues"`
}

// resolveProvisioningConfig collects the effective agent endpoint, SPKI pins, APK
// download metadata, and optional managed CA certificate from live settings and static
// environment options.
func resolveProvisioningConfig(r *http.Request, opts Options) provisioningConfig {
	cfg := provisioningConfig{
		AgentPublicURL: strings.TrimRight(strings.TrimSpace(opts.agentPublicURL()), "/"),
	}
	for _, p := range opts.agentPins() {
		if t := strings.TrimSpace(p); t != "" {
			cfg.ServerSPKIPins = append(cfg.ServerSPKIPins, t)
		}
	}
	if opts.AgentAPK != nil {
		if m, ok := opts.AgentAPK.Current(); ok {
			cfg.AgentAPKURL = strings.TrimSpace(agentAPKURL(r, opts))
			cfg.AgentAPKSHA256 = strings.ToLower(strings.TrimSpace(m.SHA256))
			cfg.AgentAPKSignatureChecksum = strings.TrimSpace(m.SignatureChecksum)
			cfg.AgentAPKVersion = strings.TrimSpace(m.VersionName)
			if cfg.AgentAPKVersion == "" && m.VersionCode > 0 {
				cfg.AgentAPKVersion = strconv.FormatInt(m.VersionCode, 10)
			}
		}
	}
	if cfg.AgentAPKURL == "" {
		cfg.AgentAPKURL = strings.TrimSpace(opts.AgentAPKURL)
		cfg.AgentAPKSignatureChecksum = strings.TrimSpace(opts.AgentAPKSignatureChecksum)
		cfg.AgentAPKSHA256 = strings.ToLower(strings.TrimSpace(opts.AgentAPKSHA256))
	}
	if opts.NetworkStatus != nil {
		st := opts.NetworkStatus()
		cfg.ServerCAPEM = strings.TrimSpace(st.ServerCAPEM)
		cfg.ServerCAPEMError = strings.TrimSpace(st.ServerCAPEMError)
		cfg.HasPrivateServerTLS = st.ManagedPKI || st.StaticTLS
	}
	return cfg
}

// validateProvisioningConfig checks whether the resolved configuration is safe and
// reachable for both factory-reset QR provisioning and technician ADB scripts.
func validateProvisioningConfig(cfg provisioningConfig) []ProvisioningIssue {
	issues := make([]ProvisioningIssue, 0)

	if cfg.AgentPublicURL == "" {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_public_url_missing",
			Field:   "agent_host",
			Message: "Agent public URL is not configured.",
		})
	} else if u, err := url.Parse(cfg.AgentPublicURL); err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_public_url_not_https",
			Field:   "agent_host",
			Message: "Agent public URL must use https://.",
		})
	} else if isLocalOrUnspecifiedHost(u.Hostname()) {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_public_url_localhost",
			Field:   "agent_host",
			Message: "Agent public URL points to localhost and cannot be reached by devices.",
		})
	}

	if len(cfg.ServerSPKIPins) == 0 {
		issues = append(issues, ProvisioningIssue{
			Code:    "spki_pins_missing",
			Field:   "spki_pins",
			Message: "Server SPKI pins are not configured.",
		})
	}

	if cfg.AgentAPKURL == "" {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_apk_url_missing",
			Field:   "agent_apk",
			Message: "No agent APK download URL is configured.",
		})
	} else if u, err := url.Parse(cfg.AgentAPKURL); err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_apk_url_not_https",
			Field:   "dashboard_url",
			Message: "Agent APK download URL must use https://.",
		})
	} else if isLocalOrUnspecifiedHost(u.Hostname()) {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_apk_url_localhost",
			Field:   "dashboard_url",
			Message: "Agent APK download URL points to localhost and cannot be reached from other machines.",
		})
	} else if cfg.ServerCAPEM == "" && needsEmbeddedAPKCA(cfg, u.Hostname()) {
		msg := "Agent APK download URL points to a private or server-TLS host without an embedded CA certificate (upload the public CA PEM in Settings -> Network)."
		if cfg.ServerCAPEMError != "" {
			msg = cfg.ServerCAPEMError + "."
		}
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_apk_ca_missing",
			Field:   "agent_apk_ca",
			Message: msg,
		})
	}

	if cfg.AgentAPKURL != "" && !isLowerHex64(cfg.AgentAPKSHA256) {
		issues = append(issues, ProvisioningIssue{
			Code:    "agent_apk_sha256_missing",
			Field:   "agent_apk_sha256",
			Message: "Agent APK SHA-256 checksum is missing.",
		})
	}

	return issues
}

func needsEmbeddedAPKCA(cfg provisioningConfig, apkHostname string) bool {
	if cfg.ServerCAPEMError != "" {
		return true
	}
	if isPrivateOrInternalHost(apkHostname) {
		return true
	}
	if cfg.HasPrivateServerTLS && cfg.AgentPublicURL != "" {
		if au, err := url.Parse(cfg.AgentPublicURL); err == nil && strings.EqualFold(au.Hostname(), apkHostname) {
			return true
		}
	}
	return false
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isPrivateOrInternalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		a := addr.Unmap()
		return a.IsPrivate() || a.IsLinkLocalUnicast() || cgnatPrefix.Contains(a)
	}
	if !strings.Contains(h, ".") {
		return true
	}
	for _, sfx := range []string{".local", ".internal", ".lan", ".home", ".corp", ".arpa", ".intranet"} {
		if strings.HasSuffix(h, sfx) {
			return true
		}
	}
	return false
}

func isLocalOrUnspecifiedHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

// validateBlankQRIssues checks constraints that only block factory-reset ManagedProvisioning QR
// (custom CAs are embedded into ADB scripts only, and blank QR requires an APK signature checksum).
func validateBlankQRIssues(cfg provisioningConfig) []ProvisioningIssue {
	var issues []ProvisioningIssue
	if cfg.AgentAPKURL != "" {
		if u, err := url.Parse(cfg.AgentAPKURL); err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != "" && !isLocalOrUnspecifiedHost(u.Hostname()) {
			if cfg.ServerCAPEM != "" && needsEmbeddedAPKCA(cfg, u.Hostname()) {
				issues = append(issues, ProvisioningIssue{
					Code:    "agent_apk_private_ca_qr_unsupported",
					Field:   "dashboard_url",
					Message: "Factory-reset QR requires the APK on a publicly trusted HTTPS host; use the ADB script, or host the APK at an address with a publicly trusted certificate.",
				})
			}
		}
		if cfg.AgentAPKSignatureChecksum == "" {
			issues = append(issues, ProvisioningIssue{
				Code:    "agent_apk_signature_checksum_missing",
				Field:   "agent_apk",
				Message: "Agent APK signing certificate checksum is missing; upload the APK in Settings -> Agent APK for factory-reset QR provisioning.",
			})
		}
	}
	return issues
}

func isReadyForBlankQR(cfg provisioningConfig, issues []ProvisioningIssue) bool {
	if cfg.AgentAPKSignatureChecksum == "" {
		return false
	}
	for _, iss := range issues {
		if iss.Code != "agent_apk_sha256_missing" {
			return false
		}
	}
	return true
}

func buildEnrollmentConfig(r *http.Request, opts Options) enrollmentConfigResponse {
	cfg := resolveProvisioningConfig(r, opts)
	adbIssues := validateProvisioningConfig(cfg)
	qrIssues := validateBlankQRIssues(cfg)
	issues := make([]ProvisioningIssue, 0, len(adbIssues)+len(qrIssues))
	issues = append(issues, adbIssues...)
	issues = append(issues, qrIssues...)
	return enrollmentConfigResponse{
		ReadyForADBScript: len(adbIssues) == 0,
		ReadyForBlankQR:   isReadyForBlankQR(cfg, issues),
		AgentPublicURL:    cfg.AgentPublicURL,
		AgentAPKURL:       cfg.AgentAPKURL,
		AgentAPKVersion:   cfg.AgentAPKVersion,
		AgentAPKSHA256:    cfg.AgentAPKSHA256,
		HasSPKIPins:       len(cfg.ServerSPKIPins) > 0,
		Issues:            issues,
	}
}

func handleGetEnrollmentConfig(w http.ResponseWriter, r *http.Request, opts Options) {
	// writeJSON already sets Cache-Control: no-store.
	writeJSON(w, http.StatusOK, buildEnrollmentConfig(r, opts))
}
