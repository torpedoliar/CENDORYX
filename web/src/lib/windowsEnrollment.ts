import type { ApiEnrollmentConfig, ApiIssuedEnrollmentToken, ApiProvisioningIssue } from './api'

export type WindowsReadiness = {
  ready: boolean
  issues: ApiProvisioningIssue[]
}

export type WindowsEnrollCommands = {
  installCommand: string
  enrollCommand: string
  combinedCommand: string
}

export type WindowsEnrollScript = {
  filename: string
  content: string
}

const CONTROL_OR_LINE_BREAK_RE = /[\x00-\x1f\x7f\u2028\u2029]/
const UNSAFE_URL_CHARS_RE = /[\x00-\x20\x7f'"\\$`\u2018-\u201b\u2028\u2029]/
const SAFE_TOKEN_RE = /^[A-Za-z0-9._-]+$/
const SAFE_PIN_RE = /^[A-Za-z0-9+/=_-]{43,64}$/
const MAX_PINS = 3
const SHA256_BYTES = 32

function normalizeHost(rawHost: string): string {
  let h = rawHost.trim().toLowerCase()
  if (h.startsWith('[') && h.endsWith(']')) {
    h = h.slice(1, -1)
  }
  return h.replace(/\.+$/, '')
}

export function isLocalOrUnspecifiedHost(rawHost: string): boolean {
  const h = normalizeHost(rawHost)
  if (!h || h === 'localhost' || h.endsWith('.localhost')) return true
  if (h === '::1' || h === '0:0:0:0:0:0:0:1' || h === '0.0.0.0' || h === '::') return true
  if (h.startsWith('127.')) return true
  return false
}

/**
 * Evaluates whether the server's enrollment configuration is ready for Windows enrollment.
 * Unlike Android blank-device QR or ADB scripts, Windows only requires a reachable HTTPS
 * agent_public_url and SPKI pins — Android APK settings are not required.
 */
export function evaluateWindowsReadiness(cfg: ApiEnrollmentConfig | null | undefined): WindowsReadiness {
  if (!cfg) {
    return { ready: false, issues: [] }
  }

  const byCode = new Map<string, ApiProvisioningIssue>()
  for (const iss of cfg.issues ?? []) {
    if (iss.code.startsWith('agent_public_url_') || iss.code === 'spki_pins_missing') {
      if (!byCode.has(iss.code)) byCode.set(iss.code, iss)
    }
  }

  const hasUrlIssue = [...byCode.keys()].some((c) => c.startsWith('agent_public_url_'))
  const rawUrl = (cfg.agent_public_url ?? '').trim()
  if (!rawUrl) {
    if (!byCode.has('agent_public_url_missing')) {
      byCode.set('agent_public_url_missing', {
        code: 'agent_public_url_missing',
        field: 'agent_host',
        message: 'Agent public URL is not configured.',
      })
    }
  } else if (!hasUrlIssue) {
    let parsed: URL | null = null
    try {
      parsed = new URL(rawUrl)
    } catch {
      parsed = null
    }
    if (!parsed || parsed.protocol !== 'https:' || !parsed.hostname) {
      byCode.set('agent_public_url_not_https', {
        code: 'agent_public_url_not_https',
        field: 'agent_host',
        message: 'Agent public URL must use https://.',
      })
    } else if (isLocalOrUnspecifiedHost(parsed.hostname)) {
      byCode.set('agent_public_url_localhost', {
        code: 'agent_public_url_localhost',
        field: 'agent_host',
        message: 'Agent public URL points to localhost and cannot be reached by devices.',
      })
    }
  }

  if (cfg.has_spki_pins !== true && !byCode.has('spki_pins_missing')) {
    byCode.set('spki_pins_missing', {
      code: 'spki_pins_missing',
      field: 'spki_pins',
      message: 'Server SPKI pins are not configured.',
    })
  }

  const issues = [...byCode.values()]
  return { ready: issues.length === 0, issues }
}

/**
 * Quotes a literal string for PowerShell using single-quoted strings.
 * PowerShell does not expand `$var`, `$(...)`, or backticks inside single quotes;
 * ASCII and Unicode single-quote delimiters are doubled, and control characters are rejected.
 */
export function psSingleQuote(value: string): string {
  if (CONTROL_OR_LINE_BREAK_RE.test(value)) {
    throw new Error('PowerShell argument contains control or line-break characters')
  }
  return psQuote(value)
}

// psQuote and shQuote keep the value as it is, for commands a person copies; they never throw.
// PowerShell also reads the curly quotes as ', so each one is doubled with itself.
export function psQuote(value: string): string {
  return `'${value.replace(/['\u2018\u2019\u201a\u201b]/g, '$&$&')}'`
}

export function shQuote(value: string): string {
  return `'${value.replace(/'/g, "'\\''")}'`
}

export function validateWindowsServerAddress(raw: string): string {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) {
    throw new Error('server_address is required')
  }
  if (UNSAFE_URL_CHARS_RE.test(trimmed)) {
    throw new Error('server_address contains disallowed characters')
  }
  let u: URL
  try {
    u = new URL(trimmed)
  } catch {
    throw new Error('server_address is not a valid URL')
  }
  if (u.protocol !== 'https:' || !u.hostname || u.username || u.password || u.hash) {
    throw new Error('server_address must be an https:// URL without credentials or fragments')
  }
  if (isLocalOrUnspecifiedHost(u.hostname)) {
    throw new Error('server_address cannot point to localhost or an unspecified address')
  }
  return trimmed
}

