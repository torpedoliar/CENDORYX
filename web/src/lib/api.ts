/** Base URL of a running Cendoryx API, or null when the app runs as a standalone demo. */
export function resolveApiBase(): string | null {
  const fromQuery = new URLSearchParams(window.location.search).get('api')
  const fromEnv = (import.meta.env.VITE_API_BASE as string | undefined) ?? null
  const raw = (fromQuery ?? fromEnv ?? "").trim()
  if (!raw) return null
  try {
    const u = new URL(raw)
    if (u.protocol !== "http:" && u.protocol !== "https:") return null
    return u.origin
  } catch {
    return null
  }
}

export type ApiDevice = {
  id: string
  tenant_id: string
  site_id: string
  group_id: string
  name: string
  platform: string
  connection_state: string
  compliance_state: string
  attention_reasons: string[]
  last_seen_at?: string
  serial_number?: string
  battery_percent?: number
  applied_policy_version?: number
}

export type ApiDevicesPage = {
  devices: ApiDevice[]
  next_page_token: string
  /** Set only by the unauthenticated demo API; absent when the session path answers. */
  mode?: string
}

export type ApiAdmin = {
  id: string
  email: string
  display_name: string
  role: string
  tenant_id: string
}

export type ApiSession = {
  admin: ApiAdmin
  expires_at: string
}

/**
 * An HTTP error that keeps its status and, when the server sent one, the retry delay,
 * so a caller can tell "wrong code" (401) from "too many attempts" (429) without
 * matching message text.
 */
export class ApiError extends Error {
  readonly status: number
  readonly retryAfterSeconds?: number
  constructor(status: number, message: string, retryAfterSeconds?: number) {
    super(message)
    this.name = "ApiError"
    this.status = status
    this.retryAfterSeconds = retryAfterSeconds
  }
}

async function readApiError(res: Response): Promise<ApiError> {
  let reason = "HTTP " + res.status
  let retryAfterSeconds: number | undefined
  try {
    const body = await res.json()
    if (body && typeof body.reason === "string") reason = body.reason
    if (body && typeof body.retry_after_seconds === "number") retryAfterSeconds = body.retry_after_seconds
  } catch {
    // keep the status-only reason
  }
  return new ApiError(res.status, reason, retryAfterSeconds)
}

