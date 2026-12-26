package httpapi

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	defaultADBScriptTTL   = 1800
	minADBScriptTTL       = 300
	maxADBScriptTTL       = 3600
	defaultADBDeviceCount = 1
	maxADBDeviceCount     = 50
)

type issueEnrollmentScriptRequest struct {
	GroupID     string `json:"group_id"`
	Platform    string `json:"platform"`
	TTLSeconds  *int64 `json:"ttl_seconds"`
	MaxUses     *int   `json:"max_uses"`
	DeviceCount *int   `json:"device_count"`
}

type provisioningConflictResponse struct {
	Status string              `json:"status"`
	Reason string              `json:"reason"`
	Issues []ProvisioningIssue `json:"issues"`
}

type adbScriptData struct {
	GroupName         string
	TokenIDs          []string
	ExpiresAt         string
	DeviceCount       int
	ServerURL         string
	Tokens            []string
	SPKIPins          string
	AgentAPKURL       string
	ExpectedAPKSHA256 string
	ServerCAPEM       string
}

func handleIssueEnrollmentScript(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req issueEnrollmentScriptRequest
	if !decodeBody(w, r, 4<<10, &req, "body must be JSON with group_id, platform, and optional ttl_seconds, device_count") {
		return
	}
	if !ids.IsUUID(req.GroupID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group_id must be a UUID"})
		return
	}
	if req.Platform != "windows" && req.Platform != "unix" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "platform must be windows or unix"})
		return
	}
	ttlSecs := int64(defaultADBScriptTTL)
	if req.TTLSeconds != nil {
		ttlSecs = *req.TTLSeconds
		if ttlSecs < minADBScriptTTL || ttlSecs > maxADBScriptTTL {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "ttl_seconds must be between 300 and 3600"})
			return
		}
	}
	if req.MaxUses != nil && *req.MaxUses != 1 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "max_uses must be 1 for ADB provisioning scripts; use device_count for multiple devices"})
		return
	}
	deviceCount := defaultADBDeviceCount
	if req.DeviceCount != nil {
		deviceCount = *req.DeviceCount
		if deviceCount < 1 || deviceCount > maxADBDeviceCount {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "device_count must be between 1 and 50"})
			return
		}
	}

	cfg := resolveProvisioningConfig(r, opts)
	issues := validateProvisioningConfig(cfg)
	if len(issues) > 0 {
		writeJSON(w, http.StatusConflict, provisioningConflictResponse{
			Status: issues[0].Code,
			Reason: issues[0].Message,
			Issues: issues,
		})
		return
	}
	if err := validateScriptInputs(cfg); err != nil {
		writeJSON(w, http.StatusConflict, provisioningConflictResponse{
			Status: "provisioning_not_configured",
			Reason: err.Error(),
			Issues: []ProvisioningIssue{{
				Code:    "provisioning_not_configured",
				Field:   "config",
				Message: err.Error(),
			}},
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	groupName, err := resolveScriptGroupName(ctx, opts, s.TenantID, req.GroupID)
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group not found"})
			return
		}
		writeStoreError(w, "lookup group", err)
		return
	}

	now := opts.Now().UTC()
	expiresAt := now.Add(time.Duration(ttlSecs) * time.Second)
	expiresStr := expiresAt.UTC().Format(time.RFC3339)

	rawTokens := make([]string, 0, deviceCount)
	issueReqs := make([]store.IssueEnrollment, 0, deviceCount)
	for i := 0; i < deviceCount; i++ {
		raw, err := newEnrollmentToken()
		if err != nil {
			writeStoreError(w, "generate enrollment token", err)
			return
		}
		if !isTokenSafe(raw) {
			writeStoreError(w, "validate generated token", errors.New("unexpected token character"))
			return
		}
		rawTokens = append(rawTokens, raw)
		issueReqs = append(issueReqs, store.IssueEnrollment{
			GroupID:       req.GroupID,
			ServerAddress: cfg.AgentPublicURL,
			TokenHash:     store.HashEnrollmentToken(raw),
			ExpiresAt:     expiresAt,
			MaxUses:       1,
		})
	}
	issuedTokens, err := opts.Enrollment.IssueEnrollmentTokens(ctx, s.TenantID, issueReqs, now, sessionActor(s))
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group not found"})
			return
		}
		writeStoreError(w, "issue enrollment token", err)
		return
	}
	if len(issuedTokens) != deviceCount {
		writeStoreError(w, "issue enrollment token", errors.New("unexpected batch token count"))
		return
	}
	tokenIDs := make([]string, 0, deviceCount)
	for i, t := range issuedTokens {
		if i == 0 && t.ExpiresAt != nil {
			expiresStr = t.ExpiresAt.UTC().Format(time.RFC3339)
		}
		tokenIDs = append(tokenIDs, t.ID)
	}

	if opts.Audit != nil {
		if err := opts.Audit.RecordAdminAudit(ctx, s.TenantID, sessionActor(s), "enrollment.adb_script", map[string]string{
			"token_id":     tokenIDs[0],
			"token_ids":    strings.Join(tokenIDs, ","),
			"device_count": strconv.Itoa(deviceCount),
			"group_id":     ids.Normalize(req.GroupID),
			"platform":     req.Platform,
			"expires_at":   expiresStr,
			"max_uses":     "1",
		}, now); err != nil {
			slog.Warn("enrollment adb script audit failed", "error", err)
		}
	}

	data := adbScriptData{
		GroupName:         sanitizeCommentText(groupName),
		TokenIDs:          tokenIDs,
		ExpiresAt:         expiresStr,
		DeviceCount:       deviceCount,
		ServerURL:         cfg.AgentPublicURL,
		Tokens:            rawTokens,
		SPKIPins:          strings.Join(cfg.ServerSPKIPins, ","),
		AgentAPKURL:       cfg.AgentAPKURL,
		ExpectedAPKSHA256: cfg.AgentAPKSHA256,
		ServerCAPEM:       cfg.ServerCAPEM,
	}

	var body string
	ext := "sh"
	if req.Platform == "windows" {
		ext = "ps1"
		body = renderPowerShellProvisionScript(data)
	} else {
		body = renderBashProvisionScript(data)
	}

	filename := fmt.Sprintf("cendoryx-provision-%s-%s.%s", sanitizeFilenameSlug(groupName), now.Format("20060102"), ext)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Cendoryx-Token-Id", tokenIDs[0])
	w.Header().Set("X-Cendoryx-Token-Ids", strings.Join(tokenIDs, ","))
	w.Header().Set("X-Cendoryx-Device-Count", strconv.Itoa(deviceCount))
	w.Header().Set("X-Cendoryx-Expires-At", expiresStr)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

func resolveScriptGroupName(ctx context.Context, opts Options, tenantID, groupID string) (string, error) {
	if opts.Taxonomy == nil {
		norm := ids.Normalize(groupID)
		if len(norm) >= 8 {
			return norm[:8], nil
		}
		return norm, nil
	}
	g, err := findGroup(ctx, opts, tenantID, groupID)
	return g.Name, err
}

func findGroup(ctx context.Context, opts Options, tenantID, groupID string) (store.Group, error) {
	norm := ids.Normalize(groupID)
	pageToken := ""
	for i := 0; i < 50; i++ {
		page, err := opts.Taxonomy.ListGroups(ctx, tenantID, "", 100, pageToken)
		if err != nil {
			return store.Group{}, err
		}
		for _, g := range page.Groups {
			if ids.Normalize(g.ID) == norm {
				return g, nil
			}
		}
		if page.NextToken == "" {
			break
		}
		pageToken = page.NextToken
	}
	return store.Group{}, store.ErrGroupNotFound
}

func validateScriptInputs(cfg provisioningConfig) error {
	if !isSafeHTTPSURL(cfg.AgentPublicURL) {
		return errors.New("agent_public_url is not a safe https URL")
	}
	if !isSafeHTTPSURL(cfg.AgentAPKURL) {
		return errors.New("agent_apk_url is not a safe https URL")
	}
	if !isLowerHex64(cfg.AgentAPKSHA256) {
		return errors.New("agent_apk_sha256 must be 64-character lowercase hex")
	}
	if len(cfg.ServerSPKIPins) == 0 {
		return errors.New("server_spki_pins is required")
	}
	for _, p := range cfg.ServerSPKIPins {
		if !isSafeBase64Pin(p) {
			return errors.New("server_spki_pins contains an invalid pin")
		}
	}
	if cfg.ServerCAPEM != "" && !isValidPublicCertPEM(cfg.ServerCAPEM) {
		return errors.New("server_ca_pem must contain only public X.509 CERTIFICATE blocks")
	}
	return nil
}

func isSafeHTTPSURL(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b <= 0x20 || b >= 0x7f || b == '\'' || b == '"' || b == '\\' {
			return false
		}
	}
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != "" && u.User == nil && u.Fragment == ""
}

func isSafeBase64Pin(p string) bool {
	if p == "" || len(p) > 128 {
		return false
	}
	for i := 0; i < len(p); i++ {
		b := p[i]
		isAZ := (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
		is09 := b >= '0' && b <= '9'
		if !isAZ && !is09 && b != '+' && b != '/' && b != '=' {
			return false
		}
	}
	return true
}

func isTokenSafe(tok string) bool {
	if tok == "" {
		return false
	}
	for i := 0; i < len(tok); i++ {
		b := tok[i]
		isAZ := (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
		is09 := b >= '0' && b <= '9'
		if !isAZ && !is09 && b != '-' && b != '_' {
			return false
		}
	}
	return true
}

func isValidPublicCertPEM(raw string) bool {
	rest := []byte(raw)
	count := 0
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
			return false
		}
		count++
	}
	return count > 0 && len(strings.TrimSpace(string(rest))) == 0
}

func sanitizeFilenameSlug(name string) string {
	var b strings.Builder
	prevDash := true
	for i := 0; i < len(name) && b.Len() < 40; i++ {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "group"
	}
	return slug
}

func replaceUnicodeSingleQuotes(s string) string {
	return strings.NewReplacer(
		"\u2018", "'",
		"\u2019", "'",
		"\u201a", "'",
		"\u201b", "'",
	).Replace(s)
}

func sanitizeCommentText(s string) string {
	s = replaceUnicodeSingleQuotes(s)
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '#' || r == '<' || r == '>' {
			b.WriteByte(' ')
			continue
		}
		if b.Len() >= 80 {
			break
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "group"
	}
	return out
}