export function validateWindowsToken(raw: string): string {
  const trimmed = (raw ?? '').trim()
  if (!trimmed || trimmed.length > 512) {
    throw new Error('token is missing or exceeds maximum length')
  }
  if (!SAFE_TOKEN_RE.test(trimmed)) {
    throw new Error('token contains disallowed characters')
  }
  return trimmed
}

function decodeBase64ByteLength(pin: string): number {
  const std = pin.replace(/-/g, '+').replace(/_/g, '/')
  const pad = std.length % 4 === 0 ? std : std + '='.repeat(4 - (std.length % 4))
  if (typeof atob === 'function') {
    return atob(pad).length
  }
  // Node.js fallback for test harnesses where global atob may be unavailable.
  return Buffer.from(pad, 'base64').length
}

export function validateWindowsSpkiPins(rawPins: readonly string[] | undefined): string[] {
  const pins = (rawPins ?? []).map((p) => p.trim()).filter(Boolean)
  if (pins.length === 0) {
    throw new Error('server_spki_pins is required for pinned TLS enrollment')
  }
  if (pins.length > MAX_PINS) {
    throw new Error(`at most ${MAX_PINS} SPKI pins are supported`)
  }
  for (const pin of pins) {
    if (!SAFE_PIN_RE.test(pin)) {
      throw new Error('server_spki_pins contains an invalid pin format')
    }
    let byteLen = 0
    try {
      byteLen = decodeBase64ByteLength(pin)
    } catch {
      throw new Error('server_spki_pins contains invalid base64')
    }
    if (byteLen !== SHA256_BYTES) {
      throw new Error('each SPKI pin must decode to 32 bytes (SHA-256)')
    }
  }
  return pins
}

export function buildWindowsEnrollCommands(
  issued: Pick<ApiIssuedEnrollmentToken, 'server_address' | 'token' | 'server_spki_pins'>,
): WindowsEnrollCommands {
  const server = validateWindowsServerAddress(issued.server_address)
  const token = validateWindowsToken(issued.token)
  const pins = validateWindowsSpkiPins(issued.server_spki_pins)

  // Step 1 installs only the MSI service without embedding token/pin properties in msiexec;
  // piping to Out-Null makes PowerShell wait for msiexec.exe before running Step 2.
  // The release names the file cendoryx-agent-<version>-x64.msi and the dashboard does not know
  // which one the operator holds: take the highest version in the current folder. Only released
  // names count, so a backup copy or another suffix cannot break the [version] sort.
  const installCommand =
    "$msi = Get-ChildItem .\\cendoryx-agent-*-x64.msi | Where-Object { $_.Name -match '^cendoryx-agent-\\d+(\\.\\d+){1,3}-x64\\.msi$' } | Sort-Object { [version]$_.Name.Split('-')[2] } | Select-Object -Last 1; " +
    "if (-not $msi) { throw 'cendoryx-agent-<version>-x64.msi is not in this folder' }; " +
    'msiexec /i $msi.FullName /qn | Out-Null'
  // Step 2 enrolls via pinned TLS only (never -allow-insecure-http or -system-trust).
  const enrollCommand =
    `& "C:\\Program Files\\Cendoryx Agent\\cendoryx-agent-windows.exe" enroll ` +
    `-server ${psSingleQuote(server)} -token ${psSingleQuote(token)} -pin ${psSingleQuote(pins.join(','))}`

  return {
    installCommand,
    enrollCommand,
    combinedCommand: `${installCommand}\n${enrollCommand}`,
  }
}

export function buildWindowsEnrollScript(
  issued: Pick<ApiIssuedEnrollmentToken, 'id' | 'server_address' | 'token' | 'server_spki_pins'>,
): WindowsEnrollScript {
  const cmds = buildWindowsEnrollCommands(issued)
  const safeShortId = (issued.id ?? '').slice(0, 8).replace(/[^A-Za-z0-9_-]/g, '') || 'token'
  const filename = `enroll-windows-${safeShortId}.ps1`
  const lines = [
    '#Requires -RunAsAdministrator',
    "$ErrorActionPreference = 'Stop'",
    '',
    cmds.installCommand,
    'if ($LASTEXITCODE -ne 0 -and $LASTEXITCODE -ne 3010) {',
    '  throw "msiexec failed with exit code $LASTEXITCODE"',
    '}',
    '',
    cmds.enrollCommand,
    'if ($LASTEXITCODE -ne 0) {',
    '  throw "cendoryx-agent-windows enroll failed with exit code $LASTEXITCODE"',
    '}',
    '',
  ]
  return { filename, content: lines.join('\r\n') }
}
