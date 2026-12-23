export const CONNECTION_CODE_PREFIX = 'CDX1.'
export const MAX_CONNECTION_CODE_LENGTH = 2048
export const MAX_REGISTRATION_CODE_LENGTH = 128

const HEX64_RE = /^[0-9a-f]{64}$/

export type ConnectionCodeError =
  | 'empty'
  | 'too_long'
  | 'bad_prefix'
  | 'bad_encoding'
  | 'bad_json'
  | 'missing_fields'
  | 'bad_url'
  | 'bad_code'
  | 'bad_fingerprint'

export type ParsedConnectionCode = {
  url: string
  code: string
  fingerprint: string
}

export type ConnectionCodeResult =
  | { ok: true; value: ParsedConnectionCode }
  | { ok: false; error: ConnectionCodeError }

const BASE64URL_RE = /^[A-Za-z0-9_-]+$/
const UNSAFE_TEXT_RE = /[<>"'`\\\s\u0000-\u001f\u007f]/

function isLoopbackHost(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, '')
  if (host === 'localhost' || host === '::1') return true
  const parts = host.split('.')
  if (parts.length === 4 && parts[0] === '127' && parts.every((p) => /^\d{1,3}$/.test(p) && Number(p) <= 255)) {
    return true
  }
  return false
}

/**
 * Matches server/internal/licenseserver/client.go ServerURL:
 * HTTPS origin (no userinfo, query, fragment, or path beyond "/"),
 * or HTTP loopback origin for local development.
 */
export function validateLicenseServerUrl(raw: string): string | null {
  if (typeof raw !== 'string') return null
  const trimmed = raw.trim()
  if (!trimmed || UNSAFE_TEXT_RE.test(trimmed)) return null
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    return null
  }
  if (!parsed.hostname || parsed.username !== '' || parsed.password !== '') return null
  if (parsed.search !== '' || trimmed.includes('?') || parsed.hash !== '' || trimmed.includes('#')) return null
  if (parsed.pathname !== '' && parsed.pathname !== '/') return null
  if (parsed.protocol !== 'https:' && !(parsed.protocol === 'http:' && isLoopbackHost(parsed.hostname))) {
    return null
  }
  return `${parsed.protocol}//${parsed.host}`
}

function decodeBase64UrlUtf8(body: string): string | null {
  if (!body || !BASE64URL_RE.test(body) || body.length % 4 === 1) return null
  const padded = body.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(body.length / 4) * 4, '=')
  try {
    const bin = atob(padded)
    const bytes = Uint8Array.from(bin, (ch) => ch.charCodeAt(0))
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    return null
  }
}

/**
 * Strictly parses a vendor-issued connection code (`CDX1.<base64url JSON>`).
 * Pure function: never logs, persists, or echoes raw input in error results.
 * Unknown JSON fields are ignored.
 */
export function parseConnectionCode(raw: string): ConnectionCodeResult {
  if (typeof raw !== 'string') return { ok: false, error: 'empty' }
  const trimmed = raw.trim()
  if (!trimmed) return { ok: false, error: 'empty' }
  if (trimmed.length > MAX_CONNECTION_CODE_LENGTH) return { ok: false, error: 'too_long' }
  if (!trimmed.startsWith(CONNECTION_CODE_PREFIX)) return { ok: false, error: 'bad_prefix' }

  const body = trimmed.slice(CONNECTION_CODE_PREFIX.length)
  const jsonText = decodeBase64UrlUtf8(body)
  if (jsonText === null) return { ok: false, error: 'bad_encoding' }

  let payload: unknown
  try {
    payload = JSON.parse(jsonText)
  } catch {
    return { ok: false, error: 'bad_json' }
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return { ok: false, error: 'bad_json' }
  }

  const rec = payload as Record<string, unknown>
  if (typeof rec.u !== 'string' || typeof rec.k !== 'string' || typeof rec.f !== 'string') {
    return { ok: false, error: 'missing_fields' }
  }

  const url = validateLicenseServerUrl(rec.u)
  if (!url) return { ok: false, error: 'bad_url' }

  const code = rec.k.trim()
  if (!code || code.length > MAX_REGISTRATION_CODE_LENGTH || UNSAFE_TEXT_RE.test(rec.k)) {
    return { ok: false, error: 'bad_code' }
  }

  // Exact 64 hex chars (no internal/outer spaces, no HTML/junk), normalized to lowercase.
  const rawFp = rec.f
  if (rawFp.length !== 64) return { ok: false, error: 'bad_fingerprint' }
  const fingerprint = rawFp.toLowerCase()
  if (!HEX64_RE.test(fingerprint)) return { ok: false, error: 'bad_fingerprint' }

  return { ok: true, value: { url, code, fingerprint } }
}

/** Short human-readable fingerprint preview (first 8 and last 8 hex chars). */
export function shortAuthorityFingerprint(raw: string): string {
  const fp = raw.trim().toLowerCase()
  return HEX64_RE.test(fp) ? `${fp.slice(0, 8)}…${fp.slice(-8)}` : ''
}