func psSingleQuote(s string) string {
	escaped := strings.NewReplacer(
		"'", "''",
		"\u2018", "''",
		"\u2019", "''",
		"\u201a", "''",
		"\u201b", "''",
	).Replace(s)
	return "'" + escaped + "'"
}

func resolvedTokenIDs(d adbScriptData) []string {
	out := make([]string, len(d.Tokens))
	base := "batch"
	if len(d.TokenIDs) > 0 && d.TokenIDs[0] != "" {
		base = d.TokenIDs[0]
	}
	for i := range d.Tokens {
		if i < len(d.TokenIDs) && d.TokenIDs[i] != "" {
			out[i] = d.TokenIDs[i]
		} else {
			out[i] = fmt.Sprintf("%s-%d", base, i+1)
		}
	}
	return out
}

func shSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func renderPowerShellProvisionScript(d adbScriptData) string {
	tokenIDs := resolvedTokenIDs(d)
	firstTokenID := ""
	if len(tokenIDs) > 0 {
		firstTokenID = tokenIDs[0]
	}
	safeGroup := sanitizeCommentText(d.GroupName)
	safeFirstID := sanitizeCommentText(firstTokenID)
	safeExpires := sanitizeCommentText(d.ExpiresAt)
	var b strings.Builder
	b.WriteString("<#\n")
	b.WriteString("Cendoryx MDM - ADB USB Provisioning Script (Windows PowerShell 5.1+)\n")
	b.WriteString("Group: " + safeGroup + "\n")
	b.WriteString("Batch devices: " + strconv.Itoa(d.DeviceCount) + " | First Token ID: " + safeFirstID + " | Expires: " + safeExpires + "\n")
	b.WriteString("#>\n")
	b.WriteString("param(\n")
	b.WriteString("    [string]$Serial = '',\n")
	b.WriteString("    [string]$AdbPath = '',\n")
	b.WriteString("    [switch]$KeepScript,\n")
	b.WriteString("    [switch]$Reprovision\n")
	b.WriteString(")\n\n")
	b.WriteString("$ErrorActionPreference = 'Stop'\n\n")
	b.WriteString("$GroupName = " + psSingleQuote(safeGroup) + "\n")
	b.WriteString("$DeviceCount = " + strconv.Itoa(d.DeviceCount) + "\n")
	b.WriteString("$TokenId = " + psSingleQuote(firstTokenID) + "\n")
	b.WriteString("$TokenIds = @(\n")
	for i, tid := range tokenIDs {
		sep := ","
		if i == len(tokenIDs)-1 {
			sep = ""
		}
		b.WriteString("    " + psSingleQuote(tid) + sep + "\n")
	}
	b.WriteString(")\n")
	b.WriteString("$ExpiresAt = " + psSingleQuote(d.ExpiresAt) + "\n")
	b.WriteString("$ServerUrl = " + psSingleQuote(d.ServerURL) + "\n")
	b.WriteString("$Tokens = @(\n")
	for i, tok := range d.Tokens {
		sep := ","
		if i == len(d.Tokens)-1 {
			sep = ""
		}
		b.WriteString("    " + psSingleQuote(tok) + sep + "\n")
	}
	b.WriteString(")\n")
	b.WriteString("$SpkiPins = " + psSingleQuote(d.SPKIPins) + "\n")
	b.WriteString("$AgentApkUrl = " + psSingleQuote(d.AgentAPKURL) + "\n")
	b.WriteString("$ExpectedApkSha256 = " + psSingleQuote(d.ExpectedAPKSHA256) + "\n")
	b.WriteString("$ServerCaPem = " + psSingleQuote(strings.ReplaceAll(d.ServerCAPEM, "\r\n", "\n")) + "\n\n")

	b.WriteString(strings.ReplaceAll(`$ScriptFileName = if ($PSCommandPath) { Split-Path -Leaf $PSCommandPath } else { 'cendoryx-provision.ps1' }
$tmpBase = if ($env:TEMP) { $env:TEMP } else { [System.IO.Path]::GetTempPath() }
$stateBase = if ($env:LOCALAPPDATA) { Join-Path $env:LOCALAPPDATA 'Cendoryx\adb-batch-state' } elseif ($env:HOME) { Join-Path $env:HOME '.local/state/cendoryx-adb' } else { Join-Path $tmpBase 'cdx-adb-state' }
$stateKey = if ($TokenId) { ($TokenId -replace '[^A-Za-z0-9._-]', '_') } else { 'batch' }
$stateFile = Join-Path $stateBase ($stateKey + '.used.txt')
$usedTokenIds = New-Object 'System.Collections.Generic.HashSet[string]'
if (Test-Path -LiteralPath $stateFile) {
    foreach ($ln in (Get-Content -LiteralPath $stateFile -ErrorAction SilentlyContinue)) {
        $v = ([string]$ln).Trim()
        if ($v) { [void]$usedTokenIds.Add($v) }
    }
}

function Save-UsedTokenId([string]$Tid) {
    if (-not $Tid) { return }
    [void]$usedTokenIds.Add($Tid)
    if (-not (Test-Path -LiteralPath $stateBase)) {
        New-Item -ItemType Directory -Path $stateBase -Force | Out-Null
    }
    Add-Content -LiteralPath $stateFile -Value $Tid -Encoding UTF8
}

function Get-RemainingTokenCount {
    $rem = 0
    for ($k = 0; $k -lt $TokenIds.Count; $k++) {
        if (-not $usedTokenIds.Contains($TokenIds[$k])) {
            $rem++
        }
    }
    return $rem
}

function Write-LeftoverTokenWarning([int]$Remaining, [int]$Total) {
    Write-Host ""
    Write-Host ("PERINGATAN KEAMANAN: Skrip '{0}' masih menyimpan token enrollment (sisa {1} / {2}). Jika provisioning tidak dilanjutkan, segera cabut sisa token di menu Enrollment -> Cabut Token Batch, lalu hapus berkas '{0}'." -f $ScriptFileName, $Remaining, $Total) -ForegroundColor Yellow
    Write-Host ("SECURITY WARNING: Script '{0}' still contains enrollment tokens (remaining {1} / {2}). If provisioning will not continue, revoke unused tokens in Enrollment -> Revoke Batch Tokens and delete '{0}'." -f $ScriptFileName, $Remaining, $Total) -ForegroundColor Yellow
}

function Fail-Provision([string]$Message) {
    Write-Host ""
    Write-Host ("ERROR: " + $Message) -ForegroundColor Red
    $rem = Get-RemainingTokenCount
    Write-LeftoverTokenWarning -Remaining $rem -Total $Tokens.Count
    exit 1
}

function Mask-Serial([string]$S) {
    if (-not $S) { return '****' }
    $len = $S.Length
    if ($len -le 4) { return '****' }
    if ($len -le 7) { return $S.Substring(0, 1) + '***' + $S.Substring($len - 1) }
    return '****' + $S.Substring($len - 4)
}

function Get-Sha256Hex([string]$Path) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        $stream = [System.IO.File]::OpenRead($Path)
        try {
            $hash = $sha.ComputeHash($stream)
            return ([BitConverter]::ToString($hash) -replace '-', '').ToLowerInvariant()
        } finally {
            $stream.Dispose()
        }
    } finally {
        $sha.Dispose()
    }
}

function Invoke-AdbCapture([string[]]$AdbArgs) {
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $raw = & $adb @AdbArgs 2>&1
        $rc = $LASTEXITCODE
        $lines = New-Object System.Collections.Generic.List[string]
        foreach ($item in @($raw)) {
            if ($null -ne $item) {
                $lines.Add([string]$item)
            }
        }
        return [pscustomobject]@{
            ExitCode = $rc
            Lines    = $lines.ToArray()
            Text     = ($lines.ToArray() -join "<<BT>>n")
        }
    } finally {
        $ErrorActionPreference = $prevEap
    }
}

function Test-LogcatTimestampSince([string]$LineTs, [string]$SinceTs) {
    if (-not $LineTs -or -not $SinceTs) { return $false }
    $ln = [regex]::Replace($LineTs.Trim(), '\s+', ' ')
    $sn = [regex]::Replace($SinceTs.Trim(), '\s+', ' ')
    if ($ln -notmatch '^\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}$' -or $sn -notmatch '^\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}$') {
        return $false
    }
    $lm = $ln.Substring(0, 2)
    $sm = $sn.Substring(0, 2)
    if ($sm -eq '12' -and $lm -eq '01') { return $true }
    if ($sm -eq '01' -and $lm -eq '12') { return $false }
    return ([string]::CompareOrdinal($ln, $sn) -ge 0)
}

function Test-LogcatLineRejection([string]$Line, [string]$SinceTs, [System.Collections.Generic.List[string]]$AgentPids) {
    if (-not $Line -or -not $SinceTs) { return $false }
    $lineTs = ''
    $linePid = ''
    $msg = ''
    if ($Line -match '^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3})\s+(\d+)\s+\d+\s+[VDIWEFA]\s+CendoryxUsbProvision(?:\s*\(\s*(\d+)\))?\s*:\s*(.*)$') {
        $lineTs = $Matches[1]
        $linePid = if ($Matches[3]) { $Matches[3] } else { $Matches[2] }
        $msg = $Matches[4]
    } elseif ($Line -match '^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3})\s+[VDIWEFA]/CendoryxUsbProvision(?:\s*\(\s*(\d+)\))?\s*:\s*(.*)$') {
        $lineTs = $Matches[1]
        $linePid = $Matches[2]
        $msg = $Matches[3]
    } else {
        return $false
    }
    if (-not (Test-LogcatTimestampSince -LineTs $lineTs -SinceTs $SinceTs)) {
        return $false
    }
    if ($AgentPids -and $AgentPids.Count -gt 0) {
        if (-not $linePid -or -not $AgentPids.Contains($linePid)) {
            return $false
        }
    }
    return ($msg -match '(?i)\b(refused|invalid|missing)\b')
}

function Resolve-AdbPath {
    if ($AdbPath -and (Test-Path -LiteralPath $AdbPath)) { return $AdbPath }
    if ($env:ADB -and (Test-Path -LiteralPath $env:ADB)) { return $env:ADB }
    $cmd = Get-Command adb -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $candidates = @()
    if ($env:LOCALAPPDATA) { $candidates += (Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe') }
    if ($env:USERPROFILE) { $candidates += (Join-Path $env:USERPROFILE 'platform-tools\adb.exe') }
    foreach ($c in $candidates) {
        if ($c -and (Test-Path -LiteralPath $c)) { return $c }
    }
    return ''
}

function Initialize-PinnedTls([string]$CaPem) {
    # Additive TLS trust (consistent with .sh): accept system-trusted HTTPS certs (e.g. public
    # reverse proxy/CDN for AgentAPKUrl) OR chains terminating in embedded ServerCAPEM.
    # Redirects are followed manually (max 5 hops) so any downgrade to http:// is rejected.
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 -bor 12288
    } catch {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    }
    $caCerts = New-Object 'System.Collections.Generic.List[System.Security.Cryptography.X509Certificates.X509Certificate2]'
    $caSha256s = New-Object 'System.Collections.Generic.List[string]'
    if ($CaPem) {
        $certMatches = [regex]::Matches($CaPem, '-----BEGIN CERTIFICATE-----\s*([\s\S]*?)\s*-----END CERTIFICATE-----')
        if ($certMatches.Count -eq 0) {
            throw 'Embedded ServerCAPEM contains no certificates.'
        }
        $sha = [System.Security.Cryptography.SHA256]::Create()
        try {
            foreach ($m in $certMatches) {
                $b64 = ($m.Groups[1].Value -replace '\s+', '')
                $bytes = [Convert]::FromBase64String($b64)
                $cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 (,$bytes)
                $caCerts.Add($cert)
                $caSha256s.Add(([BitConverter]::ToString($sha.ComputeHash($cert.RawData)) -replace '-', '').ToUpperInvariant())
            }
        } finally {
            $sha.Dispose()
        }
    }
    if (-not ('CendoryxPinnedTls' -as [type])) {
        $pinTypeDef = @'
using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Net.Security;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;

public static class CendoryxPinnedTls {
    private static string CertSha256Hex(X509Certificate2 cert) {
        using (SHA256 sha = SHA256.Create()) {
            return BitConverter.ToString(sha.ComputeHash(cert.RawData)).Replace("-", "").ToUpperInvariant();
        }
    }

    private static HttpClientHandler NewHandler(IList<X509Certificate2> caCerts, IList<string> caSha256s) {
            HttpClientHandler handler = new HttpClientHandler();
            handler.AllowAutoRedirect = false;
            handler.ServerCertificateCustomValidationCallback = delegate(HttpRequestMessage req, X509Certificate2 cert, X509Chain chain, SslPolicyErrors sslPolicyErrors) {
                if (cert == null) return false;
                if ((sslPolicyErrors & SslPolicyErrors.RemoteCertificateNotAvailable) != 0) return false;
                if ((sslPolicyErrors & SslPolicyErrors.RemoteCertificateNameMismatch) != 0) return false;
                if (sslPolicyErrors == SslPolicyErrors.None) return true;
                if (caCerts == null || caCerts.Count == 0) return false;
                using (X509Chain custom = new X509Chain()) {
                    custom.ChainPolicy.RevocationMode = X509RevocationMode.NoCheck;
                    custom.ChainPolicy.VerificationFlags = X509VerificationFlags.AllowUnknownCertificateAuthority;
                    if (chain != null) {
                        foreach (X509ChainElement el in chain.ChainElements) {
                            custom.ChainPolicy.ExtraStore.Add(el.Certificate);
                        }
                    }
                    foreach (X509Certificate2 ca in caCerts) {
                        custom.ChainPolicy.ExtraStore.Add(ca);
                    }
                    if (!custom.Build(cert)) return false;
                    string leafSha256 = CertSha256Hex(cert);
                    bool leafPinned = caSha256s.Contains(leafSha256);
                    foreach (X509ChainStatus st in custom.ChainStatus) {
                        X509ChainStatusFlags disallowed = st.Status & ~X509ChainStatusFlags.UntrustedRoot;
                        if (leafPinned) {
                            disallowed &= ~X509ChainStatusFlags.PartialChain;
                        }
                        if (disallowed != 0) {
                            return false;
                        }
                    }
                    if (leafPinned) return true;
                    if (custom.ChainElements.Count == 0) return false;
                    string rootSha256 = CertSha256Hex(custom.ChainElements[custom.ChainElements.Count - 1].Certificate);
                    return caSha256s.Contains(rootSha256);
                }
            };
            return handler;
    }

    // Asks the server what became of one enrollment; the token travels in a header only.
    public static string PostJson(string url, string bearer, string body, IList<X509Certificate2> caCerts, IList<string> caSha256s) {
        using (HttpClientHandler handler = NewHandler(caCerts, caSha256s))
        using (HttpClient client = new HttpClient(handler))
        using (HttpRequestMessage msg = new HttpRequestMessage(HttpMethod.Post, new Uri(url))) {
            if (!msg.RequestUri.Scheme.Equals("https", StringComparison.OrdinalIgnoreCase)) {
                throw new InvalidOperationException("Refusing non-HTTPS URL scheme: " + msg.RequestUri.Scheme);
            }
            client.Timeout = TimeSpan.FromSeconds(10);
            msg.Headers.TryAddWithoutValidation("Authorization", "Bearer " + bearer);
            msg.Content = new StringContent(body, System.Text.Encoding.UTF8, "application/json");
            using (HttpResponseMessage resp = client.SendAsync(msg).GetAwaiter().GetResult()) {
                resp.EnsureSuccessStatusCode();
                return resp.Content.ReadAsStringAsync().GetAwaiter().GetResult();
            }
        }
    }

    public static void Download(string url, string outPath, IList<X509Certificate2> caCerts, IList<string> caSha256s) {
        using (HttpClientHandler handler = NewHandler(caCerts, caSha256s)) {
            using (HttpClient client = new HttpClient(handler)) {
                client.Timeout = TimeSpan.FromSeconds(120);
                Uri current = new Uri(url);
                for (int hop = 0; hop <= 5; hop++) {
                    if (!current.Scheme.Equals("https", StringComparison.OrdinalIgnoreCase)) {
                        throw new InvalidOperationException("Refusing non-HTTPS URL scheme: " + current.Scheme);
                    }
                    using (HttpResponseMessage resp = client.GetAsync(current, HttpCompletionOption.ResponseHeadersRead).GetAwaiter().GetResult()) {
                        int code = (int)resp.StatusCode;
                        if (code == 301 || code == 302 || code == 303 || code == 307 || code == 308) {
                            if (hop == 5) {
                                throw new InvalidOperationException("Too many HTTPS redirects.");
                            }
                            Uri loc = resp.Headers.Location;
                            if (loc == null) {
                                throw new InvalidOperationException("Redirect missing Location header.");
                            }
                            Uri next = loc.IsAbsoluteUri ? loc : new Uri(current, loc);
                            if (!next.Scheme.Equals("https", StringComparison.OrdinalIgnoreCase)) {
                                throw new InvalidOperationException("Blocked non-HTTPS redirect downgrade to: " + next.Scheme);
                            }
                            current = next;
                            continue;
                        }
                        resp.EnsureSuccessStatusCode();
                        using (Stream src = resp.Content.ReadAsStreamAsync().GetAwaiter().GetResult())
                        using (FileStream dst = File.Create(outPath)) {
                            src.CopyTo(dst);
                        }
                        return;
                    }
                }
            }
        }
    }
}
'@
        if ($PSVersionTable.PSVersion.Major -lt 6) {
            Add-Type -AssemblyName System.Net.Http
            Add-Type -TypeDefinition $pinTypeDef -ReferencedAssemblies 'System.Net.Http'
        } else {
            Add-Type -TypeDefinition $pinTypeDef
        }
    }
    return [pscustomobject]@{ Certs = $caCerts; Shas = $caSha256s }
}

function Download-ApkStrict([string]$Url, [string]$OutPath, [string]$CaPem) {
    $tls = Initialize-PinnedTls -CaPem $CaPem
    [CendoryxPinnedTls]::Download($Url, $OutPath, $tls.Certs, $tls.Shas)
}

# Only the server can say the device is really registered. Returns 'accepted',
# 'license', 'device', 'token', or after the wait 'none' / 'none:<category>' (likely cause).
function Get-EnrollmentResult([string]$Token, [string]$DeviceSerial) {
    $wait = 90
    if ($env:CENDORYX_ENROLL_WAIT_SECONDS -match '^\d+$') { $wait = [int][Math]::Min([double]$env:CENDORYX_ENROLL_WAIT_SECONDS, 600) }
    $tls = Initialize-PinnedTls -CaPem $ServerCaPem
    $body = @{ serial_number = $DeviceSerial } | ConvertTo-Json -Compress
    $url = $ServerUrl.TrimEnd('/') + '/v1/agent/enroll/result'
    $deadline = [DateTime]::UtcNow.AddSeconds($wait)
    $likely = 'none'
    while ($true) {
        try {
            $res = [CendoryxPinnedTls]::PostJson($url, $Token, $body, $tls.Certs, $tls.Shas) | ConvertFrom-Json
            if ($res.result -eq 'accepted') { return 'accepted' }
            if ($res.result -eq 'refused') { return [string]$res.category }
            if ($res.PSObject.Properties['possible']) { $likely = 'none:' + $res.possible }
        } catch {
            Write-Verbose $_.Exception.Message
        }
        if ([DateTime]::UtcNow -ge $deadline) { return $likely }
        Start-Sleep -Seconds 2
    }
}

$tmpDir = Join-Path $tmpBase ('cdx-adb-' + [guid]::NewGuid().ToString('N').Substring(0, 10))
$tmpApk = Join-Path $tmpDir 'cendoryx-agent.apk'
$tokenIndex = 0
$totalTokens = $Tokens.Count

try {
    Write-Host ("Cendoryx Provisioning | Group: {0} | Batch tokens: {1} | Expires: {2}" -f $GroupName, $totalTokens, $ExpiresAt)

    Write-Host '[1/6] Memeriksa adb... / Checking adb...'
    $adb = Resolve-AdbPath
    if (-not $adb) {
        Fail-Provision ("adb tidak ditemukan. Pasang Android Platform-Tools lalu jalankan ulang.<<BT>>n" +
            "  Windows: winget install Google.PlatformTools<<BT>>n" +
            "  atau unduh / or download: https://developer.android.com/tools/releases/platform-tools<<BT>>n" +
            "/ adb not found. Install Android Platform-Tools and retry.")
    }

    Write-Host '[2/6] Memeriksa daftar perangkat ADB... / Checking ADB devices...'
    $devRes = Invoke-AdbCapture -AdbArgs @('devices')
    if ($devRes.ExitCode -ne 0) {
        Fail-Provision "Gagal menjalankan adb devices. / Failed to run adb devices."
    }
    $devicesRaw = $devRes.Lines
    $online = New-Object System.Collections.Generic.List[string]
    $unauthorized = New-Object System.Collections.Generic.List[string]
    $offline = New-Object System.Collections.Generic.List[string]
    foreach ($line in $devicesRaw) {
        $text = ([string]$line).Trim()
        if (-not $text -or $text.StartsWith('List of devices attached')) { continue }
        if ($text -match '^([^\s]+)\s+(device|unauthorized|offline)(\s|$)') {
            switch ($Matches[2]) {
                'device' { $online.Add($Matches[1]) }
                'unauthorized' { $unauthorized.Add($Matches[1]) }
                'offline' { $offline.Add($Matches[1]) }
            }
        }
    }

    $results = New-Object System.Collections.Generic.List[object]
    $hasFailure = $false
    $hasSkipped = $false
    $okCount = 0
    $targets = New-Object System.Collections.Generic.List[string]

    if (-not $Serial -and $env:ANDROID_SERIAL) {
        $Serial = $env:ANDROID_SERIAL.Trim()
    }

    if ($Serial) {
        if ($unauthorized -contains $Serial) {
            Fail-Provision "Perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized. Unlock screen and tap 'Allow USB debugging'."
        }
        if ($offline -contains $Serial) {
            Fail-Provision "Koneksi ADB offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline. Reconnect USB cable or toggle USB Debugging."
        }
        if ($online -notcontains $Serial) {
            Fail-Provision ("Perangkat dengan serial '{0}' tidak ditemukan dalam status authorized (device). / Device '{0}' is not authorized/connected." -f (Mask-Serial $Serial))
        }
        $targets.Add($Serial)
    } else {
        foreach ($u in $unauthorized) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = (Mask-Serial $u)
                Status = 'SKIPPED'
                Reason = "Perangkat belum diizinkan (unauthorized): buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized: unlock screen and tap 'Allow USB debugging'."
            })
        }
        foreach ($o in $offline) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = (Mask-Serial $o)
                Status = 'SKIPPED'
                Reason = "Koneksi ADB offline: cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline: reconnect USB cable or toggle USB Debugging."
            })
        }
        if ($online.Count -eq 0) {
            if ($unauthorized.Count -gt 0) {
                Fail-Provision "Semua perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / All detected devices are unauthorized. Unlock screen and tap 'Allow USB debugging'."
            }
            if ($offline.Count -gt 0) {
                Fail-Provision "Semua perangkat dalam status offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / All detected devices are offline. Reconnect USB cable or toggle USB Debugging."
            }
            Fail-Provision "Tidak ada perangkat ADB berstatus 'device'. Aktifkan Developer Options -> USB Debugging, gunakan kabel data USB. (Xiaomi: aktifkan juga 'Install via USB' & 'USB debugging (Security settings)'). / No authorized ADB devices detected. Enable Developer Options -> USB Debugging and use a data cable (Xiaomi: also enable 'Install via USB' & 'USB debugging (Security settings)')."
        }
        foreach ($d in $online) {
            $targets.Add($d)
        }
    }
    Write-Host ("  Perangkat siap diproses / Authorized devices to process: {0}" -f $targets.Count)

    Write-Host '[3/6] Mengunduh APK & memverifikasi SHA-256 (sekali)... / Downloading APK & verifying SHA-256 (once)...'
    New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
    Download-ApkStrict -Url $AgentApkUrl -OutPath $tmpApk -CaPem $ServerCaPem
    $actualSha = Get-Sha256Hex -Path $tmpApk
    if ($actualSha -ne $ExpectedApkSha256) {
        Remove-Item -LiteralPath $tmpApk -Force -ErrorAction SilentlyContinue
        Fail-Provision "Checksum SHA-256 APK tidak cocok. Unduhan mungkin korup atau tidak tepercaya. / APK SHA-256 mismatch. Download may be corrupted or untrusted."
    }

    for ($i = 0; $i -lt $targets.Count; $i++) {
        $dev = $targets[$i]
        $masked = Mask-Serial $dev
        Write-Host ""
        Write-Host ("--- [{0}/{1}] Perangkat / Device: {2} ---" -f ($i + 1), $targets.Count, $masked)

        Write-Host '[4/6] Memeriksa Device Owner & akun perangkat... / Checking Device Owner & device accounts...'
        $dpRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'dumpsys', 'device_policy')
        if ($dpRes.ExitCode -ne 0) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = "Gagal membaca status device_policy dari perangkat. / Failed to query dumpsys device_policy."
            })
            continue
        }
        $dpLines = $dpRes.Lines
        $doBlockLines = New-Object System.Collections.Generic.List[string]
        $inDo = $false
        $doIndent = 0
        foreach ($ln in $dpLines) {
            $s = [string]$ln
            if ($s -match '^(\s*)(Current )?Device Owner:') {
                $inDo = $true
                $doIndent = $Matches[1].Length
                $doBlockLines.Add($s)
                continue
            }
            if ($inDo) {
                if ([string]::IsNullOrWhiteSpace($s)) {
                    $inDo = $false
                    continue
                }
                $curIndent = ($s -replace '^(\s*).*$', '$1').Length
                if ($curIndent -le $doIndent) {
                    $inDo = $false
                    continue
                }
                $doBlockLines.Add($s)
            }
        }
        $doBlock = $doBlockLines -join "<<BT>>n"
        $alreadyOurDo = ($doBlock -match 'package=id\.cendoryx\.agent') -or ($doBlock -match 'ComponentInfo\{id\.cendoryx\.agent/')
        if (-not $alreadyOurDo -and ($doBlock -match 'ComponentInfo\{|package=')) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = "Perangkat sudah memiliki Device Owner lain. Lakukan factory reset terlebih dahulu. / Device already has another Device Owner. Factory reset required."
            })
            continue
        }
        if ($alreadyOurDo -and -not $Reprovision) {
            $hasSkipped = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'SKIPPED'
                Reason = "Sudah dikelola Cendoryx (Device Owner id.cendoryx.agent aktif); melewati tanpa memakai token. Jalankan dengan -Reprovision bila perangkat belum enrolled. / Already managed by Cendoryx (Device Owner id.cendoryx.agent active); skipping without consuming a token. Re-run with -Reprovision if not yet enrolled."
            })
            continue
        }
        if (-not $alreadyOurDo) {
            $acctRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'dumpsys', 'account')
            if ($acctRes.ExitCode -ne 0) {
                $hasFailure = $true
                $results.Add([pscustomobject]@{
                    Serial = $masked
                    Status = 'FAILED'
                    Reason = "Gagal membaca daftar akun perangkat. / Failed to query dumpsys account."
                })
                continue
            }
            $accts = $acctRes.Text
            if ($accts -match 'Account \{name=') {
                $hasFailure = $true
                $results.Add([pscustomobject]@{
                    Serial = $masked
                    Status = 'FAILED'
                    Reason = "Masih ada akun login di perangkat. Hapus semua akun atau factory reset secara offline. / Accounts still exist on device. Remove all accounts or factory reset offline."
                })
                continue
            }
        }

        Write-Host '[5/6] Memasang APK & mengaktifkan Device Owner... / Installing APK & activating Device Owner...'
        $installRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'install', '-r', $tmpApk)
        if ($installRes.ExitCode -ne 0 -or $installRes.Text -match 'INSTALL_FAILED_UPDATE_INCOMPATIBLE|INSTALL_FAILED_VERSION_DOWNGRADE') {
            $hasFailure = $true
            $installReason = "Pemasangan APK gagal (periksa Play Protect atau Xiaomi 'Install via USB'). / APK install failed (check Play Protect or Xiaomi 'Install via USB')."
            if ($installRes.Text -match 'INSTALL_FAILED_UPDATE_INCOMPATIBLE') {
                $installReason = "APK agen sudah terpasang dengan beda kunci tanda tangan (INSTALL_FAILED_UPDATE_INCOMPATIBLE). Hapus aplikasi lama terlebih dahulu; jika sudah menjadi Device Owner, perlu reset pabrik. / Existing agent APK has a different signing key (INSTALL_FAILED_UPDATE_INCOMPATIBLE). Uninstall the existing app first; if already Device Owner, factory reset is required."
            } elseif ($installRes.Text -match 'INSTALL_FAILED_VERSION_DOWNGRADE') {
                $installReason = "Versi APK yang dipasang lebih lama dari yang sudah ada di perangkat (INSTALL_FAILED_VERSION_DOWNGRADE). Unggah APK versi lebih baru atau hapus aplikasi lama. / Device already has a newer agent APK version (INSTALL_FAILED_VERSION_DOWNGRADE). Upload a newer APK or uninstall the existing app."
            }
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = $installReason
            })
            continue
        }
        if ($alreadyOurDo) {
            Write-Host '  Device Owner sudah aktif untuk id.cendoryx.agent. / Device Owner already active for id.cendoryx.agent.'
        } else {
            $dpmRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'dpm', 'set-device-owner', 'id.cendoryx.agent/.admin.CendoryxAdminReceiver')
            if ($dpmRes.ExitCode -ne 0) {
                $hasFailure = $true
                $results.Add([pscustomobject]@{
                    Serial = $masked
                    Status = 'FAILED'
                    Reason = "Gagal mengaktifkan Device Owner (pastikan 0 akun; Xiaomi: 'USB debugging (Security settings)'). / Failed to set Device Owner."
                })
                continue
            }
        }

        Write-Host '[6/6] Mengirim konfigurasi enrollment ke agen... / Sending enrollment config to agent...'
        while ($tokenIndex -lt $totalTokens -and $usedTokenIds.Contains($TokenIds[$tokenIndex])) {
            Write-Host ("  Melewati token yang sudah terpakai / Skipping already-used token: {0}" -f $TokenIds[$tokenIndex])
            $Tokens[$tokenIndex] = ''
            $tokenIndex++
        }
        if ($tokenIndex -ge $totalTokens) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = "Token batch habis. Unduh skrip baru untuk sisa perangkat. / Batch tokens exhausted. Download a new script for remaining devices."
            })
            continue
        }
        $tok = $Tokens[$tokenIndex]
        $tid = $TokenIds[$tokenIndex]
        $Tokens[$tokenIndex] = ''
        $tokenIndex++
        Save-UsedTokenId -Tid $tid

        $agentPids = New-Object System.Collections.Generic.List[string]
        $pidRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'pidof', 'id.cendoryx.agent')
        if ($pidRes.ExitCode -eq 0 -and $pidRes.Text) {
            foreach ($ptok in ($pidRes.Text -split '\s+')) {
                if ($ptok -match '^\d+$') { [void]$agentPids.Add($ptok) }
            }
        }

        $sinceTs = ''
        $tsRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', "date '+%m-%d %H:%M:%S.000'")
        if ($tsRes.ExitCode -eq 0 -and $tsRes.Lines.Count -gt 0) {
            $cand = ([string]$tsRes.Lines[0]).Trim()
            if ($cand -match '^\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d{3}$') {
                $sinceTs = $cand
            }
        }

        $qServer = "'" + ($ServerUrl -replace "'", "'\''") + "'"
        $qToken = "'" + ($tok -replace "'", "'\''") + "'"
        $qPins = "'" + ($SpkiPins -replace "'", "'\''") + "'"
        $broadcastCmd = "am broadcast -n id.cendoryx.agent/.admin.UsbProvisionReceiver -a id.cendoryx.agent.USB_PROVISION --es server $qServer --es token $qToken --es server_spki_pins $qPins"
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            $broadcastRaw = ($broadcastCmd | & $adb -s $dev shell 2>&1)
            $broadcastExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $prevEap
        }
        $broadcastLines = New-Object System.Collections.Generic.List[string]
        foreach ($item in @($broadcastRaw)) {
            if ($null -ne $item) { $broadcastLines.Add([string]$item) }
        }
        $broadcastOut = $broadcastLines.ToArray() -join "<<BT>>n"
        $broadcastCmd = ''
        $qToken = ''

        if ($broadcastOut -match 'data="(ERR_[^"]+)"') {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = ("Agen menolak konfigurasi USB ({0}). Pastikan perangkat belum terdaftar. / Agent rejected USB provisioning ({0})." -f $Matches[1])
            })
            $tok = ''
            continue
        }
        if ($broadcastExit -ne 0) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = "Pengiriman broadcast USB_PROVISION gagal. / USB_PROVISION broadcast failed."
            })
            $tok = ''
            continue
        }

        Start-Sleep -Seconds 1
        $logLines = @()
        if ($sinceTs) {
            $logRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'logcat', '-d', '-v', 'threadtime', '-T', $sinceTs, '-s', 'CendoryxUsbProvision:*')
            if ($logRes.ExitCode -eq 0) {
                $logLines = $logRes.Lines
            } else {
                $logRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'logcat', '-d', '-v', 'threadtime', '-t', '200', '-s', 'CendoryxUsbProvision:*')
                if ($logRes.ExitCode -eq 0) { $logLines = $logRes.Lines }
            }
        } else {
            $logRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'logcat', '-d', '-v', 'threadtime', '-t', '200', '-s', 'CendoryxUsbProvision:*')
            if ($logRes.ExitCode -eq 0) { $logLines = $logRes.Lines }
        }

        $logRejected = $false
        foreach ($ln in $logLines) {
            if (Test-LogcatLineRejection -Line ([string]$ln) -SinceTs $sinceTs -AgentPids $agentPids) {
                $logRejected = $true
                break
            }
        }
        if ($logRejected) {
            $hasFailure = $true
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = "Agen menolak konfigurasi USB (logcat CendoryxUsbProvision: refused/invalid; kemungkinan perangkat sudah enrolled). / Agent refused USB provisioning (check if already enrolled)."
            })
            $tok = ''
            continue
        }

        Write-Host '  Menunggu jawaban server... / Waiting for the server...'
        $snRes = Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'getprop', 'ro.serialno')
        $deviceSerial = if ($snRes.ExitCode -eq 0) { $snRes.Text.Trim() } else { '' }
        if (-not $deviceSerial) { $deviceSerial = $dev }
        $verdict = Get-EnrollmentResult -Token $tok -DeviceSerial $deviceSerial
        $tok = ''
        if ($verdict -ne 'accepted') {
            $hasFailure = $true
            $reason = switch ($verdict) {
                'license' { "Server menolak: jatah perangkat penuh atau lisensi tidak aktif. Perangkat BELUM terdaftar. Tambah jatah di menu Lisensi (atau lepas perangkat lain), unduh skrip baru, jalankan dengan -Reprovision. / Server refused: device seats are full or the license is inactive. Not registered. Add seats (or release another device), download a new script, run it with -Reprovision." }
                'device' { "Server menolak: perangkat ini masih terdaftar (atau terdaftar di lokasi lain). Di menu Perangkat lepas perangkat ini, unduh skrip baru untuk grup di lokasi yang sama, jalankan dengan -Reprovision. / Server refused: this device is still registered (or belongs to another site). Release it under Devices, download a new script for a group of the same site, run it with -Reprovision." }
                'token' { "Server menolak: token habis, kedaluwarsa, atau dicabut. Perangkat BELUM terdaftar. Unduh skrip baru, jalankan dengan -Reprovision. / Server refused: the token is used up, expired or revoked. Not registered. Download a new script, run it with -Reprovision." }
                default { "Tidak ada jawaban dari server bahwa perangkat ini terdaftar. Periksa internet perangkat dan komputer ini, lalu lihat menu Perangkat. Bila tidak ada di sana, unduh skrip baru dan jalankan dengan -Reprovision. / The server never confirmed this device. Check the network of the device and this computer, then look under Devices. If it is not there, download a new script and run it with -Reprovision." }
            }
            switch ($verdict) {
                'none:license' { $reason += " Kemungkinan sebab: jatah perangkat penuh atau lisensi tidak aktif. / Possible cause: device seats full or license inactive." }
                'none:device' { $reason += " Kemungkinan sebab: perangkat masih terdaftar. / Possible cause: the device is still registered." }
                'none:token' { $reason += " Kemungkinan sebab: token habis, kedaluwarsa, atau dicabut. / Possible cause: token used up, expired or revoked." }
            }
            $results.Add([pscustomobject]@{
                Serial = $masked
                Status = 'FAILED'
                Reason = $reason
            })
            continue
        }

        [void](Invoke-AdbCapture -AdbArgs @('-s', $dev, 'shell', 'am', 'start', '-n', 'id.cendoryx.agent/.ui.StatusActivity'))
        $okCount++
        $results.Add([pscustomobject]@{
            Serial = $masked
            Status = 'OK'
            Reason = "Terdaftar di server. / Registered on the server."
        })
    }

    $remaining = Get-RemainingTokenCount
    Write-Host ""
    Write-Host "=== Ringkasan Batch / Batch Summary ==="
    foreach ($r in $results) {
        Write-Host ("  [{0}] {1} - {2}" -f $r.Status, $r.Serial, $r.Reason)
    }
    Write-Host ("Sisa token batch / Remaining batch tokens: {0} / {1}" -f $remaining, $totalTokens)

    if ($hasFailure) {
        Write-LeftoverTokenWarning -Remaining $remaining -Total $totalTokens
        Write-Host ""
        Write-Host "GAGAL / FAILED: ada perangkat yang belum terdaftar. Lihat sebab dan langkahnya di ringkasan di atas. / Some devices are not registered. See the reason and next step in the summary above." -ForegroundColor Red
        exit 1
    }

    if ($hasSkipped -or $remaining -gt 0) {
        Write-LeftoverTokenWarning -Remaining $remaining -Total $totalTokens
    }

    if (-not $KeepScript -and -not $hasFailure -and -not $hasSkipped -and $remaining -eq 0 -and $okCount -gt 0 -and $PSCommandPath -and (Test-Path -LiteralPath $PSCommandPath)) {
        Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $stateFile) {
            Remove-Item -LiteralPath $stateFile -Force -ErrorAction SilentlyContinue
        }
    }

    Write-Host ""
    if ($hasSkipped) {
        Write-Host "SELESAI / DONE: Sebagian perangkat dilewati karena sudah dikelola Cendoryx." -ForegroundColor Yellow
    } else {
        Write-Host "SUKSES / OK: Seluruh perangkat dalam batch selesai diprovisikan." -ForegroundColor Green
    }
} finally {
    if ($Tokens) {
        for ($ti = 0; $ti -lt $Tokens.Count; $ti++) {
            $Tokens[$ti] = ''
        }
    }
    $tok = ''
    $broadcastCmd = ''
    $qToken = ''
    if (Test-Path -LiteralPath $tmpDir) {
        Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
`, "<<BT>>", "`"))
	return b.String()
}

