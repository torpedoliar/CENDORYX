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
	defaultADBScriptTTL = 1800
	minADBScriptTTL     = 300
	maxADBScriptTTL     = 3600
	defaultADBMaxUses   = 1
	maxADBMaxUses       = 10
)

type issueEnrollmentScriptRequest struct {
	GroupID    string `json:"group_id"`
	Platform   string `json:"platform"`
	TTLSeconds *int64 `json:"ttl_seconds"`
	MaxUses    *int   `json:"max_uses"`
}

type provisioningConflictResponse struct {
	Status string              `json:"status"`
	Reason string              `json:"reason"`
	Issues []ProvisioningIssue `json:"issues"`
}

type adbScriptData struct {
	GroupName         string
	TokenID           string
	ExpiresAt         string
	MaxUses           int
	ServerURL         string
	Token             string
	SPKIPins          string
	AgentAPKURL       string
	ExpectedAPKSHA256 string
	ServerCAPEM       string
}

func handleIssueEnrollmentScript(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req issueEnrollmentScriptRequest
	if !decodeBody(w, r, 4<<10, &req, "body must be JSON with group_id, platform, and optional ttl_seconds, max_uses") {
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
	maxUses := defaultADBMaxUses
	if req.MaxUses != nil {
		maxUses = *req.MaxUses
		if maxUses < 1 || maxUses > maxADBMaxUses {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "max_uses must be between 1 and 10"})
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

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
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

	raw, err := newEnrollmentToken()
	if err != nil {
		writeStoreError(w, "generate enrollment token", err)
		return
	}
	if !isTokenSafe(raw) {
		writeStoreError(w, "validate generated token", errors.New("unexpected token character"))
		return
	}

	now := opts.Now().UTC()
	expiresAt := now.Add(time.Duration(ttlSecs) * time.Second)
	t, err := opts.Enrollment.IssueEnrollmentToken(ctx, s.TenantID, store.IssueEnrollment{
		GroupID:       req.GroupID,
		ServerAddress: cfg.AgentPublicURL,
		TokenHash:     store.HashEnrollmentToken(raw),
		ExpiresAt:     expiresAt,
		MaxUses:       maxUses,
	}, now, sessionActor(s))
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group not found"})
			return
		}
		writeStoreError(w, "issue enrollment token", err)
		return
	}

	expiresStr := expiresAt.UTC().Format(time.RFC3339)
	if t.ExpiresAt != nil {
		expiresStr = t.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if opts.Audit != nil {
		if err := opts.Audit.RecordAdminAudit(ctx, s.TenantID, sessionActor(s), "enrollment.adb_script", map[string]string{
			"token_id":   t.ID,
			"group_id":   t.GroupID,
			"platform":   req.Platform,
			"expires_at": expiresStr,
			"max_uses":   strconv.Itoa(maxUses),
		}, now); err != nil {
			slog.Warn("enrollment adb script audit failed", "error", err)
		}
	}

	data := adbScriptData{
		GroupName:         sanitizeCommentText(groupName),
		TokenID:           t.ID,
		ExpiresAt:         expiresStr,
		MaxUses:           maxUses,
		ServerURL:         cfg.AgentPublicURL,
		Token:             raw,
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
	w.Header().Set("X-Cendoryx-Token-Id", t.ID)
	w.Header().Set("X-Cendoryx-Expires-At", expiresStr)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

func resolveScriptGroupName(ctx context.Context, opts Options, tenantID, groupID string) (string, error) {
	norm := ids.Normalize(groupID)
	if opts.Taxonomy == nil {
		if len(norm) >= 8 {
			return norm[:8], nil
		}
		return norm, nil
	}
	pageToken := ""
	for i := 0; i < 50; i++ {
		page, err := opts.Taxonomy.ListGroups(ctx, tenantID, "", 100, pageToken)
		if err != nil {
			return "", err
		}
		for _, g := range page.Groups {
			if ids.Normalize(g.ID) == norm {
				return g.Name, nil
			}
		}
		if page.NextToken == "" {
			break
		}
		pageToken = page.NextToken
	}
	return "", store.ErrGroupNotFound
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
	if raw == "" || strings.ContainsAny(raw, " \t\r\n'\"\\") {
		return false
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

func sanitizeCommentText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '#' || r == '<' || r == '>' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 80 {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "group"
	}
	return out
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func shSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func renderPowerShellProvisionScript(d adbScriptData) string {
	var b strings.Builder
	b.WriteString("<#\n")
	b.WriteString("Cendoryx MDM - ADB USB Provisioning Script (Windows PowerShell 5.1+)\n")
	b.WriteString("Group: " + d.GroupName + "\n")
	b.WriteString("Token ID: " + d.TokenID + " | Expires: " + d.ExpiresAt + " | Max uses: " + strconv.Itoa(d.MaxUses) + "\n")
	b.WriteString("#>\n")
	b.WriteString("param(\n")
	b.WriteString("    [string]$Serial = '',\n")
	b.WriteString("    [string]$AdbPath = '',\n")
	b.WriteString("    [switch]$KeepScript\n")
	b.WriteString(")\n\n")
	b.WriteString("$ErrorActionPreference = 'Stop'\n\n")
	b.WriteString("$GroupName = " + psSingleQuote(d.GroupName) + "\n")
	b.WriteString("$TokenId = " + psSingleQuote(d.TokenID) + "\n")
	b.WriteString("$ExpiresAt = " + psSingleQuote(d.ExpiresAt) + "\n")
	b.WriteString("$MaxUses = " + strconv.Itoa(d.MaxUses) + "\n")
	b.WriteString("$ServerUrl = " + psSingleQuote(d.ServerURL) + "\n")
	b.WriteString("$Token = " + psSingleQuote(d.Token) + "\n")
	b.WriteString("$SpkiPins = " + psSingleQuote(d.SPKIPins) + "\n")
	b.WriteString("$AgentApkUrl = " + psSingleQuote(d.AgentAPKURL) + "\n")
	b.WriteString("$ExpectedApkSha256 = " + psSingleQuote(d.ExpectedAPKSHA256) + "\n")
	b.WriteString("$ServerCaPem = " + psSingleQuote(strings.ReplaceAll(d.ServerCAPEM, "\r\n", "\n")) + "\n\n")

	b.WriteString(strings.ReplaceAll(`function Fail-Provision([string]$Message) {
    Write-Host ""
    Write-Host ("ERROR: " + $Message) -ForegroundColor Red
    exit 1
}

function Resolve-AdbPath {
    if ($AdbPath -and (Test-Path -LiteralPath $AdbPath)) { return $AdbPath }
    if ($env:ADB -and (Test-Path -LiteralPath $env:ADB)) { return $env:ADB }
    $cmd = Get-Command adb -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $candidates = @(
        (Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe'),
        (Join-Path $env:USERPROFILE 'platform-tools\adb.exe')
    )
    foreach ($c in $candidates) {
        if ($c -and (Test-Path -LiteralPath $c)) { return $c }
    }
    return ''
}

function Download-ApkStrict([string]$Url, [string]$OutPath, [string]$CaPem) {
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 -bor 12288
    } catch {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    }
    if (-not $CaPem) {
        Invoke-WebRequest -Uri $Url -OutFile $OutPath -UseBasicParsing
        return
    }
    $certMatches = [regex]::Matches($CaPem, '-----BEGIN CERTIFICATE-----\s*([\s\S]*?)\s*-----END CERTIFICATE-----')
    if ($certMatches.Count -eq 0) {
        throw 'Embedded ServerCAPEM contains no certificates.'
    }
    $caCerts = New-Object 'System.Collections.Generic.List[System.Security.Cryptography.X509Certificates.X509Certificate2]'
    $caThumbs = New-Object 'System.Collections.Generic.List[string]'
    foreach ($m in $certMatches) {
        $b64 = ($m.Groups[1].Value -replace '\s+', '')
        $bytes = [Convert]::FromBase64String($b64)
        $cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 (,$bytes)
        $caCerts.Add($cert)
        $caThumbs.Add($cert.Thumbprint.ToUpperInvariant())
    }
    if (-not ('CendoryxPinnedTls' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Security;
using System.Security.Cryptography.X509Certificates;

public static class CendoryxPinnedTls {
    public static void Download(string url, string outPath, IList<X509Certificate2> caCerts, IList<string> caThumbs) {
        HttpWebRequest req = (HttpWebRequest)WebRequest.Create(url);
        req.Method = "GET";
        req.Timeout = 120000;
        req.ReadWriteTimeout = 120000;
        req.ServerCertificateValidationCallback = delegate(object sender, X509Certificate certificate, X509Chain chain, SslPolicyErrors sslPolicyErrors) {
            if (certificate == null) return false;
            if ((sslPolicyErrors & SslPolicyErrors.RemoteCertificateNotAvailable) != 0) return false;
            if ((sslPolicyErrors & SslPolicyErrors.RemoteCertificateNameMismatch) != 0) return false;
            if (sslPolicyErrors == SslPolicyErrors.None) return true;
            using (X509Chain custom = new X509Chain()) {
                custom.ChainPolicy.RevocationMode = X509RevocationMode.NoCheck;
                custom.ChainPolicy.VerificationFlags = X509VerificationFlags.AllowUnknownCertificateAuthority;
                foreach (X509Certificate2 ca in caCerts) {
                    custom.ChainPolicy.ExtraStore.Add(ca);
                }
                X509Certificate2 leaf = new X509Certificate2(certificate);
                if (!custom.Build(leaf)) return false;
                if (custom.ChainElements.Count == 0) return false;
                string rootThumb = custom.ChainElements[custom.ChainElements.Count - 1].Certificate.Thumbprint.ToUpperInvariant();
                return caThumbs.Contains(rootThumb);
            }
        };
        using (HttpWebResponse resp = (HttpWebResponse)req.GetResponse()) {
            if ((int)resp.StatusCode < 200 || (int)resp.StatusCode >= 300) {
                throw new WebException("HTTP " + (int)resp.StatusCode);
            }
            using (Stream src = resp.GetResponseStream())
            using (FileStream dst = File.Create(outPath)) {
                src.CopyTo(dst);
            }
        }
    }
}
'@
    }
    [CendoryxPinnedTls]::Download($Url, $OutPath, $caCerts, $caThumbs)
}

$tmpDir = Join-Path $env:TEMP ('cdx-adb-' + [guid]::NewGuid().ToString('N').Substring(0, 10))
$tmpApk = Join-Path $tmpDir 'cendoryx-agent.apk'

try {
    Write-Host ("Cendoryx Provisioning | Group: {0} | Token: {1} | Expires: {2}" -f $GroupName, $TokenId, $ExpiresAt)

    Write-Host '[1/6] Memeriksa adb... / Checking adb...'
    $adb = Resolve-AdbPath
    if (-not $adb) {
        Fail-Provision ("adb tidak ditemukan. Pasang Android Platform-Tools lalu jalankan ulang.<<BT>>n" +
            "  Windows: winget install Google.PlatformTools<<BT>>n" +
            "  atau unduh / or download: https://developer.android.com/tools/releases/platform-tools<<BT>>n" +
            "/ adb not found. Install Android Platform-Tools and retry.")
    }

    Write-Host '[2/6] Memeriksa perangkat ADB... / Checking ADB device...'
    $devicesRaw = & $adb devices 2>&1
    if ($LASTEXITCODE -ne 0) {
        Fail-Provision ("Gagal menjalankan adb devices. / Failed to run adb devices.")
    }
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
    if ($Serial) {
        if ($unauthorized -contains $Serial) {
            Fail-Provision "Perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized. Unlock screen and tap 'Allow USB debugging'."
        }
        if ($offline -contains $Serial) {
            Fail-Provision "Koneksi ADB offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline. Reconnect USB cable or toggle USB Debugging."
        }
        if ($online -notcontains $Serial) {
            Fail-Provision ("Perangkat dengan serial '$Serial' tidak ditemukan dalam status authorized (device). Terhubung: $($online -join ', '). / Device '$Serial' is not authorized/connected.")
        }
    } else {
        if ($online.Count -eq 0) {
            if ($unauthorized.Count -gt 0) {
                Fail-Provision "Perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized. Unlock screen and tap 'Allow USB debugging'."
            }
            if ($offline.Count -gt 0) {
                Fail-Provision "Koneksi ADB offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline. Reconnect USB cable or toggle USB Debugging."
            }
            Fail-Provision ("Tidak ada perangkat ADB terhubung. Aktifkan Developer Options -> USB Debugging, gunakan kabel data USB. (Xiaomi: aktifkan juga 'Install via USB' & 'USB debugging (Security settings)'). / No ADB devices detected. Enable Developer Options -> USB Debugging and use a data cable (Xiaomi: also enable 'Install via USB' & 'USB debugging (Security settings)').")
        }
        if ($online.Count -gt 1) {
            Fail-Provision ("Ditemukan lebih dari satu perangkat ($($online -join ', ')). Jalankan ulang dengan -Serial <id>. / Multiple ADB devices connected ($($online -join ', ')). Re-run with -Serial <id>.")
        }
        $Serial = $online[0]
    }
    Write-Host ("  Target: {0}" -f $Serial)

    Write-Host '[3/6] Memeriksa Device Owner & akun perangkat... / Checking Device Owner & device accounts...'
    $dpLines = & $adb -s $Serial shell dumpsys device_policy 2>&1
    if ($LASTEXITCODE -ne 0) {
        Fail-Provision "Gagal membaca status device_policy dari perangkat. / Failed to query dumpsys device_policy."
    }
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
        Fail-Provision "Perangkat sudah memiliki Device Owner lain. Lakukan factory reset terlebih dahulu. / Device already has another Device Owner. Factory reset required."
    }
    if (-not $alreadyOurDo) {
        $accts = (& $adb -s $Serial shell dumpsys account 2>&1) -join "<<BT>>n"
        if ($LASTEXITCODE -ne 0) {
            Fail-Provision "Gagal membaca daftar akun perangkat. / Failed to query dumpsys account."
        }
        if ($accts -match 'Account \{name=') {
            Fail-Provision "Masih ada akun login di perangkat. Hapus semua akun atau factory reset dan lewati Setup Wizard secara offline. / Accounts still exist on device. Remove all accounts or factory reset and skip Setup Wizard offline."
        }
    }

    Write-Host '[4/6] Mengunduh APK & memverifikasi SHA-256... / Downloading APK & verifying SHA-256...'
    New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
    Download-ApkStrict -Url $AgentApkUrl -OutPath $tmpApk -CaPem $ServerCaPem
    $actualSha = (Get-FileHash -LiteralPath $tmpApk -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualSha -ne $ExpectedApkSha256) {
        Remove-Item -LiteralPath $tmpApk -Force -ErrorAction SilentlyContinue
        Fail-Provision "Checksum SHA-256 APK tidak cocok. Unduhan mungkin korup atau tidak tepercaya. / APK SHA-256 mismatch. Download may be corrupted or untrusted."
    }

    Write-Host '[5/6] Memasang APK & mengaktifkan Device Owner... / Installing APK & activating Device Owner...'
    $installOut = (& $adb -s $Serial install -r $tmpApk 2>&1) -join "<<BT>>n"
    if ($LASTEXITCODE -ne 0) {
        Fail-Provision ("Pemasangan APK gagal. Jika diblokir Play Protect, izinkan/nonaktifkan pemindaian Play Protect sementara; di Xiaomi aktifkan 'Install via USB'. / APK install failed. If blocked by Play Protect, allow/disable Play Protect scan; on Xiaomi enable 'Install via USB'.<<BT>>n" + $installOut)
    }
    if ($alreadyOurDo) {
        Write-Host '  Device Owner sudah aktif untuk id.cendoryx.agent. / Device Owner already active for id.cendoryx.agent.'
    } else {
        $dpmOut = (& $adb -s $Serial shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver 2>&1) -join "<<BT>>n"
        if ($LASTEXITCODE -ne 0) {
            Fail-Provision ("Gagal mengaktifkan Device Owner (pastikan 0 akun di perangkat; pada Xiaomi aktifkan 'USB debugging (Security settings)'). / Failed to set Device Owner (ensure 0 accounts on device; on Xiaomi enable 'USB debugging (Security settings)').<<BT>>n" + $dpmOut)
        }
    }

    Write-Host '[6/6] Mengirim konfigurasi enrollment ke agen... / Sending enrollment config to agent...'
    $qServer = "'" + ($ServerUrl -replace "'", "'\''") + "'"
    $qToken = "'" + ($Token -replace "'", "'\''") + "'"
    $qPins = "'" + ($SpkiPins -replace "'", "'\''") + "'"
    $broadcastCmd = "am broadcast -n id.cendoryx.agent/.admin.UsbProvisionReceiver -a id.cendoryx.agent.USB_PROVISION --es server $qServer --es token $qToken --es server_spki_pins $qPins"
    $broadcastOut = ($broadcastCmd | & $adb -s $Serial shell 2>&1) -join "<<BT>>n"
    $broadcastExit = $LASTEXITCODE
    $broadcastCmd = ''
    $qToken = ''
    if ($broadcastOut -match 'data="(ERR_[^"]+)"') {
        Fail-Provision ("Agen menolak konfigurasi USB ($($Matches[1])). Pastikan perangkat belum pernah terdaftar dan belum ada kredensial aktif; lakukan factory reset atau unenroll terlebih dahulu. / Agent rejected USB provisioning ($($Matches[1])). Ensure device is not already enrolled.")
    }
    if ($broadcastExit -ne 0) {
        Fail-Provision "Pengiriman broadcast USB_PROVISION gagal. / USB_PROVISION broadcast failed."
    }

    & $adb -s $Serial shell am start -n id.cendoryx.agent/.ui.StatusActivity *> $null
    $Token = ''

    if ($MaxUses -eq 1 -and -not $KeepScript -and $PSCommandPath -and (Test-Path -LiteralPath $PSCommandPath)) {
        Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
    }

    Write-Host ''
    Write-Host ("SUKSES / OK: Provisioning ADB selesai pada {0}." -f $Serial) -ForegroundColor Green
    Write-Host "Periksa layar perangkat hingga tampil 'Status: enrolled', lalu verifikasi di dashboard menu /devices. / Verify 'Status: enrolled' on device screen and check /devices on the dashboard."
} finally {
    $Token = ''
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
	var b strings.Builder
	b.WriteString("#!/usr/bin/env bash\n")
	b.WriteString("# Cendoryx MDM - ADB USB Provisioning Script (macOS / Linux)\n")
	b.WriteString("# Group: " + d.GroupName + "\n")
	b.WriteString("# Token ID: " + d.TokenID + " | Expires: " + d.ExpiresAt + " | Max uses: " + strconv.Itoa(d.MaxUses) + "\n")
	b.WriteString("set -euo pipefail\n\n")
	b.WriteString("GROUP_NAME=" + shSingleQuote(d.GroupName) + "\n")
	b.WriteString("TOKEN_ID=" + shSingleQuote(d.TokenID) + "\n")
	b.WriteString("EXPIRES_AT=" + shSingleQuote(d.ExpiresAt) + "\n")
	b.WriteString("MAX_USES=" + strconv.Itoa(d.MaxUses) + "\n")
	b.WriteString("SERVER_URL=" + shSingleQuote(d.ServerURL) + "\n")
	b.WriteString("TOKEN=" + shSingleQuote(d.Token) + "\n")
	b.WriteString("SPKI_PINS=" + shSingleQuote(d.SPKIPins) + "\n")
	b.WriteString("AGENT_APK_URL=" + shSingleQuote(d.AgentAPKURL) + "\n")
	b.WriteString("EXPECTED_APK_SHA256=" + shSingleQuote(d.ExpectedAPKSHA256) + "\n")
	b.WriteString("SERVER_CA_PEM=" + shSingleQuote(strings.ReplaceAll(d.ServerCAPEM, "\r\n", "\n")) + "\n\n")

	b.WriteString(`SERIAL=""
ADB_BIN="${ADB:-}"
KEEP_SCRIPT=0
TMP_DIR=""

fail() {
  echo "" >&2
  echo "ERROR: $1" >&2
  exit 1
}

cleanup() {
  TOKEN=""
  unset TOKEN || true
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
    -h|--help)
      echo "Usage: $0 [--serial <id>] [--adb <path>] [--keep-script]"
      exit 0 ;;
    *)
      fail "Argumen tidak dikenal: $1 / Unknown argument: $1" ;;
  esac
done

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

main() {
  local script_self="${BASH_SOURCE[0]:-$0}"
  echo "Cendoryx Provisioning | Group: $GROUP_NAME | Token: $TOKEN_ID | Expires: $EXPIRES_AT"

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

  echo "[2/6] Memeriksa perangkat ADB... / Checking ADB device..."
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
      fail "Perangkat '$SERIAL' tidak ditemukan dalam status authorized (device). / Device '$SERIAL' is not authorized/connected."
    fi
  else
    if [[ ${#online[@]} -eq 0 ]]; then
      if [[ ${#unauth[@]} -gt 0 ]]; then
        fail "Perangkat belum diizinkan (unauthorized). Buka kunci layar lalu ketuk 'Izinkan debugging USB'. / Device is unauthorized. Unlock screen and tap 'Allow USB debugging'."
      fi
      if [[ ${#offline[@]} -gt 0 ]]; then
        fail "Koneksi ADB offline. Cabut-pasang kabel USB atau aktifkan ulang USB Debugging. / ADB device is offline. Reconnect USB cable or toggle USB Debugging."
      fi
      fail "Tidak ada perangkat ADB terhubung. Aktifkan Developer Options -> USB Debugging, gunakan kabel data USB. (Xiaomi: aktifkan juga 'Install via USB' & 'USB debugging (Security settings)'). / No ADB devices detected. Enable Developer Options -> USB Debugging and use a data cable (Xiaomi: also enable 'Install via USB' & 'USB debugging (Security settings)')."
    fi
    if [[ ${#online[@]} -gt 1 ]]; then
      fail "Ditemukan lebih dari satu perangkat (${online[*]}). Jalankan ulang dengan --serial <id>. / Multiple ADB devices connected (${online[*]}). Re-run with --serial <id>."
    fi
    SERIAL="${online[0]}"
  fi
  echo "  Target: $SERIAL"

  echo "[3/6] Memeriksa Device Owner & akun perangkat... / Checking Device Owner & device accounts..."
  local dp_out
  if ! dp_out="$("$adb_cmd" -s "$SERIAL" shell dumpsys device_policy 2>&1)"; then
    fail "Gagal membaca status device_policy dari perangkat. / Failed to query dumpsys device_policy."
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
    fail "Perangkat sudah memiliki Device Owner lain. Lakukan factory reset terlebih dahulu. / Device already has another Device Owner. Factory reset required."
  fi

  if [[ "$already_our_do" -eq 0 ]]; then
    local accts
    if ! accts="$("$adb_cmd" -s "$SERIAL" shell dumpsys account 2>&1)"; then
      fail "Gagal membaca daftar akun perangkat. / Failed to query dumpsys account."
    fi
    if printf '%s\n' "$accts" | grep -q 'Account {name='; then
      fail "Masih ada akun login di perangkat. Hapus semua akun atau factory reset dan lewati Setup Wizard secara offline. / Accounts still exist on device. Remove all accounts or factory reset and skip Setup Wizard offline."
    fi
  fi

  echo "[4/6] Mengunduh APK & memverifikasi SHA-256... / Downloading APK & verifying SHA-256..."
  command -v curl >/dev/null 2>&1 || fail "curl tidak ditemukan. Pasang curl terlebih dahulu. / curl is required."
  TMP_DIR="$(mktemp -d)"
  local tmp_apk="$TMP_DIR/cendoryx-agent.apk"
  if [[ -n "$SERVER_CA_PEM" ]]; then
    local ca_file="$TMP_DIR/server-ca.pem"
    umask 077
    printf '%s\n' "$SERVER_CA_PEM" > "$ca_file"
    if ! curl -fsSL --proto '=https' --tlsv1.2 --cacert "$ca_file" -o "$tmp_apk" "$AGENT_APK_URL"; then
      fail "Gagal mengunduh APK agen lewat HTTPS (dengan CA server). / Failed to download agent APK over HTTPS."
    fi
  else
    if ! curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp_apk" "$AGENT_APK_URL"; then
      fail "Gagal mengunduh APK agen lewat HTTPS. / Failed to download agent APK over HTTPS."
    fi
  fi

  local actual_sha
  actual_sha="$(compute_sha256 "$tmp_apk")"
  if [[ "$actual_sha" != "$EXPECTED_APK_SHA256" ]]; then
    rm -f -- "$tmp_apk"
    fail "Checksum SHA-256 APK tidak cocok. Unduhan mungkin korup atau tidak tepercaya. / APK SHA-256 mismatch. Download may be corrupted or untrusted."
  fi

  echo "[5/6] Memasang APK & mengaktifkan Device Owner... / Installing APK & activating Device Owner..."
  local install_out
  if ! install_out="$("$adb_cmd" -s "$SERIAL" install -r "$tmp_apk" 2>&1)"; then
    fail "Pemasangan APK gagal. Jika diblokir Play Protect, izinkan/nonaktifkan pemindaian Play Protect sementara; di Xiaomi aktifkan 'Install via USB'. / APK install failed. If blocked by Play Protect, allow/disable Play Protect scan; on Xiaomi enable 'Install via USB'. ($install_out)"
  fi
  if [[ "$already_our_do" -eq 1 ]]; then
    echo "  Device Owner sudah aktif untuk id.cendoryx.agent. / Device Owner already active for id.cendoryx.agent."
  else
    local dpm_out
    if ! dpm_out="$("$adb_cmd" -s "$SERIAL" shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver 2>&1)"; then
      fail "Gagal mengaktifkan Device Owner (pastikan 0 akun di perangkat; pada Xiaomi aktifkan 'USB debugging (Security settings)'). / Failed to set Device Owner (ensure 0 accounts on device; on Xiaomi enable 'USB debugging (Security settings)'). ($dpm_out)"
    fi
  fi

  echo "[6/6] Mengirim konfigurasi enrollment ke agen... / Sending enrollment config to agent..."
  local b_out b_rc=0
  b_out="$(printf "am broadcast -n id.cendoryx.agent/.admin.UsbProvisionReceiver -a id.cendoryx.agent.USB_PROVISION --es server '%s' --es token '%s' --es server_spki_pins '%s'\n" "$SERVER_URL" "$TOKEN" "$SPKI_PINS" | "$adb_cmd" -s "$SERIAL" shell 2>&1)" || b_rc=$?
  TOKEN=""
  unset TOKEN || true

  if printf '%s\n' "$b_out" | grep -Eq 'data="(ERR_[^"]+)"'; then
    local err_code
    err_code="$(printf '%s\n' "$b_out" | sed -n 's/.*data="\(ERR_[^"]*\)".*/\1/p' | head -n 1)"
    fail "Agen menolak konfigurasi USB ($err_code). Pastikan perangkat belum pernah terdaftar dan belum ada kredensial aktif; lakukan factory reset atau unenroll terlebih dahulu. / Agent rejected USB provisioning ($err_code). Ensure device is not already enrolled."
  fi
  if [[ "$b_rc" -ne 0 ]]; then
    fail "Pengiriman broadcast USB_PROVISION gagal. / USB_PROVISION broadcast failed."
  fi

  "$adb_cmd" -s "$SERIAL" shell am start -n id.cendoryx.agent/.ui.StatusActivity >/dev/null 2>&1 || true

  if [[ "$MAX_USES" -eq 1 && "$KEEP_SCRIPT" -eq 0 && -f "$script_self" ]]; then
    rm -f -- "$script_self" || true
  fi

  echo ""
  echo "SUKSES / OK: Provisioning ADB selesai pada $SERIAL."
  echo "Periksa layar perangkat hingga tampil 'Status: enrolled', lalu verifikasi di dashboard menu /devices. / Verify 'Status: enrolled' on device screen and check /devices on the dashboard."
}

main "$@"
`)
	return strings.ReplaceAll(b.String(), "\r\n", "\n")
}