export async function fetchDevices(
  base: string,
  opts: {
    pageSize?: number
    pageToken?: string
    siteId?: string
    groupId?: string
    signal?: AbortSignal
    /** "include" only where the server allows credentials for this origin (ADR 0022). */
    credentials?: RequestCredentials
  } = {},
): Promise<ApiDevicesPage> {
  const q = new URLSearchParams()
  if (opts.pageSize) q.set("page_size", String(opts.pageSize))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  if (opts.siteId) q.set("site_id", opts.siteId)
  if (opts.groupId) q.set("group_id", opts.groupId)
  const res = await fetch(base + "/v1/devices" + (q.toString() ? "?" + q.toString() : ""), {
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiDevicesPage
  if (!Array.isArray(body.devices)) throw new Error("Malformed response")
  return body
}

/**
 * Reads the current session. `null` means "sign in required"; `undefined` means the
 * server has no auth endpoints at all (the unauthenticated demo read API), which the
 * app treats as demo mode with live data.
 */
export async function fetchSession(base: string, signal?: AbortSignal): Promise<ApiSession | null | undefined> {
  const res = await fetch(base + "/v1/auth/me", {
    signal,
    credentials: "include",
    headers: { Accept: "application/json" },
  })
  if (res.status === 404) return undefined
  if (res.status === 401) return null
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiSession
}

/**
 * Decides what the server is before the app renders. The first request deliberately omits
 * credentials: the demo read API answers 404 here and refuses credentialed CORS, so
 * asking with the cookie first would fail as a network error instead of "no auth here".
 * Only once the server is known to have auth do we ask again with the cookie.
 */
export async function probeAuth(base: string, signal?: AbortSignal): Promise<ApiSession | null | undefined> {
  const head = await fetch(base + "/v1/auth/me", {
    signal,
    credentials: "omit",
    headers: { Accept: "application/json" },
  })
  if (head.status === 404) return undefined
  if (head.ok) return (await head.json()) as ApiSession
  if (head.status !== 401) throw await readApiError(head)
  return fetchSession(base, signal)
}
export async function signIn(
  base: string,
  body: { email: string; password: string; totp: string },
): Promise<ApiSession> {
  const res = await fetch(base + "/v1/auth/login", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ email: body.email, password: body.password, totp_code: body.totp }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiSession
}

export async function signOut(base: string): Promise<void> {
  const res = await fetch(base + "/v1/auth/logout", { method: "POST", credentials: "include" })
  if (!res.ok && res.status !== 401) throw await readApiError(res)
}

export type ApiTenant = { id: string; name: string }
export type ApiSite = { id: string; name: string; time_zone: string }
export type ApiGroup = { id: string; site_id: string; name: string; device_mode: string }

export async function fetchTenant(base: string, signal?: AbortSignal): Promise<ApiTenant> {
  const res = await fetch(base + "/v1/tenant", { signal, credentials: "include", headers: { Accept: "application/json" } })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiTenant
}

export async function fetchSites(base: string, signal?: AbortSignal): Promise<{ sites: ApiSite[]; next_page_token: string }> {
  // One page is enough for the names a screen resolves at a time; a longer list keeps
  // its short-id fallback rather than blocking the page on dozens of requests.
  const res = await fetch(base + "/v1/sites?page_size=100", { signal, credentials: "include", headers: { Accept: "application/json" } })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { sites: ApiSite[]; next_page_token: string }
  if (!Array.isArray(body.sites)) throw new Error("Malformed response")
  return body
}

export async function fetchGroups(base: string, signal?: AbortSignal): Promise<{ groups: ApiGroup[]; next_page_token: string }> {
  const res = await fetch(base + "/v1/groups?page_size=100", { signal, credentials: "include", headers: { Accept: "application/json" } })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { groups: ApiGroup[]; next_page_token: string }
  if (!Array.isArray(body.groups)) throw new Error("Malformed response")
  return body
}
export type ApiAlert = {
  id: string
  tenant_id?: string
  device_id?: string
  type: string
  severity: "info" | "warning" | "critical"
  status: "open" | "acknowledged" | "resolved"
  summary: string
  raised_at: string
  acknowledged_at?: string
  resolved_at?: string
}

export type ApiAlertsPage = {
  alerts: ApiAlert[]
  next_page_token: string
}

export async function fetchAlerts(
  base: string,
  opts: { status?: string; signal?: AbortSignal } = {},
): Promise<ApiAlert[]> {
  const q = new URLSearchParams()
  q.set("page_size", "100") // one screen: more than 100 keeps only the newest page
  if (opts.status) q.set("status", opts.status)
  const res = await fetch(base + "/v1/alerts?" + q.toString(), {
    signal: opts.signal,
    credentials: "include",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiAlertsPage
  if (!Array.isArray(body.alerts)) throw new Error("Malformed response")
  return body.alerts
}

export async function acknowledgeAlert(base: string, id: string): Promise<ApiAlert> {
  const res = await fetch(base + "/v1/alerts/" + encodeURIComponent(id) + "/acknowledge", {
    method: "POST",
    credentials: "include",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiAlert
}
export type ApiAuditEvent = {
  id: string
  device_id?: string
  actor_type: string
  actor_identifier: string
  action: string
  details: Record<string, unknown>
  occurred_at: string
}

export type ApiAuditPage = {
  events: ApiAuditEvent[]
  next_page_token: string
}

export async function fetchAuditEvents(
  base: string,
  opts: { pageToken?: string; signal?: AbortSignal } = {},
): Promise<ApiAuditPage> {
  const q = new URLSearchParams()
  q.set("page_size", "100")
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  const res = await fetch(base + "/v1/audit-events?" + q.toString(), {
    signal: opts.signal,
    credentials: "include",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiAuditPage
  if (!Array.isArray(body.events)) throw new Error("Malformed response")
  return body
}
/** Short stable label for an opaque UUID: first 8 characters. */
export const shortId = (id: string) => id.slice(0, 8)