func renderBashProvisionScript(d adbScriptData) string {
	tokenIDs := resolvedTokenIDs(d)
	firstTokenID := ""
	if len(tokenIDs) > 0 {
		firstTokenID = tokenIDs[0]
	}
	safeGroup := sanitizeCommentText(d.GroupName)
	safeFirstID := sanitizeCommentText(firstTokenID)
	safeExpires := sanitizeCommentText(d.ExpiresAt)
	var b strings.Builder
	b.WriteString("#!/usr/bin/env bash\n")
	b.WriteString("# Cendoryx MDM - ADB USB Provisioning Script (macOS / Linux)\n")
	b.WriteString("# Security: Keep file permissions strict because enrollment tokens are embedded: chmod 600 <script.sh>\n")
	b.WriteString("# Keamanan: Lindungi berkas karena berisi token enrollment: chmod 600 <script.sh>\n")
	b.WriteString("# Group: " + safeGroup + "\n")
	b.WriteString("# Batch devices: " + strconv.Itoa(d.DeviceCount) + " | First Token ID: " + safeFirstID + " | Expires: " + safeExpires + "\n")
	b.WriteString("set -euo pipefail\n\n")
	b.WriteString("GROUP_NAME=" + shSingleQuote(safeGroup) + "\n")
	b.WriteString("DEVICE_COUNT=" + strconv.Itoa(d.DeviceCount) + "\n")
	b.WriteString("TOKEN_ID=" + shSingleQuote(firstTokenID) + "\n")
	b.WriteString("TOKEN_IDS=(\n")
	for _, tid := range tokenIDs {
		b.WriteString("  " + shSingleQuote(tid) + "\n")
	}
	b.WriteString(")\n")
	b.WriteString("EXPIRES_AT=" + shSingleQuote(d.ExpiresAt) + "\n")
	b.WriteString("SERVER_URL=" + shSingleQuote(d.ServerURL) + "\n")
	b.WriteString("TOKENS=(\n")
	for _, tok := range d.Tokens {
		b.WriteString("  " + shSingleQuote(tok) + "\n")
	}
	b.WriteString(")\n")
	b.WriteString("SPKI_PINS=" + shSingleQuote(d.SPKIPins) + "\n")
	b.WriteString("AGENT_APK_URL=" + shSingleQuote(d.AgentAPKURL) + "\n")
	b.WriteString("EXPECTED_APK_SHA256=" + shSingleQuote(d.ExpectedAPKSHA256) + "\n")
	b.WriteString("SERVER_CA_PEM=" + shSingleQuote(strings.ReplaceAll(d.ServerCAPEM, "\r\n", "\n")) + "\n\n")

	b.WriteString(`SERIAL="${ANDROID_SERIAL:-}"
SERIAL="${SERIAL#"${SERIAL%%[![:space:]]*}"}"
SERIAL="${SERIAL%"${SERIAL##*[![:space:]]}"}"
ADB_BIN="${ADB:-}"
KEEP_SCRIPT=0
REPROVISION=0
TMP_DIR=""
SCRIPT_SELF="${BASH_SOURCE[0]:-$0}"
SCRIPT_NAME="$(basename -- "$SCRIPT_SELF")"
STATE_BASE="${XDG_STATE_HOME:-${HOME:-${TMPDIR:-/tmp}}/.local/state}/cendoryx-adb"
STATE_KEY="${TOKEN_ID//[^A-Za-z0-9._-]/_}"
[[ -n "$STATE_KEY" ]] || STATE_KEY="batch"
STATE_FILE="$STATE_BASE/${STATE_KEY}.used"

sh_sq() {
  local s="$1"
  local esc="'\''"
  printf "'%s'" "${s//\'/$esc}"
}

is_token_used() {
  local tid="$1"
  [[ -f "$STATE_FILE" ]] && grep -Fxq -- "$tid" "$STATE_FILE"
}

mark_token_used() {
  local tid="$1"
  [[ -n "$tid" ]] || return 0
  mkdir -p "$STATE_BASE"
  if ! is_token_used "$tid"; then
    ( umask 077 && printf '%s\n' "$tid" >> "$STATE_FILE" )
  fi
}

count_remaining_tokens() {
  local rem=0 tid
  for tid in "${TOKEN_IDS[@]}"; do
    if ! is_token_used "$tid"; then
      rem=$((rem + 1))
    fi
  done
  printf '%s' "$rem"
}

warn_leftover_tokens() {
  local rem="$1"
  local tot="$2"
  echo "" >&2
  echo "PERINGATAN KEAMANAN: Skrip '$SCRIPT_NAME' masih menyimpan token enrollment (sisa $rem / $tot). Jika provisioning tidak dilanjutkan, segera cabut sisa token di menu Enrollment -> Cabut Token Batch, lalu hapus berkas '$SCRIPT_NAME'." >&2
  echo "SECURITY WARNING: Script '$SCRIPT_NAME' still contains enrollment tokens (remaining $rem / $tot). If provisioning will not continue, revoke unused tokens in Enrollment -> Revoke Batch Tokens and delete '$SCRIPT_NAME'." >&2
}

fail() {
  echo "" >&2
  echo "ERROR: $1" >&2
  local rem
  rem="$(count_remaining_tokens)"
  warn_leftover_tokens "$rem" "${#TOKENS[@]}"
  exit 1
}

mask_serial() {
  local s="$1"
  local len=${#s}
  if [[ $len -le 4 ]]; then
    printf '****'
  elif [[ $len -le 7 ]]; then
    printf '%s***%s' "${s:0:1}" "${s:len-1:1}"
  else
    printf '****%s' "${s:len-4:4}"
  fi
}

cleanup() {
  local i
  if declare -p TOKENS >/dev/null 2>&1; then
    for ((i = 0; i < ${#TOKENS[@]}; i++)); do
      TOKENS[i]=""
    done
    unset TOKENS || true
  fi
  if [[ -n "${TMP_DIR:-}" && -d "$TMP_DIR" ]]; then
    rm -rf -- "$TMP_DIR"
  fi
}
trap cleanup EXIT

while [[ $# -gt 0 ]]; do
  case "$1" in
    --serial)
      [[ $# -ge 2 ]] || fail "Argumen --serial membutuhkan nilai. / --serial requires a value."
      SERIAL="$2"; shift 2 ;;
    --serial=*)
      SERIAL="${1#*=}"; shift ;;
    --adb)
      [[ $# -ge 2 ]] || fail "Argumen --adb membutuhkan nilai. / --adb requires a value."
      ADB_BIN="$2"; shift 2 ;;
    --keep-script)
      KEEP_SCRIPT=1; shift ;;
    --reprovision)
      REPROVISION=1; shift ;;
    -h|--help)
      echo "Usage: $0 [--serial <id>] [--adb <path>] [--keep-script] [--reprovision]"
      exit 0 ;;
    *)
      fail "Argumen tidak dikenal: $1 / Unknown argument: $1" ;;
  esac
done

logcat_ts_since() {
  local line_ts="$1" since_ts="$2"
  local re_ts='^[0-9]{2}-[0-9]{2}[[:space:]]+[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}$'
  [[ -n "$line_ts" && -n "$since_ts" ]] || return 1
  [[ "$line_ts" =~ $re_ts && "$since_ts" =~ $re_ts ]] || return 1
  local lm="${line_ts:0:2}" ld="${line_ts:3:2}" lt="${line_ts##* }"
  local sm="${since_ts:0:2}" sd="${since_ts:3:2}" st="${since_ts##* }"
  if [[ "$sm" == "12" && "$lm" == "01" ]]; then
    return 0
  fi
  if [[ "$sm" == "01" && "$lm" == "12" ]]; then
    return 1
  fi
  local ldate=$((10#${lm}${ld})) sdate=$((10#${sm}${sd}))
  local ltime=$((10#${lt//[:.]/})) stime=$((10#${st//[:.]/}))
  (( ldate > sdate || (ldate == sdate && ltime >= stime) ))
}

logcat_line_is_rejection() {
  local line="$1" since_ts="$2"
  shift 2
  [[ -n "$line" && -n "$since_ts" ]] || return 1
  local line_ts="" line_pid="" msg=""
  local re_thread='^([0-9]{2}-[0-9]{2}[[:space:]]+[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3})[[:space:]]+([0-9]+)[[:space:]]+[0-9]+[[:space:]]+[VDIWEFA][[:space:]]+CendoryxUsbProvision([[:space:]]*\([[:space:]]*([0-9]+)\))?[[:space:]]*:[[:space:]]*(.*)$'
  local re_time='^([0-9]{2}-[0-9]{2}[[:space:]]+[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3})[[:space:]]+[VDIWEFA]/CendoryxUsbProvision([[:space:]]*\([[:space:]]*([0-9]+)\))?[[:space:]]*:[[:space:]]*(.*)$'
  if [[ "$line" =~ $re_thread ]]; then
    line_ts="${BASH_REMATCH[1]}"
    line_pid="${BASH_REMATCH[4]:-${BASH_REMATCH[2]}}"
    msg="${BASH_REMATCH[5]}"
  elif [[ "$line" =~ $re_time ]]; then
    line_ts="${BASH_REMATCH[1]}"
    line_pid="${BASH_REMATCH[3]}"
    msg="${BASH_REMATCH[4]}"
  else
    return 1
  fi
  logcat_ts_since "$line_ts" "$since_ts" || return 1
  if [[ $# -gt 0 ]]; then
    [[ -n "$line_pid" ]] || return 1
    local matched=0 ap=""
    for ap in "$@"; do
      if [[ "$ap" == "$line_pid" ]]; then
        matched=1
        break
      fi
    done
    [[ "$matched" -eq 1 ]] || return 1
  fi
  grep -Eiq '(^|[^[:alnum:]_])(refused|invalid|missing)([^[:alnum:]_]|$)' <<<"$msg"
}

resolve_adb() {
  if [[ -n "$ADB_BIN" && -x "$ADB_BIN" ]]; then
    printf '%s\n' "$ADB_BIN"
    return 0
  fi
  if command -v adb >/dev/null 2>&1; then
    command -v adb
    return 0
  fi
  for c in "$HOME/Library/Android/sdk/platform-tools/adb" "$HOME/Android/Sdk/platform-tools/adb"; do
    if [[ -x "$c" ]]; then
      printf '%s\n' "$c"
      return 0
    fi
  done
  return 1
}

compute_sha256() {
  local f="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$f" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$f" | awk '{print tolower($1)}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$f" | awk '{print tolower($NF)}'
  else
    fail "Utilitas sha256sum/shasum/openssl tidak tersedia. / No SHA-256 tool found (sha256sum, shasum, or openssl)."
  fi
}

# Only the server can say the device is really registered. Prints accepted, license,
# device, token, or after the wait none / none:<category> (likely cause). The token never
# enters argv.
enrollment_result() {
  local tok="$1" sn="$2" wait="${CENDORYX_ENROLL_WAIT_SECONDS:-90}"
  [[ "$wait" =~ ^[0-9]+$ ]] || wait=90
  if (( ${#wait} > 3 )) || (( 10#$wait > 600 )); then wait=600; fi
  wait=$((10#$wait))
  local likely=none
  sn="${sn//[^A-Za-z0-9._:-]/}"
  local url="${SERVER_URL%/}/v1/agent/enroll/result" deadline=$((SECONDS + wait)) out="" rc=0
  local tls=(--proto '=https' --tlsv1.2)
  while true; do
    rc=0
    if [[ -f "$TMP_DIR/server-ca.pem" ]]; then
      out="$(printf 'header = "Authorization: Bearer %s"\n' "$tok" | curl -fsS --max-time 10 --config - "${tls[@]}" --cacert "$TMP_DIR/server-ca.pem" -H 'Content-Type: application/json' -d "{\"serial_number\":\"$sn\"}" "$url" 2>/dev/null)" || rc=$?
    else
      rc=60
    fi
    if [[ "$rc" -eq 60 || "$rc" -eq 77 ]]; then
      out="$(printf 'header = "Authorization: Bearer %s"\n' "$tok" | curl -fsS --max-time 10 --config - "${tls[@]}" -H 'Content-Type: application/json' -d "{\"serial_number\":\"$sn\"}" "$url" 2>/dev/null)" || out=""
    fi
    case "$out" in
      *'"result":"accepted"'*) echo accepted; return 0 ;;
      *'"category":"license"'*) echo license; return 0 ;;
      *'"category":"device"'*) echo device; return 0 ;;
      *'"category":"token"'*) echo token; return 0 ;;
      *'"possible":"license"'*) likely=none:license ;;
      *'"possible":"device"'*) likely=none:device ;;
      *'"possible":"token"'*) likely=none:token ;;
    esac
    if (( SECONDS >= deadline )); then echo "$likely"; return 0; fi
    sleep 2
  done
}

main() {
  local total_tokens=${#TOKENS[@]}
  local token_index=0
  echo "Cendoryx Provisioning | Group: $GROUP_NAME | Batch tokens: $total_tokens | Expires: $EXPIRES_AT"

  echo "[1/6] Memeriksa adb... / Checking adb..."
  local adb_cmd=""
  if ! adb_cmd="$(resolve_adb)"; then
    local os_hint=""
    if [[ "$(uname -s)" == "Darwin" ]]; then
      os_hint="macOS: brew install --cask android-platform-tools"
    else
      os_hint="Linux: sudo apt install android-sdk-platform-tools"
    fi
    fail "adb tidak ditemukan. Pasang Android Platform-Tools ($os_hint atau https://developer.android.com/tools/releases/platform-tools). / adb not found. Install Android Platform-Tools."
  fi

  echo "[2/6] Memeriksa daftar perangkat ADB... / Checking ADB devices..."
  local dev_out
  if ! dev_out="$("$adb_cmd" devices 2>&1)"; then
    fail "Gagal menjalankan adb devices. / Failed to run adb devices."
  fi
  local online=() unauth=() offline=()
  local id state
  while read -r id state _; do
    id="${id%$'\r'}"
    state="${state%$'\r'}"
    [[ -z "${id:-}" || "$id" == "List" ]] && continue
    case "${state:-}" in
      device) online+=("$id") ;;
      unauthorized) unauth+=("$id") ;;
      offline) offline+=("$id") ;;
    esac
  done <<< "$dev_out"

  local res_serial=() res_status=() res_reason=()
  local targets=()
  local has_failure=0
  local has_skipped=0
  local ok_count=0

  if [[ -n "$SERIAL" ]]; then
    local x
    if [[ ${#unauth[@]} -gt 0 ]]; then
      for x in "${unauth[@]}"; do
        if [[ "$x" == "$SERIAL" ]]; then
          fail "Perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized. Unlock screen and tap 'Allow USB debugging'."
        fi
      done
    fi
    if [[ ${#offline[@]} -gt 0 ]]; then
      for x in "${offline[@]}"; do
        if [[ "$x" == "$SERIAL" ]]; then
          fail "Koneksi ADB offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline. Reconnect USB cable or toggle USB Debugging."
        fi
      done
    fi
    local found=0
    if [[ ${#online[@]} -gt 0 ]]; then
      for x in "${online[@]}"; do
        if [[ "$x" == "$SERIAL" ]]; then found=1; break; fi
      done
    fi
    if [[ "$found" -ne 1 ]]; then
      fail "Perangkat '$(mask_serial "$SERIAL")' tidak ditemukan dalam status authorized (device). / Device '$(mask_serial "$SERIAL")' is not authorized/connected."
    fi
    targets+=("$SERIAL")
  else
    local u o
    if [[ ${#unauth[@]} -gt 0 ]]; then
      for u in "${unauth[@]}"; do
        has_failure=1
        res_serial+=("$(mask_serial "$u")")
        res_status+=("SKIPPED")
        res_reason+=("Perangkat belum diizinkan (unauthorized): buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized: unlock screen and tap 'Allow USB debugging'.")
      done
    fi
    if [[ ${#offline[@]} -gt 0 ]]; then
      for o in "${offline[@]}"; do
        has_failure=1
        res_serial+=("$(mask_serial "$o")")
        res_status+=("SKIPPED")
        res_reason+=("Koneksi ADB offline: cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline: reconnect USB cable or toggle USB Debugging.")
      done
    fi
    if [[ ${#online[@]} -eq 0 ]]; then
      if [[ ${#unauth[@]} -gt 0 ]]; then
        fail "Semua perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / All detected devices are unauthorized. Unlock screen and tap 'Allow USB debugging'."
      fi
      if [[ ${#offline[@]} -gt 0 ]]; then
        fail "Semua perangkat dalam status offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / All detected devices are offline. Reconnect USB cable or toggle USB Debugging."
      fi
      fail "Tidak ada perangkat ADB berstatus 'device'. Aktifkan Developer Options -> USB Debugging, gunakan kabel data USB. (Xiaomi: aktifkan juga 'Install via USB' & 'USB debugging (Security settings)'). / No authorized ADB devices detected. Enable Developer Options -> USB Debugging and use a data cable (Xiaomi: also enable 'Install via USB' & 'USB debugging (Security settings)')."
    fi
    targets=("${online[@]}")
  fi
  echo "  Perangkat siap diproses / Authorized devices to process: ${#targets[@]}"

  echo "[3/6] Mengunduh APK & memverifikasi SHA-256 (sekali)... / Downloading APK & verifying SHA-256 (once)..."
  command -v curl >/dev/null 2>&1 || fail "curl tidak ditemukan. Pasang curl terlebih dahulu. / curl is required."
  TMP_DIR="$(mktemp -d)"
  local tmp_apk="$TMP_DIR/cendoryx-agent.apk"
  # Additive TLS trust matching .ps1: allow HTTPS signed by SERVER_CA_PEM OR system CA store;
  # block http:// downgrade redirects via --proto-redir '=https' and enforce strict TLS verification.
  if [[ -n "$SERVER_CA_PEM" ]]; then
    local ca_file="$TMP_DIR/server-ca.pem"
    umask 077
    printf '%s\n' "$SERVER_CA_PEM" > "$ca_file"
    local dl_rc=0
    curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --max-redirs 5 --cacert "$ca_file" -o "$tmp_apk" "$AGENT_APK_URL" || dl_rc=$?
    if [[ "$dl_rc" -eq 60 || "$dl_rc" -eq 77 ]]; then
      if ! curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --max-redirs 5 -o "$tmp_apk" "$AGENT_APK_URL"; then
        fail "Gagal mengunduh APK agen lewat HTTPS (dengan CA server maupun system CA). / Failed to download agent APK over HTTPS."
      fi
    elif [[ "$dl_rc" -ne 0 ]]; then
      fail "Gagal mengunduh APK agen lewat HTTPS (dengan CA server). / Failed to download agent APK over HTTPS."
    fi
  else
    if ! curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --max-redirs 5 -o "$tmp_apk" "$AGENT_APK_URL"; then
      fail "Gagal mengunduh APK agen lewat HTTPS. / Failed to download agent APK over HTTPS."
    fi
  fi

  local actual_sha
  actual_sha="$(compute_sha256 "$tmp_apk")"
  if [[ "$actual_sha" != "$EXPECTED_APK_SHA256" ]]; then
    rm -f -- "$tmp_apk"
    fail "Checksum SHA-256 APK tidak cocok. Unduhan mungkin korup atau tidak tepercaya. / APK SHA-256 mismatch. Download may be corrupted or untrusted."
  fi

  local idx dev masked dev_num
  for ((idx = 0; idx < ${#targets[@]}; idx++)); do
    dev="${targets[$idx]}"
    masked="$(mask_serial "$dev")"
    dev_num=$((idx + 1))
    echo ""
    echo "--- [$dev_num/${#targets[@]}] Perangkat / Device: $masked ---"

    echo "[4/6] Memeriksa Device Owner & akun perangkat... / Checking Device Owner & device accounts..."
    local dp_out=""
    if ! dp_out="$("$adb_cmd" -s "$dev" shell dumpsys device_policy 2>&1)"; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Gagal membaca status device_policy dari perangkat. / Failed to query dumpsys device_policy.")
      continue
    fi
    local do_block
    do_block="$(printf '%s\n' "$dp_out" | awk '
      /^[[:space:]]*(Current )?Device Owner:/ { in_do=1; indent=match($0,/[^ ]/); print; next }
      in_do {
        if ($0 ~ /^[[:space:]]*$/) { in_do=0; next }
        cur=match($0,/[^ ]/)
        if (cur <= indent) { in_do=0; next }
        print
      }
    ')"
    local already_our_do=0
    if printf '%s\n' "$do_block" | grep -Eq 'package=id\.cendoryx\.agent|ComponentInfo\{id\.cendoryx\.agent/'; then
      already_our_do=1
    elif printf '%s\n' "$do_block" | grep -Eq 'ComponentInfo\{|package='; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Perangkat sudah memiliki Device Owner lain. Lakukan factory reset terlebih dahulu. / Device already has another Device Owner. Factory reset required.")
      continue
    fi
    if [[ "$already_our_do" -eq 1 && "$REPROVISION" -eq 0 ]]; then
      has_skipped=1
      res_serial+=("$masked")
      res_status+=("SKIPPED")
      res_reason+=("Sudah dikelola Cendoryx (Device Owner id.cendoryx.agent aktif); melewati tanpa memakai token. Jalankan dengan --reprovision bila perangkat belum enrolled. / Already managed by Cendoryx (Device Owner id.cendoryx.agent active); skipping without consuming a token. Re-run with --reprovision if not yet enrolled.")
      continue
    fi

    if [[ "$already_our_do" -eq 0 ]]; then
      local accts=""
      if ! accts="$("$adb_cmd" -s "$dev" shell dumpsys account 2>&1)"; then
        has_failure=1
        res_serial+=("$masked")
        res_status+=("FAILED")
        res_reason+=("Gagal membaca daftar akun perangkat. / Failed to query dumpsys account.")
        continue
      fi
      if printf '%s\n' "$accts" | grep -q 'Account {name='; then
        has_failure=1
        res_serial+=("$masked")
        res_status+=("FAILED")
        res_reason+=("Masih ada akun login di perangkat. Hapus semua akun atau factory reset secara offline. / Accounts still exist on device. Remove all accounts or factory reset offline.")
        continue
      fi
    fi

    echo "[5/6] Memasang APK & mengaktifkan Device Owner... / Installing APK & activating Device Owner..."
    install_out=""
    install_rc=0
    install_out="$("$adb_cmd" -s "$dev" install -r "$tmp_apk" 2>&1)" || install_rc=$?
    if [[ "$install_rc" -ne 0 ]] || printf '%s\n' "$install_out" | grep -qE 'INSTALL_FAILED_UPDATE_INCOMPATIBLE|INSTALL_FAILED_VERSION_DOWNGRADE'; then
      has_failure=1
      install_reason="Pemasangan APK gagal (periksa Play Protect atau Xiaomi 'Install via USB'). / APK install failed (check Play Protect or Xiaomi 'Install via USB')."
      if printf '%s\n' "$install_out" | grep -q 'INSTALL_FAILED_UPDATE_INCOMPATIBLE'; then
        install_reason="APK agen sudah terpasang dengan beda kunci tanda tangan (INSTALL_FAILED_UPDATE_INCOMPATIBLE). Hapus aplikasi lama terlebih dahulu; jika sudah menjadi Device Owner, perlu reset pabrik. / Existing agent APK has a different signing key (INSTALL_FAILED_UPDATE_INCOMPATIBLE). Uninstall the existing app first; if already Device Owner, factory reset is required."
      elif printf '%s\n' "$install_out" | grep -q 'INSTALL_FAILED_VERSION_DOWNGRADE'; then
        install_reason="Versi APK yang dipasang lebih lama dari yang sudah ada di perangkat (INSTALL_FAILED_VERSION_DOWNGRADE). Unggah APK versi lebih baru atau hapus aplikasi lama. / Device already has a newer agent APK version (INSTALL_FAILED_VERSION_DOWNGRADE). Upload a newer APK or uninstall the existing app."
      fi
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("$install_reason")
      continue
    fi
    if [[ "$already_our_do" -eq 1 ]]; then
      echo "  Device Owner sudah aktif untuk id.cendoryx.agent. / Device Owner already active for id.cendoryx.agent."
    else
      if ! "$adb_cmd" -s "$dev" shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver >/dev/null 2>&1; then
        has_failure=1
        res_serial+=("$masked")
        res_status+=("FAILED")
        res_reason+=("Gagal mengaktifkan Device Owner (pastikan 0 akun; Xiaomi: 'USB debugging (Security settings)'). / Failed to set Device Owner.")
        continue
      fi
    fi

    echo "[6/6] Mengirim konfigurasi enrollment ke agen... / Sending enrollment config to agent..."
    while [[ "$token_index" -lt "$total_tokens" ]] && is_token_used "${TOKEN_IDS[$token_index]}"; do
      echo "  Melewati token yang sudah terpakai / Skipping already-used token: ${TOKEN_IDS[$token_index]}"
      TOKENS[$token_index]=""
      token_index=$((token_index + 1))
    done
    if [[ "$token_index" -ge "$total_tokens" ]]; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Token batch habis. Unduh skrip baru untuk sisa perangkat. / Batch tokens exhausted. Download a new script for remaining devices.")
      continue
    fi
    local tok="${TOKENS[$token_index]}"
    local tid="${TOKEN_IDS[$token_index]}"
    TOKENS[$token_index]=""
    token_index=$((token_index + 1))
    mark_token_used "$tid"

    local agent_pids=()
    local pid_out="" ptok=""
    if pid_out="$("$adb_cmd" -s "$dev" shell pidof id.cendoryx.agent 2>/dev/null | tr -d '\r')"; then
      for ptok in $pid_out; do
        if [[ "$ptok" =~ ^[0-9]+$ ]]; then
          agent_pids+=("$ptok")
        fi
      done
    fi

    local since_ts=""
    local ts_cand=""
    if ts_cand="$("$adb_cmd" -s "$dev" shell "date '+%m-%d %H:%M:%S.000'" 2>/dev/null | head -n 1 | tr -d '\r' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"; then
      if [[ "$ts_cand" =~ ^[0-9]{2}-[0-9]{2}[[:space:]]+[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}$ ]]; then
        since_ts="$ts_cand"
      fi
    fi

    local q_server q_tok q_pins
    q_server="$(sh_sq "$SERVER_URL")"
    q_tok="$(sh_sq "$tok")"
    q_pins="$(sh_sq "$SPKI_PINS")"
    local b_out="" b_rc=0
    b_out="$(printf "am broadcast -n id.cendoryx.agent/.admin.UsbProvisionReceiver -a id.cendoryx.agent.USB_PROVISION --es server %s --es token %s --es server_spki_pins %s\n" "$q_server" "$q_tok" "$q_pins" | "$adb_cmd" -s "$dev" shell 2>&1)" || b_rc=$?
    q_tok=""

    if printf '%s\n' "$b_out" | grep -Eq 'data="(ERR_[^"]+)"'; then
      local err_code
      err_code="$(printf '%s\n' "$b_out" | sed -n 's/.*data="\(ERR_[^"]*\)".*/\1/p' | head -n 1)"
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Agen menolak konfigurasi USB ($err_code). Pastikan perangkat belum terdaftar. / Agent rejected USB provisioning ($err_code).")
      tok=""
      continue
    fi
    if [[ "$b_rc" -ne 0 ]]; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Pengiriman broadcast USB_PROVISION gagal. / USB_PROVISION broadcast failed.")
      tok=""
      continue
    fi

    sleep 1
    local log_text=""
    if [[ -n "$since_ts" ]]; then
      if ! log_text="$("$adb_cmd" -s "$dev" logcat -d -v threadtime -T "$since_ts" -s 'CendoryxUsbProvision:*' 2>&1)"; then
        log_text="$("$adb_cmd" -s "$dev" logcat -d -v threadtime -t 200 -s 'CendoryxUsbProvision:*' 2>&1 || true)"
      fi
    else
      log_text="$("$adb_cmd" -s "$dev" logcat -d -v threadtime -t 200 -s 'CendoryxUsbProvision:*' 2>&1 || true)"
    fi

    local log_rejected=0 log_line=""
    while IFS= read -r log_line; do
      log_line="${log_line%$'\r'}"
      if logcat_line_is_rejection "$log_line" "$since_ts" ${agent_pids[@]+"${agent_pids[@]}"}; then
        log_rejected=1
        break
      fi
    done <<< "$log_text"
    if [[ "$log_rejected" -eq 1 ]]; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      res_reason+=("Agen menolak konfigurasi USB (logcat CendoryxUsbProvision: refused/invalid; kemungkinan perangkat sudah enrolled). / Agent refused USB provisioning (check if already enrolled).")
      tok=""
      continue
    fi

    echo "  Menunggu jawaban server... / Waiting for the server..."
    local device_serial="" verdict=""
    device_serial="$("$adb_cmd" -s "$dev" shell getprop ro.serialno 2>/dev/null | head -n 1 | tr -d '\r')" || device_serial=""
    [[ -n "$device_serial" ]] || device_serial="$dev"
    verdict="$(enrollment_result "$tok" "$device_serial")"
    tok=""
    if [[ "$verdict" != "accepted" ]]; then
      has_failure=1
      res_serial+=("$masked")
      res_status+=("FAILED")
      case "$verdict" in
        license) res_reason+=("Server menolak: jatah perangkat penuh atau lisensi tidak aktif. Perangkat BELUM terdaftar. Tambah jatah di menu Lisensi (atau lepas perangkat lain), unduh skrip baru, jalankan dengan --reprovision. / Server refused: device seats are full or the license is inactive. Not registered. Add seats (or release another device), download a new script, run it with --reprovision.") ;;
        device) res_reason+=("Server menolak: perangkat ini masih terdaftar (atau terdaftar di lokasi lain). Di menu Perangkat lepas perangkat ini, unduh skrip baru untuk grup di lokasi yang sama, jalankan dengan --reprovision. / Server refused: this device is still registered (or belongs to another site). Release it under Devices, download a new script for a group of the same site, run it with --reprovision.") ;;
        token) res_reason+=("Server menolak: token habis, kedaluwarsa, atau dicabut. Perangkat BELUM terdaftar. Unduh skrip baru, jalankan dengan --reprovision. / Server refused: the token is used up, expired or revoked. Not registered. Download a new script, run it with --reprovision.") ;;
        *) res_reason+=("Tidak ada jawaban dari server bahwa perangkat ini terdaftar. Periksa internet perangkat dan komputer ini, lalu lihat menu Perangkat. Bila tidak ada di sana, unduh skrip baru dan jalankan dengan --reprovision. / The server never confirmed this device. Check the network of the device and this computer, then look under Devices. If it is not there, download a new script and run it with --reprovision.") ;;
      esac
      local last=$((${#res_reason[@]} - 1))
      case "$verdict" in
        none:license) res_reason[$last]+=" Kemungkinan sebab: jatah perangkat penuh atau lisensi tidak aktif. / Possible cause: device seats full or license inactive." ;;
        none:device) res_reason[$last]+=" Kemungkinan sebab: perangkat masih terdaftar. / Possible cause: the device is still registered." ;;
        none:token) res_reason[$last]+=" Kemungkinan sebab: token habis, kedaluwarsa, atau dicabut. / Possible cause: token used up, expired or revoked." ;;
      esac
      continue
    fi

    "$adb_cmd" -s "$dev" shell am start -n id.cendoryx.agent/.ui.StatusActivity >/dev/null 2>&1 || true
    ok_count=$((ok_count + 1))
    res_serial+=("$masked")
    res_status+=("OK")
    res_reason+=("Terdaftar di server. / Registered on the server.")
  done

  local remaining
  remaining="$(count_remaining_tokens)"
  echo ""
  echo "=== Ringkasan Batch / Batch Summary ==="
  for ((idx = 0; idx < ${#res_serial[@]}; idx++)); do
    echo "  [${res_status[$idx]}] ${res_serial[$idx]} - ${res_reason[$idx]}"
  done
  echo "Sisa token batch / Remaining batch tokens: $remaining / $total_tokens"

  if [[ "$has_failure" -ne 0 ]]; then
    warn_leftover_tokens "$remaining" "$total_tokens"
    echo "" >&2
    echo "GAGAL / FAILED: ada perangkat yang belum terdaftar. Lihat sebab dan langkahnya di ringkasan di atas. / Some devices are not registered. See the reason and next step in the summary above." >&2
    exit 1
  fi

  if [[ "$has_skipped" -ne 0 || "$remaining" -gt 0 ]]; then
    warn_leftover_tokens "$remaining" "$total_tokens"
  fi

  if [[ "$KEEP_SCRIPT" -eq 0 && "$has_failure" -eq 0 && "$has_skipped" -eq 0 && "$remaining" -eq 0 && "$ok_count" -gt 0 && -f "$SCRIPT_SELF" ]]; then
    rm -f -- "$SCRIPT_SELF" || true
    if [[ -f "$STATE_FILE" ]]; then
      rm -f -- "$STATE_FILE" || true
    fi
  fi

  echo ""
  if [[ "$has_skipped" -ne 0 ]]; then
    echo "SELESAI / DONE: Sebagian perangkat dilewati karena sudah dikelola Cendoryx."
  else
    echo "SUKSES / OK: Seluruh perangkat dalam batch selesai diprovisikan."
  fi
}

main "$@"
`)
	return strings.ReplaceAll(b.String(), "\r\n", "\n")
}
