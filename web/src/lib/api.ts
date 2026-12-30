/** Base URL of a running Cendoryx API, or null when the app runs as a standalone demo. */
export function resolveApiBase(): string | null {
  const fromEnv = (import.meta.env.VITE_API_BASE as string | undefined) ?? null
  // ?api= is a development aid. A production build that names its API (the compose image
  // sets VITE_API_BASE=.) ignores it: otherwise a link like ?api=https://evil would show
  // the real sign-in page and post the admin's password to someone else.
  const fromQuery = fromEnv && !import.meta.env.DEV ? null : new URLSearchParams(window.location.search).get('api')
  const raw = (fromQuery ?? fromEnv ?? "").trim()
  if (!raw) return null
  // "same-origin" (or a bare ".") means the page and the API share one origin — the
  // reverse-proxy deployment (ADR 0051 / compose web service) serves both without ?api=.
  if (raw === "." || raw.toLowerCase() === "same-origin") return window.location.origin
  try {
    const u = new URL(raw)
    if (u.protocol !== "http:" && u.protocol !== "https:") return null
    return u.origin
  } catch {
    return null
  }
}

export type ApiCurrentShift = {
  employee_id: string
  name?: string
  started_at: string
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
  agent_version?: string
  agent_version_code?: number
  /** Hardware facts (roadmap Fase 1): reported by the device, omitted while unknown. */
  manufacturer?: string
  model?: string
  os_version?: string
  sdk_int?: number
  security_patch?: string
  battery_cycle_count?: number
  /** Identity and network inventory (Task 19). IMEI/MEID are only sent to roles holding devices.manage. */
  imei?: string
  meid?: string
  wifi_mac?: string
  /** "<unknown ssid>" when the device cannot read it (location off). */
  wifi_ssid?: string
  ip_address?: string
  carrier?: string
  signal_dbm?: number
  policy_version_seen?: number
  /** Enforcement report (ADR 0041): applied is only set once every rule reached a terminal state. */
  applied_policy_version?: number
  policy_apply_state?: "pending" | "applied" | "partial" | string
  policy_rule_status?: ApiPolicyRuleStatus[]
  credential_kind?: "mtls-cert" | "bearer" | string
  credential_not_after?: string
  credential_key_level?: "trusted_environment" | "strong_box" | "software" | string
  credential_attestation?: {
    security_level?: string
    verified_boot_state?: number
    device_locked?: boolean
    attestation_version?: number
    keymaster_version?: number
  }
  /**
   * True while an operator holds the device. Always present; `current_shift` carries the
   * identity and is only emitted to roles with custody.read (ADR 0046/0047).
   */
  holder_present: boolean
  /** True when AccessibilityService remote control is enabled on the device (Task 23). */
  control_available?: boolean
  /** RFC3339 deadline while admin-PIN kiosk exit pause is active (migration 0060). */
  kiosk_paused_until?: string
  /** Set once an admin released the device (ADR 0067); only the detail read returns it. */
  retired_at?: string
  /** Two-stage release (ADR 0067): set on the detail read, "done" right after release. */
  release_state?: "pending" | "done" | string
  /** RFC3339: when a pending handset's credential runs out; only while release_state is "pending". */
  release_deadline?: string
  /** True while awaiting wipe ack before automatic retirement (migration 0060). */
  retire_on_wipe?: boolean
  current_shift?: ApiCurrentShift
}

export type ApiPolicyRuleStatus = {
  rule: string
  state: "applied" | "waiting" | "unsupported" | "failed" | string
  reason?: string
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
  /** May change the installation's own settings (pilot plan Task 2). */
  instance_admin?: boolean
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
export type ApiProvisioningIssue = {
  code: string
  field: string
  message: string
}

export class ApiError extends Error {
  readonly status: number
  readonly reason: string
  readonly retryAfterSeconds?: number
  /** The machine-readable `status` string the server sent (e.g. "totp_required"). */
  readonly code?: string
  readonly preflight?: ApiKioskPreflight
  readonly issues?: ApiProvisioningIssue[]
  readonly requestId?: string
  /** The parsed JSON body, for conflicts that carry structured data (e.g. update approval). */
  readonly data?: Record<string, unknown>
  constructor(
    status: number,
    message: string,
    retryAfterSeconds?: number,
    code?: string,
    preflight?: ApiKioskPreflight,
    issues?: ApiProvisioningIssue[],
    requestId?: string,
    data?: Record<string, unknown>,
  ) {
    super(message)
    this.name = "ApiError"
    this.status = status
    this.reason = message
    this.retryAfterSeconds = retryAfterSeconds
    this.code = code
    this.preflight = preflight
    this.issues = issues
    this.requestId = requestId
    this.data = data
  }
}

/** Fired when an authenticated call comes back 401: the session ended (expiry, revoke). */
export const SESSION_EXPIRED_EVENT = "cendoryx:session-expired"

async function readApiError(res: Response): Promise<ApiError> {
  // A 401 from anything but the sign-in calls means the server-side session is gone.
  // One app-wide signal sends the admin back to sign-in instead of every panel showing
  // "HTTP 401" on its own.
  if (res.status === 401 && typeof window !== "undefined") {
    let path = ""
    try { path = new URL(res.url).pathname } catch { /* opaque url */ }
    if (path && !path.startsWith("/v1/auth/") && !path.startsWith("/v1/agent/") && !path.startsWith("/v1/partner/")) {
      window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT))
    }
  }
  return readApiErrorBody(res)
}

async function readApiErrorBody(res: Response): Promise<ApiError> {
  let reason = "HTTP " + res.status
  let retryAfterSeconds: number | undefined
  let code: string | undefined
  let preflight: ApiKioskPreflight | undefined
  let issues: ApiProvisioningIssue[] | undefined
  let data: Record<string, unknown> | undefined
  const requestId = res.headers.get("X-Request-Id")?.trim() || undefined
  try {
    const body = await res.json()
    if (body && typeof body === "object") data = body as Record<string, unknown>
    if (body && typeof body.reason === "string") reason = body.reason
    if (body && typeof body.status === "string") code = body.status
    if (body && typeof body.retry_after_seconds === "number") retryAfterSeconds = body.retry_after_seconds
    if (body && body.preflight && typeof body.preflight === "object") preflight = body.preflight as ApiKioskPreflight
    if (body && Array.isArray(body.issues)) issues = body.issues as ApiProvisioningIssue[]
  } catch {
    // keep the status-only reason
  }
  return new ApiError(res.status, reason, retryAfterSeconds, code, preflight, issues, requestId, data)
}

export type ApiCustodySession = {
  id: string
  device_id: string
  device_name: string
  site_id: string
  /** The site's IANA zone; the dashboard renders session times in the site's local time. */
  site_time_zone?: string
  employee_id: string
  operator_name: string
  started_at: string
  ended_at?: string
  close_reason?: string
  active: boolean
}

export type ApiCustodyPage = {
  sessions: ApiCustodySession[]
  next_page_token: string
}

/** Live custody history (ADR 0009): shift sessions, newest first. */
/**
 * Custody reads are operator PII behind slower queries: one request may take a moment,
 * but a hung dashboard is worse than a late one — every custody/usage fetch gets a hard
 * 6 s deadline, composed with the caller's own abort signal if it has one.
 */
const CUSTODY_TIMEOUT_MS = 6_000

async function fetchWithDeadline(url: string, signal: AbortSignal | undefined, credentials: RequestCredentials): Promise<Response> {
  const controller = new AbortController()
  const onCallerAbort = () => controller.abort()
  signal?.addEventListener("abort", onCallerAbort)
  const timer = setTimeout(() => controller.abort(), CUSTODY_TIMEOUT_MS)
  try {
    return await fetch(url, { signal: controller.signal, credentials, headers: { Accept: "application/json" } })
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener("abort", onCallerAbort)
  }
}

export async function fetchCustodySessions(
  base: string,
  opts: {
    pageSize?: number
    pageToken?: string
    deviceId?: string
    employeeId?: string
    activeOnly?: boolean
    signal?: AbortSignal
    credentials?: RequestCredentials
  } = {},
): Promise<ApiCustodyPage> {
  const q = new URLSearchParams()
  if (opts.pageSize) q.set("page_size", String(opts.pageSize))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  if (opts.deviceId) q.set("device_id", opts.deviceId)
  if (opts.employeeId) q.set("employee_id", opts.employeeId)
  if (opts.activeOnly) q.set("active", "true")
  const res = await fetchWithDeadline(base + "/v1/custody/sessions" + (q.toString() ? "?" + q.toString() : ""), opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiCustodyPage
  if (!Array.isArray(body.sessions)) throw new Error("Malformed response")
  return body
}

export async function fetchDevices(
  base: string,
  opts: {
    pageSize?: number
    pageToken?: string
    siteId?: string
    groupId?: string
    /** Substring of serial number, model or device id. */
    query?: string
    /** Only devices still waiting to lift their restrictions (GET /v1/devices?releasing=true). */
    releasing?: boolean
    signal?: AbortSignal
    /** "include" only where the server allows credentials for this origin (ADR 0022). */
    credentials?: RequestCredentials
  } = {},
): Promise<ApiDevicesPage> {
  const q = new URLSearchParams()
  if (opts.query?.trim()) q.set("q", opts.query.trim())
  if (opts.pageSize) q.set("page_size", String(opts.pageSize))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  if (opts.siteId) q.set("site_id", opts.siteId)
  if (opts.groupId) q.set("group_id", opts.groupId)
  if (opts.releasing) q.set("releasing", "true")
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
/** probeAuth answers "setup" when the installation still needs its first-run wizard. */
export const SETUP_REQUIRED = "setup" as const

export async function probeAuth(base: string, signal?: AbortSignal): Promise<ApiSession | null | undefined | typeof SETUP_REQUIRED> {
  const head = await fetch(base + "/v1/auth/me", {
    signal,
    credentials: "omit",
    headers: { Accept: "application/json" },
  })
  if (head.status === 404) return undefined
  if (head.status === 503) {
    const body = (await head.json().catch(() => null)) as { status?: string } | null
    if (body?.status === "setup_required") return SETUP_REQUIRED
    throw new ApiError(503, "server not ready", undefined, body?.status)
  }
  if (head.ok) return (await head.json()) as ApiSession
  if (head.status !== 401) throw await readApiError(head)
  return fetchSession(base, signal)
}
/* ── First-run setup (pilot plan Task 5) ─────────────────────────────── */

export type ApiSetupInput = {
  code: string
  organization: string
  site_name: string
  time_zone: string
  group_name: string
  device_mode: "dedicated" | "shared_login" | "shared_anonymous"
  admin_name: string
  admin_email: string
  password: string
  totp_secret?: string
  totp_code?: string
  dashboard_url?: string
  agent_host?: string
  smtp_addr?: string
  smtp_from?: string
}

async function setupPost<T>(base: string, path: string, body: unknown): Promise<T> {
  const res = await fetchWithDeadlineInit(base + "/v1/setup/" + path, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: "omit",
    body: JSON.stringify(body),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as T
}

export type ApiSetupVerify = {
  status: string
  suggested_agent_host?: string
  agent_port?: number
  dashboard_port?: number
}

/** Checks the one-time setup code without spending it. */
export const verifySetupCode = (base: string, code: string) => setupPost<ApiSetupVerify>(base, "verify", { code })

/** A fresh authenticator secret for the first admin. */
export const beginSetupTOTP = (base: string, code: string, email: string) =>
  setupPost<{ secret: string; otpauth_uri: string }>(base, "totp", { code, email })

/** Proves the authenticator app before the wizard leaves the admin step. */
export const verifySetupTOTP = (base: string, code: string, totp_secret: string, totp_code: string) =>
  setupPost<{ status: string }>(base, "totp/verify", { code, totp_secret, totp_code })

export const completeSetup = (base: string, input: ApiSetupInput) =>
  setupPost<{ status: string; admin_email: string }>(base, "complete", input)

export async function signIn(
  base: string,
  body: { email: string; password: string; totp?: string },
): Promise<ApiSession> {
  const res = await fetch(base + "/v1/auth/login", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ email: body.email, password: body.password, totp_code: body.totp ?? "" }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiSession
}

export type ApiTwoFactorState = { two_factor_enabled: boolean }

/** The caller's own second-factor state (ADR 0051). */
export async function fetchTwoFactor(base: string, signal?: AbortSignal): Promise<ApiTwoFactorState> {
  const res = await fetch(base + "/v1/auth/2fa", { signal, credentials: "include", headers: { Accept: "application/json" } })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiTwoFactorState
}

export type ApiTwoFactorBegin = { secret: string; otpauth_uri: string }

export async function beginTwoFactor(base: string, password: string): Promise<ApiTwoFactorBegin> {
  const res = await fetch(base + "/v1/auth/2fa/begin", {
    method: "POST", credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ password }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiTwoFactorBegin
}

export async function confirmTwoFactor(base: string, secret: string, code: string, password: string): Promise<ApiTwoFactorState> {
  const res = await fetch(base + "/v1/auth/2fa/confirm", {
    method: "POST", credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ secret, code, password }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiTwoFactorState
}

export async function disableTwoFactor(base: string, password: string): Promise<ApiTwoFactorState> {
  const res = await fetch(base + "/v1/auth/2fa/disable", {
    method: "POST", credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ password }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiTwoFactorState
}

export async function signOut(base: string): Promise<void> {
  const res = await fetch(base + "/v1/auth/logout", { method: "POST", credentials: "include" })
  if (!res.ok && res.status !== 401) throw await readApiError(res)
}

export type ApiTenant = { id: string; name: string }
export type ApiSite = { id: string; name: string; time_zone: string; latitude?: number; longitude?: number; radius_m?: number }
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

export async function fetchGroups(base: string, signal?: AbortSignal, credentials: RequestCredentials = "include"): Promise<{ groups: ApiGroup[]; next_page_token: string }> {
  const res = await fetch(base + "/v1/groups?page_size=100", { signal, credentials, headers: { Accept: "application/json" } })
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
  /** Names behind device_id, so the screen never shows a bare UUID. */
  device_name?: string
  site_id?: string
  site_name?: string
  raised_at: string
  acknowledged_at?: string
  resolved_at?: string
}

export type ApiAlertsPage = {
  alerts: ApiAlert[]
  next_page_token: string
}

type AlertQuery = { status?: string; type?: string; siteId?: string; pageToken?: string; signal?: AbortSignal }

export async function fetchAlerts(base: string, opts: AlertQuery = {}): Promise<ApiAlert[]> {
  return (await fetchAlertsPage(base, opts)).alerts
}

export async function fetchAlertsPage(base: string, opts: AlertQuery = {}): Promise<ApiAlertsPage> {
  const q = new URLSearchParams()
  q.set("page_size", "100") // one screen: more than 100 keeps only the newest page
  if (opts.status) q.set("status", opts.status)
  if (opts.type) q.set("type", opts.type)
  if (opts.siteId) q.set("site_id", opts.siteId)
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  const res = await fetch(base + "/v1/alerts?" + q.toString(), {
    signal: opts.signal,
    credentials: "include",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiAlertsPage
  if (!Array.isArray(body.alerts)) throw new Error("Malformed response")
  return body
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

/** One bell card: same-kind events at one site (GET /v1/notifications). */
export type ApiNotificationGroup = {
  key: string
  type: string
  category?: string
  severity: "info" | "warning" | "critical"
  count: number
  latest_at: string
  unread: boolean
  site?: { id: string; name: string } | null
  /** Sent only when the group covers a single phone. */
  subject?: { device_id?: string; name?: string; retired?: boolean } | null
  expires_at?: string
}

export type ApiNotifications = {
  generated_at: string
  unread: number
  truncated: boolean
  groups: ApiNotificationGroup[]
}

export async function fetchNotifications(base: string, scope: "active" | "resolved", signal?: AbortSignal): Promise<ApiNotifications> {
  const res = await fetch(base + "/v1/notifications?scope=" + scope, { signal, credentials: "include", headers: { Accept: "application/json" } })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiNotifications
  if (!Array.isArray(body.groups)) throw new Error("Malformed response")
  return body
}

/** `latest_at` and `generated_at` go back exactly as sent: trimming them leaves the group unread. */
export async function markNotificationsRead(base: string, body: { groups: { key: string; up_to: string }[] } | { all_up_to: string }): Promise<void> {
  const res = await fetch(base + "/v1/notifications/read", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(body),
    // The click also navigates away; the write must still arrive.
    keepalive: true,
  })
  if (!res.ok) throw await readApiError(res)
}

export type ApiAuditEvent = {
  id: string
  device_id?: string
  actor_type: string
  actor_identifier: string
  action: string
  details: Record<string, unknown>
  occurred_at: string
  /** Absent once the account or phone is gone. */
  actor_name?: string
  targets?: ApiAuditTarget[]
}

/** What an event acted on; no name means it has been deleted. */
export type ApiAuditTarget = { type: 'device' | 'group' | 'operator' | 'admin'; id: string; name?: string }

/** `to` is exclusive; times are RFC 3339. */
export type ApiAuditFilter = { actor?: string; target?: string; from?: string; to?: string }

export type ApiAuditPage = {
  events: ApiAuditEvent[]
  next_page_token: string
}

export async function fetchAuditEvents(
  base: string,
  opts: ApiAuditFilter & { pageToken?: string; signal?: AbortSignal } = {},
): Promise<ApiAuditPage> {
  const q = new URLSearchParams()
  q.set("page_size", "100")
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  for (const key of ["actor", "target", "from", "to"] as const) if (opts[key]) q.set(key, opts[key])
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
/* ── Device commands (ADR 0028) ─────────────────────────────────────── */

export type ApiCommandType = "lock" | "reboot" | "ring" | "message" | "wipe" | "reset_password" | "install_app" | "uninstall_app" | "clear_app_data" | "push_file" | "remote_session" | "resume_kiosk"

/** A /v1/devices/{id}/commands row. Field names match the server DTO exactly. */
export type ApiCommand = {
  id: string
  device_id: string
  type: ApiCommandType | string
  payload: Record<string, unknown>
  status: string
  idempotency_key: string
  created_at: string
  expires_at: string
  sent_at?: string
  acknowledged_at?: string
  finished_at?: string
  cancelled_at?: string
  failure_reason?: string
  created_by_type: string
  created_by: string
}

export type ApiCommandsPage = {
  commands: ApiCommand[]
  next_page_token: string
}

export type ApiRequestOptions = {
  signal?: AbortSignal
  /** "include" only where the server allows credentials for this origin (ADR 0022). */
  credentials?: RequestCredentials
}

export async function fetchDeviceCommands(
  base: string,
  deviceId: string,
  opts: ApiRequestOptions & { pageSize?: number; pageToken?: string } = {},
): Promise<ApiCommandsPage> {
  const q = new URLSearchParams()
  q.set("page_size", String(opts.pageSize ?? 20))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(deviceId) + "/commands?" + q.toString(), {
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiCommandsPage
  if (!Array.isArray(body.commands)) throw new Error("Malformed response")
  return body
}

/**
 * Queues one command. The server requires the Idempotency-Key and scopes it to
 * (tenant, device): a retry with the same key and the same type/payload answers 200 with
 * the original row instead of writing a second one. A 201 means this call created it.
 */
export type ApiCommandInput = {
  type: ApiCommandType
  text?: string
  confirm?: string
  /** wipe only: auto-retire device once wipe is acknowledged succeeded. */
  retireOnWipe?: boolean
  releaseId?: string
  // install_app by lane, uninstall_app, and push_file (T7/T9).
  package?: string
  channel?: string
  name?: string
  sha256?: string
  sizeBytes?: number
  url?: string
  /** reset_password only: the new screen-lock PIN/password (write-only, ADR 0054). */
  password?: string
}

export async function dispatchDeviceCommand(
  base: string,
  deviceId: string,
  input: ApiCommandInput,
  idempotencyKey: string,
  opts: ApiRequestOptions = {},
): Promise<{ command: ApiCommand; replayed: boolean }> {
  const body: Record<string, string | number | boolean> = { type: input.type }
  if (input.type === "message") body.text = input.text ?? ""
  if (input.type === "wipe") {
    body.confirm = input.confirm ?? ""
    if (input.retireOnWipe) body.retire_on_wipe = true
  }
  if (input.type === "reset_password") body.password = input.password ?? ""
  if (input.type === "install_app") {
    if (input.releaseId) body.release_id = input.releaseId
    else if (input.package) { body.package = input.package; body.channel = input.channel ?? "stable" }
  }
  if (input.type === "uninstall_app" || input.type === "clear_app_data") body.package = input.package ?? ""
  if (input.type === "push_file") {
    body.name = input.name ?? ""
    body.sha256 = input.sha256 ?? ""
    body.size_bytes = input.sizeBytes ?? 0
    body.url = input.url ?? ""
  }
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(deviceId) + "/commands", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
      // Fresh UUID per attempt; the caller reuses it when retrying the same payload.
      "Idempotency-Key": idempotencyKey,
    },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw await readApiError(res)
  return { command: (await res.json()) as ApiCommand, replayed: res.status === 200 }
}

/** The server's push_file cap (files.go MaxPushFileBytes). */
export const MAX_PUSH_FILE_BYTES = 100 * 1024 * 1024

/** POST /v1/files: stores one file; the answer is copied into the push_file command. No 6 s deadline: uploads are slow. */
export async function uploadPushFile(
  base: string,
  file: File,
  opts: ApiRequestOptions = {},
): Promise<{ sha256: string; size_bytes: number; url: string }> {
  const form = new FormData()
  form.set("file", file)
  const res = await fetch(base + "/v1/files", { method: "POST", credentials: opts.credentials ?? "omit", body: form })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { sha256: string; size_bytes: number; url: string }
}

/** POST /v1/commands/{id}/cancel: only a queued, unexpired command; 409 otherwise. */
export async function cancelDeviceCommand(base: string, commandId: string, opts: ApiRequestOptions = {}): Promise<ApiCommand> {
  const res = await fetch(base + "/v1/commands/" + encodeURIComponent(commandId) + "/cancel", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiCommand
}

export type ApiRemoteSession = {
  session_id: string
  command_id: string
  ws_path: string
  stop_path: string
  max_idle_seconds: number
}

export async function startRemoteSession(
  base: string,
  deviceId: string,
  opts: ApiRequestOptions & { maxIdleSeconds?: number } = {},
): Promise<ApiRemoteSession> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(deviceId) + "/remote-sessions", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(opts.maxIdleSeconds ? { max_idle_seconds: opts.maxIdleSeconds } : {}),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiRemoteSession
}

export async function stopRemoteSession(
  base: string,
  deviceId: string,
  sessionId: string,
  opts: ApiRequestOptions = {},
): Promise<void> {
  const res = await fetch(
    base + "/v1/devices/" + encodeURIComponent(deviceId) + "/remote-sessions/" + encodeURIComponent(sessionId) + "/stop",
    {
      method: "POST",
      signal: opts.signal,
      credentials: opts.credentials ?? "omit",
      keepalive: true,
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: "{}",
    },
  )
  if (!res.ok && res.status !== 404) throw await readApiError(res)
}

/* ── Enrollment tokens (ADR 0029) ───────────────────────────────────── */

export type ApiEnrollmentToken = {
  id: string
  group_id: string
  server_address: string
  /** Derived by the server: active | expired | exhausted | revoked. */
  status: string
  expires_at?: string
  max_uses?: number
  uses_count: number
  revoked_at?: string
  created_at: string
  /** Wi-Fi the setup wizard joins (Task 4); the password is never listed. */
  wifi_ssid?: string
  wifi_security?: "WPA" | "WEP" | "NONE"
  wifi_hidden?: boolean
}

/** The issue response is the only place the raw bearer token is ever sent. */
export type ApiIssuedEnrollmentToken = ApiEnrollmentToken & {
  token: string
  /** Agent Server CA pins the QR must carry (ADR 0042); absent when not configured. */
  server_spki_pins?: string[]
  /** Release APK download + signing-cert checksum for QR provisioning of a blank device. */
  agent_apk_url?: string
  agent_apk_signature_checksum?: string
  /** Echoed once, like the token, so the QR can carry it. */
  wifi_password?: string
}

export type ApiEnrollmentTokensPage = {
  tokens: ApiEnrollmentToken[]
  next_page_token: string
}

export async function fetchEnrollmentTokens(
  base: string,
  opts: ApiRequestOptions & { pageSize?: number; pageToken?: string } = {},
): Promise<ApiEnrollmentTokensPage> {
  const q = new URLSearchParams()
  q.set("page_size", String(opts.pageSize ?? 50))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  const res = await fetch(base + "/v1/enrollment-tokens?" + q.toString(), {
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiEnrollmentTokensPage
  if (!Array.isArray(body.tokens)) throw new Error("Malformed response")
  return body
}

export type ApiEnrollmentRejection = {
  id: string
  category: 'token' | 'device' | 'license' | string
  reason_code: string
  serial_number?: string
  occurred_at: string
  last_seen_at?: string
  attempt_count?: number
}

export type ApiEnrollmentBatchProgress = {
  token: ApiEnrollmentToken
  active_device_count: number
  devices: { id: string; serial_number?: string; last_seen_at?: string }[]
  next_page_token: string
  rejections?: ApiEnrollmentRejection[]
}

export async function fetchEnrollmentBatchProgress(base: string, id: string, pageToken?: string, signal?: AbortSignal): Promise<ApiEnrollmentBatchProgress> {
  const q = new URLSearchParams({ page_size: '50' })
  if (pageToken) q.set('page_token', pageToken)
  const res = await fetch(`${base}/v1/enrollment-tokens/${encodeURIComponent(id)}/progress?${q}`, { credentials: 'include', signal })
  if (!res.ok) throw await readApiError(res)
  return res.json()
}

export async function issueEnrollmentToken(
  base: string,
  input: {
    group_id: string; ttl_seconds?: number; max_uses?: number
    wifi_ssid?: string; wifi_password?: string; wifi_security?: "WPA" | "WEP" | "NONE"; wifi_hidden?: boolean
  },
  opts: ApiRequestOptions = {},
): Promise<ApiIssuedEnrollmentToken> {
  const res = await fetch(base + "/v1/enrollment-tokens", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(input),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiIssuedEnrollmentToken
}

export async function revokeEnrollmentToken(
  base: string,
  id: string,
  opts: ApiRequestOptions = {},
): Promise<ApiEnrollmentToken> {
  const res = await fetch(base + "/v1/enrollment-tokens/" + encodeURIComponent(id) + "/revoke", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiEnrollmentToken
}

export type ApiEnrollmentConfig = {
  ready_for_adb_script: boolean
  ready_for_blank_qr: boolean
  agent_public_url: string
  agent_apk_url: string
  agent_apk_version: string
  agent_apk_sha256: string
  has_spki_pins: boolean
  issues: ApiProvisioningIssue[]
}

export async function fetchEnrollmentConfig(
  base: string,
  opts: ApiRequestOptions = {},
): Promise<ApiEnrollmentConfig> {
  const res = await fetch(base + "/v1/enrollment/config", {
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiEnrollmentConfig
}

export type ApiAdbScriptPlatform = "windows" | "unix"

export type ApiAdbScriptDownload = {
  filename: string
  content: string
  tokenId: string
  tokenIds: string[]
  deviceCount: number
  expiresAt: string
}

export async function downloadAdbProvisioningScript(
  base: string,
  input: { group_id: string; platform: ApiAdbScriptPlatform; ttl_seconds?: number; device_count?: number; max_uses?: number },
  opts: ApiRequestOptions = {},
): Promise<ApiAdbScriptDownload> {
  const res = await fetch(base + "/v1/enrollment-scripts", {
    method: "POST",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { "Content-Type": "application/json", Accept: "text/plain, application/json" },
    body: JSON.stringify(input),
  })
  if (!res.ok) throw await readApiError(res)
  const content = await res.text()
  const cd = res.headers.get("Content-Disposition") ?? ""
  const match = /filename="([^"]+)"/.exec(cd)
  const fallbackName = input.platform === "windows" ? "cendoryx-provision.ps1" : "cendoryx-provision.sh"
  const rawCount = Number(res.headers.get("X-Cendoryx-Device-Count") ?? "")
  const tokenId = res.headers.get("X-Cendoryx-Token-Id") ?? ""
  const rawIds = (res.headers.get("X-Cendoryx-Token-Ids") ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean)
  const tokenIds = rawIds.length > 0 ? rawIds : (tokenId ? [tokenId] : [])
  return {
    filename: match ? match[1] : fallbackName,
    content,
    tokenId: tokenId || (tokenIds[0] ?? ""),
    tokenIds,
    deviceCount: Number.isFinite(rawCount) && rawCount > 0 ? rawCount : (input.device_count ?? 1),
    expiresAt: res.headers.get("X-Cendoryx-Expires-At") ?? "",
  }
}

export type ApiDeviceDetail = ApiDevice & {
  /** Set once an admin retired the device (migration 0038); only the detail read returns it. */
  retired_at?: string
}

export type ApiRetiredDevice = {
  device_id: string
  retired_at: string
  credentials_revoked: number
  shifts_closed: number
  commands_cancelled: number
  alerts_resolved: number
  /** ADR 0067: "pending" while the phone still has to lift its restrictions, "done" otherwise. */
  release_state: "pending" | "done" | string
}

/** DELETE /v1/devices/{id}: retire (owner/admin). The row and its history stay. */
export async function retireDevice(base: string, id: string, opts: ApiRequestOptions = {}): Promise<ApiRetiredDevice> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(id), {
    method: "DELETE",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiRetiredDevice
}

/** PATCH /v1/devices/{id}/group: move an active device to another group in the same site. */
export async function moveDeviceGroup(
  base: string,
  deviceId: string,
  groupId: string,
  opts: ApiRequestOptions = {},
): Promise<ApiDeviceDetail> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(deviceId) + "/group", {
    method: "PATCH",
    signal: opts.signal,
    credentials: opts.credentials ?? "omit",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify({ group_id: groupId }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiDeviceDetail
}

export async function fetchDevice(base: string, id: string, opts: ApiRequestOptions = {}): Promise<ApiDeviceDetail> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(id), {
    signal: opts.signal, credentials: opts.credentials ?? "omit", headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiDeviceDetail
}

export type ApiCertificates = {
  server_tls_not_after?: string
  device_ca_not_after?: string
  live_credentials?: number
  /** Certificates renew by themselves, so this counts the ones that did not. */
  expiring_soon?: number
  expiring_soon_days?: number
  expired?: number
}

export async function fetchCertificates(base: string, opts: ApiRequestOptions = {}): Promise<ApiCertificates> {
  const res = await fetch(base + "/v1/certificates", {
    signal: opts.signal, credentials: opts.credentials ?? "omit", headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiCertificates
}

export type KioskCategory = "camera" | "gallery" | "notes" | "calculator" | "clock" | "browser" | "files"

export type ApiKioskItem =
  | { type: "category"; category: KioskCategory }
  | { type: "package"; package: string }

export type ApiKioskModelOverride = {
  manufacturer: string
  model: string
  category: KioskCategory
  package: string
}

export type ApiKioskPrerequisite = {
  for_type: "package" | "category"
  package?: string
  category?: KioskCategory
  release_id: string
}

export type ApiKioskPlannedInstall = {
  device_id: string
  device_name: string
  package: string
  release_id: string
  version_name: string
  version_code: number
  sha256: string
  size_bytes: number
}

export type ApiKioskPreflightUnmetItem = {
  type: "category" | "package"
  category?: KioskCategory
  package?: string
  release_id?: string
  reason:
    | "no_inventory"
    | "stale_inventory"
    | "missing_category"
    | "missing_package"
    | "not_launchable"
    | "agent_unsupported"
    | "blocked_by_apps_rule"
    | "release_not_approved"
    | "release_not_launchable"
    | "incompatible_sdk"
    | "unknown_device_sdk"
    | "incompatible_abi"
    | "insufficient_storage"
    | "incompatible_version_downgrade"
}

export type ApiKioskPreflightUnmetDevice = {
  device_id: string
  device_name: string
  serial_number?: string
  manufacturer?: string
  model?: string
  agent_version?: string
  agent_version_code?: number
  connection_state: string
  inventory_reported_at?: string
  reason: string
  unmet_items: ApiKioskPreflightUnmetItem[]
}

export type ApiKioskPreflight = {
  ready: boolean
  publish_blocked_reason?: string
  target_device_count: number
  satisfied_count: number
  offline_cached_count: number
  pending_install_count?: number
  planned_installs?: ApiKioskPlannedInstall[]
  unmet_devices: ApiKioskPreflightUnmetDevice[]
}

export type ApiDeviceApp = {
  package: string
  version_name?: string
  version_code?: number
  system: boolean
  label?: string
  launchable?: boolean
  categories?: KioskCategory[]
  default_categories?: KioskCategory[]
}

export type ApiDeviceApps = { apps: ApiDeviceApp[]; count: number; reported_at?: string }

export async function fetchDeviceApps(base: string, id: string, opts: ApiRequestOptions = {}): Promise<ApiDeviceApps> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(id) + "/apps", {
    signal: opts.signal, credentials: opts.credentials ?? "omit", headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiDeviceApps
}

export type ApiDeviceLocation = {
  lat: number
  lng: number
  accuracy_m?: number
  occurred_at: string
}

/** The device's recorded fixes, newest first (T10). */
export async function fetchDeviceLocations(base: string, id: string, opts: ApiRequestOptions = {}): Promise<ApiDeviceLocation[]> {
  const res = await fetch(base + "/v1/devices/" + encodeURIComponent(id) + "/locations?page_size=200", {
    signal: opts.signal, credentials: opts.credentials ?? "omit", headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { device_id: string; locations: ApiDeviceLocation[] }
  if (!Array.isArray(body.locations)) throw new Error("Malformed response")
  return body.locations
}

export type ApiCommandSummary = {
  queued: number; sent: number; acknowledged: number; succeeded: number; failed: number; cancelled: number; expired: number; total: number
}

export async function fetchCommandSummary(base: string, opts: ApiRequestOptions = {}): Promise<ApiCommandSummary> {
  const res = await fetch(base + "/v1/commands/summary", {
    signal: opts.signal, credentials: opts.credentials ?? "omit", headers: { Accept: "application/json" },
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiCommandSummary
}
/** Short stable label for an opaque UUID: first 8 characters. */
export const shortId = (id: string | null | undefined) => (typeof id === 'string' ? id.slice(0, 8) : '')

/** One UTC day of custody usage (wave task 16B). */
export type ApiUsageDay = {
  date: string
  sessions: number
  total_seconds: number
  avg_seconds: number
}

export type ApiUsageReport = {
  from: string
  to: string
  /** The clock the days are counted in: the sites' zone, or UTC for a mixed-zone tenant. */
  time_zone?: string
  days: ApiUsageDay[]
}

export async function fetchUsageReport(
  base: string,
  opts: {
    from: string
    to: string
    signal?: AbortSignal
    credentials?: RequestCredentials
  },
): Promise<ApiUsageReport> {
  const q = new URLSearchParams({ from: opts.from, to: opts.to })
  const res = await fetchWithDeadline(base + "/v1/reports/usage?" + q.toString(), opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiUsageReport
  if (!Array.isArray(body.days)) throw new Error("Malformed response")
  return body
}

/** Phase-gate pilot metrics computed server-side across [from, to] (Task 26). */
export type ApiPilotReport = {
  from: string
  to: string
  time_zone?: string
  active_devices: number
  online_devices: number
  online_pct: number | null
  command_samples: number
  command_p95_seconds: number | null
  checkin_samples: number
  checkin_avg_seconds: number | null
  checkin_p95_seconds: number | null
  manual_resets: number
  manual_reset_status?: 'pending' | 'warn' | 'pass'
  unclassified_resets?: number
  remote_total: number
  remote_connected: number
  remote_success_pct: number | null
}

export type PilotReset = {
  id: string
  device_id: string
  occurred_at: string
  classification: 'agent_bug' | 'not_agent_bug' | 'unclassified'
  ticket_ref: string
}

const pilotResetPath = '/v1/reports/pilot/resets'

export async function fetchPilotResets(base: string, from: string, to: string, signal: AbortSignal): Promise<PilotReset[]> {
  const res = await fetchWithDeadline(base + pilotResetPath + '?' + new URLSearchParams({ from, to }), signal, 'include')
  if (!res.ok) throw await readApiError(res)
  return res.json() as Promise<PilotReset[]>
}

export async function savePilotReset(base: string, { id, ...item }: PilotReset): Promise<void> {
  const res = await fetchWithDeadlineInit(base + pilotResetPath + '/' + encodeURIComponent(id), {
    method: 'PUT', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(item),
  })
  if (!res.ok) throw await readApiError(res)
}

export async function reviewPilotResets(base: string, from: string, to: string): Promise<void> {
  const res = await fetchWithDeadlineInit(base + pilotResetPath + '/review?' + new URLSearchParams({ from, to }), {
    method: 'PUT', credentials: 'include',
  })
  if (!res.ok) throw await readApiError(res)
}

export async function fetchPilotReport(
  base: string,
  opts: {
    from: string
    to: string
    signal?: AbortSignal
    credentials?: RequestCredentials
  },
): Promise<ApiPilotReport> {
  const q = new URLSearchParams({ from: opts.from, to: opts.to })
  const res = await fetchWithDeadline(base + "/v1/reports/pilot?" + q.toString(), opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiPilotReport
  if (typeof body.active_devices !== "number" || typeof body.manual_resets !== "number") {
    throw new Error("Malformed response")
  }
  return body
}

/** One operator as the API carries it (pin_verifier never crosses the wire, ADR 0047). */
export type ApiOperator = {
  id: string
  tenant_id: string
  site_id: string
  employee_id: string
  name: string
  department?: string
  preferred_language?: string
  active: boolean
  created_at: string
}

export type ApiOperatorsPage = {
  operators: ApiOperator[]
  next_page_token: string
}

export async function fetchOperators(
  base: string,
  opts: { siteId?: string; signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiOperatorsPage> {
  const q = new URLSearchParams()
  if (opts.siteId) q.set("site_id", opts.siteId)
  const res = await fetchWithDeadline(base + "/v1/operators" + (q.toString() ? "?" + q.toString() : ""), opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiOperatorsPage
  if (!Array.isArray(body.operators)) throw new Error("Malformed response")
  return body
}

export async function createOperator(
  base: string,
  body: { site_id: string; employee_id: string; name: string; department?: string; preferred_language?: string },
  credentials?: RequestCredentials,
): Promise<ApiOperator> {
  const res = await fetchWithDeadlineInit(base + "/v1/operators", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify(body),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiOperator
}

/** PATCH /v1/operators/{id}: only the fields given change (people.manage). */
export async function updateOperator(
  base: string,
  id: string,
  patch: { name?: string; department?: string; preferred_language?: string; active?: boolean },
  credentials?: RequestCredentials,
): Promise<ApiOperator> {
  const res = await fetchWithDeadlineInit(base + "/v1/operators/" + encodeURIComponent(id), {
    method: "PATCH",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify(patch),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiOperator
}

/** DELETE /v1/operators/{id}: 409 when the operator has custody history (deactivate instead). */
export async function deleteOperator(base: string, id: string, credentials?: RequestCredentials): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/operators/" + encodeURIComponent(id), {
    method: "DELETE",
    headers: { Accept: "application/json" },
    credentials: credentials ?? "omit",
  })
  if (!res.ok) throw await readApiError(res)
}

/**
 * Same 6 s deadline as the other custody-surface reads, for a write with no caller signal
 * (form submissions are one-shot).
 */
async function fetchWithDeadlineInit(url: string, init: RequestInit): Promise<Response> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), CUSTODY_TIMEOUT_MS)
  try {
    return await fetch(url, { ...init, signal: controller.signal })
  } finally {
    clearTimeout(timer)
  }
}

/* ── Policies (ADR 0029): the admin API the dashboard drives ───────────────────────── */

export type ApiPolicy = {
  id: string
  group_id: string
  name: string
  revision: number
  published_version?: number
  has_draft: boolean
  created_at: string
  updated_at: string
}

export type ApiPolicyVersion = {
  id: string
  version_number: number
  state: string
  rules: Record<string, unknown>
  published_at?: string
  created_at: string
}

export type ApiPolicyDetail = ApiPolicy & { versions: ApiPolicyVersion[] }

export type ManagedConfigField = {
  key: string; title: string; type: 'bool' | 'integer' | 'string' | 'choice' | 'multi_select' | 'bundle' | 'bundle_array'
  choices?: string[]; children?: ManagedConfigField[]
}
export type ManagedConfigSchema = { package: string; schema_revision: string; fields: ManagedConfigField[] }
export type ManagedConfigRule = { package: string; schema_device_id: string; schema_revision: string; restrictions: Record<string, unknown> }

export async function fetchManagedConfigSchemas(base: string, policy: string, device: string, signal: AbortSignal): Promise<ManagedConfigSchema[]> {
  const schemas: ManagedConfigSchema[] = []
  let token = ''
  do {
    const q = new URLSearchParams({ device_id: device, page_token: token })
    const res = await fetch(`${base}/v1/policies/${encodeURIComponent(policy)}/managed-config/schemas?${q}`, { signal, credentials: 'include' })
    if (!res.ok) throw await readApiError(res)
    const page = await res.json() as { schemas: ManagedConfigSchema[]; next_page_token: string }
    schemas.push(...page.schemas)
    token = page.next_page_token
  } while (token && schemas.length < 32)
  return schemas
}

export async function fetchPolicies(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials; pageToken?: string } = {},
): Promise<{ policies: ApiPolicy[]; next_page_token: string }> {
  const query = new URLSearchParams({ page_size: '100' })
  if (opts.pageToken) query.set('page_token', opts.pageToken)
  const res = await fetchWithDeadline(base + '/v1/policies?' + query, opts.signal, opts.credentials ?? 'omit')
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { policies: ApiPolicy[]; next_page_token: string }
  if (!Array.isArray(body.policies)) throw new Error("Malformed response")
  return body
}

export async function fetchGroupPolicies(base: string, groupId: string, signal?: AbortSignal): Promise<ApiPolicy[]> {
  const matches = new Map<string, ApiPolicy>()
  const seen = new Set<string>()
  let pageToken = ''
  do {
    if (seen.has(pageToken)) throw new Error('Repeated policy page token')
    seen.add(pageToken)
    const page = await fetchPolicies(base, { pageToken, signal, credentials: 'include' })
    for (const policy of page.policies) if (policy.group_id === groupId) matches.set(policy.id, policy)
    pageToken = page.next_page_token
  } while (pageToken)
  return [...matches.values()]
}

export async function fetchPolicyDetail(
  base: string,
  id: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiPolicyDetail> {
  const res = await fetchWithDeadline(base + "/v1/policies/" + encodeURIComponent(id), opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiPolicyDetail
}

export async function savePolicyDraft(
  base: string,
  id: string,
  revision: number,
  rules: Record<string, unknown>,
  credentials?: RequestCredentials,
): Promise<ApiPolicyDetail> {
  const res = await fetchWithDeadlineInit(base + "/v1/policies/" + encodeURIComponent(id) + "/draft", {
    method: "PUT",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify({ revision, rules }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiPolicyDetail
}

export async function publishPolicy(
  base: string,
  id: string,
  revision: number,
  credentials?: RequestCredentials,
): Promise<ApiPolicyDetail> {
  const res = await fetchWithDeadlineInit(base + "/v1/policies/" + encodeURIComponent(id) + "/publish", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify({ revision }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiPolicyDetail
}

export async function preflightKioskPolicy(
  base: string,
  id: string,
  rules?: Record<string, unknown>,
  credentials?: RequestCredentials,
): Promise<ApiKioskPreflight> {
  const res = await fetchWithDeadlineInit(base + "/v1/policies/" + encodeURIComponent(id) + "/kiosk-preflight", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify(rules ? { rules } : {}),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiKioskPreflight
}

/* ── App catalog (Fase 2) ──────────────────────────────────────────────────────────── */

export type ApiAppRelease = {
  id: string
  package: string
  version_name: string
  version_code: number
  sha256: string
  size_bytes: number
  /** Rollout lane (ADR 0015): pilot or stable. */
  channel?: "pilot" | "stable" | string
  min_sdk?: number | null
  target_sdk?: number | null
  supported_abis?: string[]
  signing_cert_sha256?: string
  signature_scheme?: number | null
  has_launcher_activity?: boolean | null
  approved_for_kiosk?: boolean
  approved_by_admin_id?: string | null
  approved_at?: string | null
  created_at: string
}

export async function setApkReleaseKioskApproval(
  base: string,
  id: string,
  approved: boolean,
  credentials: RequestCredentials = "include",
): Promise<ApiAppRelease> {
  const res = await fetch(base + "/v1/apps/" + encodeURIComponent(id) + "/kiosk-approval", {
    method: "POST",
    credentials,
    headers: { Accept: "application/json", "Content-Type": "application/json" },
    body: JSON.stringify({ approved }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiAppRelease
}

export async function listApkReleases(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<{ releases: ApiAppRelease[]; next_page_token: string }> {
  const res = await fetchWithDeadline(base + "/v1/apps?page_size=100", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { releases: ApiAppRelease[]; next_page_token: string }
  if (!Array.isArray(body.releases)) throw new Error("Malformed response")
  return body
}

export function adminApkDownloadUrl(base: string, releaseId: string): string {
  return base + "/v1/apps/" + encodeURIComponent(releaseId) + "/apk"
}

export type ApiKioskLayout = {
  mode?: "multi" | "single"
  columns?: 2 | 3 | 4
  tile?: "m" | "l"
  wallpaper?: "paper" | "graphite" | "blueprint"
  header_title?: string
  show_logo?: boolean
  strip?: {
    operator?: boolean
    battery?: boolean
    wifi?: boolean
    clock?: boolean
    end_shift?: boolean
  }
}

export type ApiKioskProfile = {
  group_id: string
  group_name: string
  site_id?: string
  device_count: number
  policy_id: string
  policy_name?: string
  revision: number
  published_version?: number | null
  has_draft: boolean
  allowlist: string[]
  items?: ApiKioskItem[]
  model_overrides?: ApiKioskModelOverride[]
  prerequisites?: ApiKioskPrerequisite[]
  layout?: ApiKioskLayout
  updated_at: string
}

export async function fetchKioskProfiles(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiKioskProfile[]> {
  const res = await fetchWithDeadline(base + "/v1/kiosk-profiles", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { profiles: ApiKioskProfile[] }
  if (!Array.isArray(body.profiles)) throw new Error("Malformed response")
  return body.profiles
}

/**
 * Uploads one APK. A build is tens of megabytes, so this deliberately bypasses the 6 s
 * JSON deadline; the browser reports progress only through the request lifetime.
 */
export async function uploadApk(
  base: string,
  file: File,
  fields: { package: string; versionName: string; versionCode: number; channel?: string },
  credentials: RequestCredentials = "include",
): Promise<ApiAppRelease> {
  const form = new FormData()
  form.set("package", fields.package)
  form.set("version_name", fields.versionName)
  form.set("version_code", String(fields.versionCode))
  if (fields.channel) form.set("channel", fields.channel)
  form.set("apk", file)
  const res = await fetch(base + "/v1/apps", { method: "POST", credentials, body: form })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiAppRelease
}

/* ── Local basemap package (revisi pilot Task 6) ──────────────────────────────────── */

/** What GET /v1/maps/config reports: a state, never an error, plus the local routes. */
export type ApiMapConfig = {
  state: "ready" | "missing" | "invalid" | "verifying" | string
  reason?: string
  version?: string
  attribution?: string
  license?: string
  min_zoom?: number
  max_zoom?: number
  bounds?: [number, number, number, number]
  center?: [number, number]
  center_zoom?: number
  has_buildings?: boolean
  /** Bytes hashed so far / archive size while state is "verifying". */
  progress_bytes?: number
  total_bytes?: number
  tiles_url?: string
  style_url?: string
  glyphs_url?: string
}

export async function fetchMapConfig(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiMapConfig> {
  const res = await fetchWithDeadline(base + "/v1/maps/config", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiMapConfig
  if (typeof body.state !== "string") throw new Error("Malformed response")
  return body
}

export async function reverifyMapConfig(
  base: string,
  opts: { credentials?: RequestCredentials } = {},
): Promise<ApiMapConfig> {
  const res = await fetchWithDeadlineInit(base + "/v1/maps/reverify", {
    method: "POST",
    credentials: opts.credentials ?? "omit",
  })
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiMapConfig
  if (typeof body.state !== "string") throw new Error("Malformed response")
  return body
}

/* ── Overview (dashboard landing): real, tenant-scoped counts ──────────────────────── */

export type ApiOverview = {
  devices_total: number
  devices_online: number
  devices_offline: number
  alerts_open: number
  alerts_acknowledged: number
  shifts_active: number
  app_releases: number
  /** Locations that have phones; `attention` counts phones with an open alert. */
  sites: { id: string; total: number; online: number; attention: number }[]
}

export async function fetchOverview(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiOverview> {
  const res = await fetchWithDeadline(base + "/v1/overview", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiOverview
  if (typeof body.devices_total !== "number") throw new Error("Malformed response")
  return body
}

export type ApiLicensePackage = {
  package_id: string
  kind: "base" | "seats" | "edition" | "trial" | string
  seats: number
  edition: string
  term: string
  issued_at: string
  expires_at?: string
  maintenance_until?: string
  status: "active" | "expired" | string
  days_left?: number
  counted: boolean
}

export type ApiLicenseAggregate = {
  seats_total: number
  edition: string
  state: string
  expires_at?: string
  maintenance_until?: string
  over_capacity: boolean
}

export type ApiLicenseConversionNotice = {
  previous_expires_at?: string
  grace_forfeited_until?: string
  acknowledged: boolean
}

export type ApiLicenseReminder = {
  id: string
  kind: "expiring" | "expired" | "voided" | "trial_superseded" | string
  severity: "info" | "warning" | "danger" | string
  package_id: string
  package_kind?: string
  seats?: number
  edition?: string
  expires_at?: string
  days_left?: number
  threshold_days?: number
  sequence?: number
}

/** License state for the dashboard card (roadmap Fase 3, ADR 0008, ADR 0066). Read-only: activation is the CLI's job. */
export type ApiLicense = {
  configured: boolean
  override_ignored?: boolean
  legacy_v1?: boolean
  legacy_v2?: boolean
  state: "valid" | "grace" | "expired" | "revoked" | "invalid" | "unavailable" | "unlicensed" | "none" | string
  /** Phase 2 policy: new enrollments need a license (the dashboard stays writable). */
  strict_unlicensed?: boolean
  /** The server turns every mutation into 403 for this license (expired/revoked/invalid/over_capacity). */
  writes_blocked?: boolean
  over_capacity?: boolean
  error_reason?: string
  format_version?: number
  set_sequence?: number
  key_id?: string
  instance_id?: string
  edition?: string
  term?: string
  seats?: number
  devices_used: number
  /** Features this license edition leaves out. */
  locked_features?: string[]
  expires_at?: string
  maintenance_until?: string
  packages?: ApiLicensePackage[]
  aggregate?: ApiLicenseAggregate
  checkin_stale_days?: number
  checkin_never?: boolean
  conversion_notice?: ApiLicenseConversionNotice | null
  reminders?: ApiLicenseReminder[]
  managed?: boolean
  server_url?: string
  last_check_in?: string
  /** Time of the latest check-in attempt of any outcome (admin only, phase 1). */
  last_check_in_at?: string
  /** ok | pending_license | revoked | rejected | unreachable; empty before the first attempt. */
  last_result?: string
  /** Active background check-in interval in seconds (admin only, when connected). */
  check_in_interval_seconds?: number
  issued_at?: string
  /** Revocation timestamp and operator reason (admin only, when revoked). */
  revoked_at?: string
  revoked_reason?: string
  server_warning?: boolean
}

export type LicenseCheckNowResult = { result: string; at: string; message?: string }

/** Runs a synchronous signed check-in. 409 not_connected and 429 (Retry-After) arrive as ApiError. */
export async function checkLicenseNow(base: string): Promise<LicenseCheckNowResult> {
  const res = await fetch(base + '/v1/instance/license/check-now', { method: 'POST', credentials: 'include', signal: AbortSignal.timeout(30000) })
  if (!res.ok) {
    const err = await readApiError(res)
    const header = Number(res.headers.get('Retry-After'))
    throw header > 0 && err.retryAfterSeconds === undefined
      ? new ApiError(err.status, err.reason, header, err.code, undefined, undefined, err.requestId)
      : err
  }
  return (await res.json()) as LicenseCheckNowResult
}

export type LicenseUpdateAction = 'register' | 'activate' | 'switch' | 'import'

export type LicenseRegistrationRequest = {
  action: LicenseUpdateAction
  url?: string
  code?: string
  file?: unknown
  confirm_offline?: boolean
  /** SHA-256 fingerprint the MDM admin read from the central console out of band. */
  expected_authority_fingerprint?: string
}

/** Normalizes a pasted authority fingerprint, or "" when it is not 64 lowercase hex. */
export function normalizeAuthorityFingerprint(raw: string | null | undefined): string {
  const trimmed = String(raw ?? '').trim().toLowerCase()
  return /^[0-9a-f]{64}$/.test(trimmed) ? trimmed : ''
}

/** Display form of a fingerprint: grouped by 8 so a human can compare it out loud. */
export function formatAuthorityFingerprint(raw: string | null | undefined): string {
  const fp = normalizeAuthorityFingerprint(raw)
  return fp ? fp.replace(/(.{8})/g, '$1 ').trim() : ''
}

export async function updateLicense(
  base: string,
  body: LicenseRegistrationRequest,
) {
  const res = await fetch(base + '/v1/instance/license', { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: AbortSignal.timeout(20000) })
  if (!res.ok) throw await readApiError(res)
}

export async function ackLicenseNotice(base: string): Promise<void> {
  const res = await fetch(base + '/v1/license/notice-ack', {
    method: 'POST',
    credentials: 'include',
    signal: AbortSignal.timeout(15000),
  })
  if (!res.ok) throw await readApiError(res)
}

export async function fetchLicense(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiLicense> {
  const res = await fetchWithDeadline(base + "/v1/license", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as ApiLicense
  if (typeof body.state !== "string") throw new Error("Malformed response")
  return body
}

/* ── Tenant settings (T13) ─────────────────────────────────────────────────────────── */

export type ApiSettings = {
  /** null = use the deployment default (60 minutes). */
  offline_threshold_minutes: number | null
  /** null = deployment default; "" = channel disabled for this tenant. */
  alert_email_to: string | null
  alert_telegram_chat_id: string | null
  default_offline_threshold_minutes: number
  /** false = more than one company on this server: a null recipient sends nothing. */
  default_recipients_apply?: boolean
  updated_by?: string
  updated_at?: string
}

export async function fetchSettings(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiSettings> {
  const res = await fetchWithDeadline(base + "/v1/settings", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiSettings
}

export async function saveSettings(
  base: string,
  settings: Pick<ApiSettings, "offline_threshold_minutes" | "alert_email_to" | "alert_telegram_chat_id">,
  credentials?: RequestCredentials,
): Promise<ApiSettings> {
  const res = await fetchWithDeadlineInit(base + "/v1/settings", {
    method: "PUT",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify(settings),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiSettings
}

/* ── Instance settings (pilot plan Task 2): installation-wide, instance admin only ──── */

export type ApiInstanceSettings = {
  smtp_addr: string
  smtp_from: string
  smtp_user: string
  /** Secrets are write-only: the server only says whether one is stored. */
  smtp_password_set: boolean
  telegram_bot_token_set: boolean
  alert_email_to: string
  alert_telegram_chat_id: string
  session_hours: number
  login_max_attempts: number
  login_lock_seconds: number
  login_lock_max_seconds: number
  login_ip_burst: number
  login_ip_per_minute: number
  custody_retention_days: number
  /** false when the installation has no master key: secrets cannot be saved. */
  secrets_writable: boolean
  /* Network (pilot plan Task 3). Lists are comma-separated. */
  dashboard_url: string
  dashboard_internal_url: string
  agent_host: string
  agent_extra_hosts: string
  trusted_proxies: string
  enroll_per_token_per_minute: number
  enroll_global_per_minute: number
  /* Backup (pilot plan Task 9). */
  backup_enabled: boolean
  backup_time: string
  backup_dir: string
  backup_retention_count: number
  backup_passphrase_set: boolean
  /* Updates & agent rollout (pilot plan Task 16). */
  updates_window_enabled: boolean
  updates_window_time: string
  /* Central console task policy (Item 258, Task 9). */
  central_auto_approve_sync_license: boolean
  central_auto_approve_backup: boolean
  central_auto_approve_upgrade: boolean
  central_maintenance_window_enabled: boolean
  central_maintenance_window_start: string
  central_maintenance_window_end: string
  central_maintenance_window_timezone: string
  updates_channel: "stable" | "pilot" | string
  agent_update_channel: "stable" | "pilot" | string
  agent_update_rollout_percent: number
  agent_apk_ca_pem: string
  agent_apk_ca_set: boolean
}

/** Listeners and certificates (Task 3): read-only, fills the reverse proxy guide. */
export type ApiInstanceNetwork = {
  managed_pki: boolean
  dashboard_listen: string
  agent_listen?: string
  agent_public_url?: string
  server_spki_pins: string[]
  server_ca_not_after?: string
  leaf_not_after?: string
  leaf_hosts: string[]
  device_ca_not_after?: string
  server_ca_pem?: string
}

/** The provisioning agent APK (Task 4), instance admin only. */
export type ApiAgentAPK = {
  present: boolean
  package?: string
  version_code?: number
  version_name?: string
  sha256?: string
  size_bytes?: number
  signature_checksum?: string
  signature_scheme?: number
  uploaded_at?: string
  uploaded_by?: string
  download_url?: string
  catalog_release_id?: string
  catalog_note?: string
}

export async function fetchAgentAPK(base: string, opts: ApiRequestOptions = {}): Promise<ApiAgentAPK> {
  const res = await fetchWithDeadline(base + "/v1/instance/agent-apk", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiAgentAPK
}

/** Uploads the agent APK; channel "none" keeps it out of the update catalog. */
export async function uploadAgentAPK(base: string, file: File, channel: "none" | "pilot" | "stable", credentials?: RequestCredentials): Promise<ApiAgentAPK> {
  const form = new FormData()
  form.set("channel", channel)
  form.set("apk", file)
  const res = await fetch(base + "/v1/instance/agent-apk", { method: "POST", credentials: credentials ?? "omit", body: form })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiAgentAPK
}

export async function fetchInstanceNetwork(base: string, opts: ApiRequestOptions = {}): Promise<ApiInstanceNetwork> {
  const res = await fetchWithDeadline(base + "/v1/instance/network", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiInstanceNetwork
}

/** Only the fields present change; a secret sent as "" is cleared. */
export type ApiInstanceSettingsPatch = Partial<Omit<ApiInstanceSettings, "smtp_password_set" | "telegram_bot_token_set" | "backup_passphrase_set" | "secrets_writable" | "agent_apk_ca_set">> & {
  smtp_password?: string
  telegram_bot_token?: string
  backup_passphrase?: string
}

export type ApiBackupRun = {
  id: string
  trigger: string
  status: string
  started_at: string
  finished_at?: string
  destination: string
  file_name?: string
  size_bytes: number
  sha256?: string
  error_message?: string
  triggered_by?: string
}

export type ApiBackupsList = {
  runs: ApiBackupRun[]
  running: boolean
  default_dir: string
  /** Which restore steps fit this server, and what a backup taken now carries. */
  restore?: { install_kind: 'docker' | 'linux' | 'windows' | string; bootstrap_included: boolean; maps_included: boolean }
}

export type ApiInstanceHealth = {
  build?: { version: string; commit?: string; built_at?: string }
  identity?: { instance_id: string; key_fingerprint?: string; public_key?: string }
  database: { ok: boolean; latency_ms: number; error?: string }
  disk: { path: string; total_bytes: number; free_bytes: number; used_bytes: number; error?: string }
  certificates: {
    managed_pki: boolean
    server_ca_not_after?: string
    device_ca_not_after?: string
    leaf_not_after?: string
  }
  notifications: { queued: number; sending: number; failed: number; sent_24h: number }
  devices: { total: number; online: number; offline: number; never_seen: number }
  agent_versions: { version: string; version_code?: number; count: number }[]
  last_backup?: ApiBackupRun
  provisioning?: ApiEnrollmentConfig
  checked_at: string
}

export async function fetchInstanceBackups(base: string, opts: ApiRequestOptions = {}): Promise<ApiBackupsList> {
  const res = await fetchWithDeadline(base + "/v1/instance/backups", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiBackupsList
}

/** `run` is absent (202) while the backup is still going; follow it with fetchInstanceBackups. */
export async function runInstanceBackup(base: string, credentials?: RequestCredentials, signal?: AbortSignal): Promise<{ run?: ApiBackupRun }> {
  const res = await fetch(base + "/v1/instance/backups/run", {
    method: "POST",
    headers: { Accept: "application/json" },
    credentials: credentials ?? "omit",
    signal,
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { run?: ApiBackupRun }
}

export async function fetchInstanceHealth(base: string, opts: ApiRequestOptions = {}): Promise<ApiInstanceHealth> {
  const res = await fetchWithDeadline(base + "/v1/instance/health", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiInstanceHealth
}

export async function fetchInstanceSettings(base: string, opts: ApiRequestOptions = {}): Promise<ApiInstanceSettings> {
  const res = await fetchWithDeadline(base + "/v1/instance/settings", opts.signal, opts.credentials ?? "omit")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiInstanceSettings
}

/** One central-console task awaiting (or past) local approval. */
export type ApiCentralTask = {
  id: string
  installation_id: string
  action_type: "refresh_status" | "sync_license" | string
  params: unknown
  status: string
  proposed_at: string
  expires_at: string
  approved_by?: string
  approval_mode?: string
  decided_at?: string
  finished_at?: string
  result_summary?: string
  result_meta?: unknown
  error_message?: string
}

export async function fetchCentralTasks(base: string, credentials?: RequestCredentials): Promise<ApiCentralTask[]> {
  const res = await fetchWithDeadline(base + "/v1/instance/central-tasks", undefined, credentials ?? "include")
  if (!res.ok) throw await readApiError(res)
  const body = (await res.json()) as { tasks?: ApiCentralTask[] }
  return body.tasks ?? []
}

export async function approveCentralTask(base: string, id: string, credentials?: RequestCredentials): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/central-tasks/" + encodeURIComponent(id) + "/approve", {
    method: "POST",
    headers: { Accept: "application/json" },
    credentials: credentials ?? "include",
  })
  if (!res.ok) throw await readApiError(res)
}

export async function rejectCentralTask(base: string, id: string, reason: string, credentials?: RequestCredentials): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/central-tasks/" + encodeURIComponent(id) + "/reject", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "include",
    body: JSON.stringify({ reason }),
  })
  if (!res.ok) throw await readApiError(res)
}

export async function pollCentralTasks(base: string, credentials?: RequestCredentials): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/central-tasks/poll", {
    method: "POST",
    headers: { Accept: "application/json" },
    credentials: credentials ?? "include",
  })
  if (!res.ok) throw await readApiError(res)
}

export async function saveInstanceSettings(base: string, patch: ApiInstanceSettingsPatch, credentials?: RequestCredentials): Promise<ApiInstanceSettings> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/settings", {
    method: "PUT",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify(patch),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiInstanceSettings
}

/** Sends one message through the saved transport now; rejects with the relay's reason. */
export async function testInstanceNotification(base: string, channel: "email" | "telegram", destination: string, credentials?: RequestCredentials): Promise<void> {
  const res = await fetch(base + "/v1/instance/settings/test", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: credentials ?? "omit",
    body: JSON.stringify({ channel, destination }),
  })
  if (!res.ok) throw await readApiError(res)
}

/* ── Partner surface (row 7): the cross-tenant parent listing its tenants ────────────── */

export type ApiPartnerTenants = {
  partner: { id: string; name: string }
  tenants: { id: string; name: string }[]
}

export async function fetchPartnerTenants(
  base: string,
  key: string,
  signal?: AbortSignal,
): Promise<ApiPartnerTenants> {
  const res = await fetchWithDeadlineInit(base + "/v1/partner/tenants", {
    method: "GET",
    headers: { Accept: "application/json", Authorization: "Bearer " + key.trim() },
    signal,
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiPartnerTenants
}

/* ── Organization and admins (pilot plan Task 6) ──────────────────────── */

async function jsonWrite<T>(base: string, method: string, path: string, body?: unknown): Promise<T | null> {
  const res = await fetchWithDeadlineInit(base + path, {
    method,
    headers: body === undefined ? { Accept: "application/json" } : { "Content-Type": "application/json", Accept: "application/json" },
    credentials: "include",
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) throw await readApiError(res)
  if (res.status === 204) return null
  return (await res.json()) as T
}

export const createSite = (base: string, body: { name: string; time_zone: string; latitude?: number; longitude?: number; radius_m?: number }) =>
  jsonWrite<ApiSite>(base, "POST", "/v1/sites", body) as Promise<ApiSite>
export const updateSite = (base: string, id: string, patch: { name?: string; time_zone?: string; latitude?: number | null; longitude?: number | null; radius_m?: number | null }) =>
  jsonWrite<ApiSite>(base, "PATCH", "/v1/sites/" + encodeURIComponent(id), patch) as Promise<ApiSite>
export const deleteSite = (base: string, id: string) => jsonWrite<void>(base, "DELETE", "/v1/sites/" + encodeURIComponent(id)).then(() => undefined)

export type DeviceMode = "dedicated" | "shared_login" | "shared_anonymous"
export const createGroup = (base: string, body: { site_id: string; name: string; device_mode: DeviceMode }) =>
  jsonWrite<ApiGroup>(base, "POST", "/v1/groups", body) as Promise<ApiGroup>
export const updateGroup = (base: string, id: string, patch: { name?: string; device_mode?: DeviceMode }) =>
  jsonWrite<ApiGroup>(base, "PATCH", "/v1/groups/" + encodeURIComponent(id), patch) as Promise<ApiGroup>
export const deleteGroup = (base: string, id: string) => jsonWrite<void>(base, "DELETE", "/v1/groups/" + encodeURIComponent(id)).then(() => undefined)

export type AdminRole = "owner" | "admin" | "operator_manager" | "helpdesk" | "viewer"
export type ApiTenantAdmin = {
  id: string
  email: string
  display_name: string
  role: AdminRole
  active: boolean
  two_factor: boolean
  instance_admin: boolean
  locked: boolean
  created_at: string
}
/** reset_url is present only when the link could not be emailed: show it once. */
export type ApiResetLink = { reset_url?: string; emailed: boolean; email_error?: string }

export async function fetchAdmins(base: string, signal?: AbortSignal): Promise<ApiTenantAdmin[]> {
  const res = await fetchWithDeadline(base + "/v1/admins", signal, "include")
  if (!res.ok) throw await readApiError(res)
  return ((await res.json()) as { admins: ApiTenantAdmin[] }).admins
}
export const inviteAdmin = (base: string, body: { email: string; display_name: string; role: AdminRole }) =>
  jsonWrite<{ admin: ApiTenantAdmin } & ApiResetLink>(base, "POST", "/v1/admins", body) as Promise<{ admin: ApiTenantAdmin } & ApiResetLink>
export const updateAdmin = (base: string, id: string, patch: { role?: AdminRole; display_name?: string; active?: boolean }) =>
  jsonWrite<ApiTenantAdmin>(base, "PATCH", "/v1/admins/" + encodeURIComponent(id), patch) as Promise<ApiTenantAdmin>
export const resetAdminPassword = (base: string, id: string) =>
  jsonWrite<ApiResetLink>(base, "POST", "/v1/admins/" + encodeURIComponent(id) + "/password-reset") as Promise<ApiResetLink>
export const resetAdminTwoFactor = (base: string, id: string) =>
  jsonWrite<void>(base, "POST", "/v1/admins/" + encodeURIComponent(id) + "/2fa/reset").then(() => undefined)

/** Sets a password from a one-time link; no session involved. */
export async function setPasswordFromLink(base: string, token: string, password: string): Promise<{ email: string }> {
  const res = await fetchWithDeadlineInit(base + "/v1/auth/password-reset", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials: "omit",
    body: JSON.stringify({ token, password }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { email: string }
}

/* ── Instance updates & agent rollout (pilot plan Task 16) ────────────── */

export type ApiUpdaterHealth = {
  configured: boolean
  reachable: boolean
  version?: string
  product?: string
  mode?: string
  busy: boolean
  rollback_available?: boolean
  rollback_to_version?: string
  error?: string
}

export type ApiAvailableRelease = {
  id: string
  product: string
  version: string
  channel: "stable" | "pilot" | string
  min_from_version?: string
  release_notes?: string
  released_at: string
  signer_key_id: string
  eligible: boolean
  ineligible_reason?: string
  android_package?: string
  android_version_code?: number
  android_version_name?: string
}

export type ApiUpdateRun = {
  id: string
  product: string
  from_version: string
  to_version: string
  trigger: string
  status: string
  backup_path?: string
  rollback_reason?: string
  error_message?: string
  triggered_by?: string
  started_at: string
  finished_at?: string
  /** The updater migrated the database (or restored it): an automatic downgrade is unsafe. */
  migrations_applied?: boolean
  db_restored?: boolean
  /** Recorded by updater 0.6.0 (contract 1.5); older records have none of these. */
  step?: string
  reason_code?: string
  recovered?: boolean
  data_unchanged?: boolean
}

export type ApiInstanceUpdatesResponse = {
  current_version: string
  license_server_url?: string
  license_server_error?: string
  maintenance_until?: string
  license_term?: string
  license_edition?: string
  updater: ApiUpdaterHealth
  releases: ApiAvailableRelease[]
  history: ApiUpdateRun[]
  /* Contract 0.6.0 (KONTRAK.md 1.1). Absent from servers older than 0.6.0. */
  server_time?: string
  install_code?: string
  support?: { name?: string; phone?: string } | null
  offer?: ApiUpdateOffer | null
  supported?: boolean
  approval?: ApiUpdateApproval | null
  window?: { start_at: string; deadline_at: string; timezone: string }
  run?: { id: string; to_version: string; step?: string; step_at?: string; started_at: string } | null
  last_result?: ApiUpdateResult | null
}

export type ApiUpdateNoteItem = { title?: string; text?: string }

export type ApiUpdateOffer = {
  release_id: string
  version: string
  security: boolean
  notes: { id?: ApiUpdateNoteItem[]; en?: ApiUpdateNoteItem[] } | null
  size_bytes: number
  since?: string | null
  days: number
  level: "info" | "warn" | "danger" | string
  eligible: boolean
  reason_code?: string
}

export type ApiUpdateApproval = {
  id: string
  version: string
  source: "server" | "file" | string
  status: "scheduled" | "starting" | "started" | "cancelled" | "missed" | "blocked" | string
  start_at: string
  deadline_at: string
  timezone: string
  approved_by: string
  reason_code?: string
}

export type ApiUpdateResultFacts = {
  step?: string
  migrations_applied?: boolean
  db_restored?: boolean
  data_unchanged?: boolean
  recovered?: boolean
  backup_at?: string | null
  /** Where the disk was full: data | program | temp | database (K1 038eeae). */
  disk_folder?: string
}

export type ApiUpdateResult = {
  run_id: string
  kind: "ok" | "not_started" | "restored" | "check" | "help" | string
  from_version: string
  to_version: string
  finished_at?: string | null
  reason_code?: string
  facts?: ApiUpdateResultFacts
  report?: { status: "sent" | "pending" | "stopped" | string; sent_at?: string | null } | null
}

export type ApiUpdateCheck = {
  id: "disk" | "backup" | "license" | "connection" | "updater" | string
  status: "ready" | "blocked" | "not_needed" | string
  reason_code?: string
  values?: Record<string, unknown>
}

export type ApiOldBackup = { name: string; bytes: number; at: string }

export type ApiOldBackups = { deletable: ApiOldBackup[]; kept: ApiOldBackup[]; free_after_bytes: number }

export type ApiStagedBundle = { version: string; sha256: string; security?: boolean; notes?: unknown; has_android?: boolean }

export async function fetchInstanceUpdates(
  base: string,
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<ApiInstanceUpdatesResponse> {
  const res = await fetchWithDeadline(base + "/v1/instance/updates", opts.signal, opts.credentials ?? "include")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiInstanceUpdatesResponse
}

export async function applyInstanceUpdate(
  base: string,
  releaseId: string,
  credentials: RequestCredentials = "include",
): Promise<{ status: string; run?: ApiUpdateRun }> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/apply", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials,
    body: JSON.stringify({ release_id: releaseId }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { status: string; run?: ApiUpdateRun }
}

export async function uploadInstanceUpdateBundle(
  base: string,
  file: File,
  credentials: RequestCredentials = "include",
): Promise<{ status: string; run?: ApiUpdateRun }> {
  const fd = new FormData()
  fd.append("bundle", file)
  const res = await fetch(base + "/v1/instance/updates/upload", {
    method: "POST",
    credentials,
    body: fd,
    signal: AbortSignal.timeout(120_000),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { status: string; run?: ApiUpdateRun }
}

export async function rollbackInstanceUpdate(
  base: string,
  credentials: RequestCredentials = "include",
): Promise<{ status: string; run?: ApiUpdateRun }> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/rollback", {
    method: "POST",
    headers: { Accept: "application/json" },
    credentials,
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { status: string; run?: ApiUpdateRun }
}

/* ── Guided update (contract 0.6.0, KONTRAK.md 1.1-1.9) ───────────────── */

export async function fetchUpdateChecks(
  base: string,
  source: "server" | "file",
  opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {},
): Promise<{ items: ApiUpdateCheck[] }> {
  const res = await fetchWithDeadline(base + "/v1/instance/updates/checks?source=" + source, opts.signal, opts.credentials ?? "include")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { items: ApiUpdateCheck[] }
}

export async function approveUpdate(
  base: string,
  body: { version: string; release_id?: string; bundle_sha256?: string; when: "now" | "window"; accept: true },
  credentials: RequestCredentials = "include",
): Promise<{ approval: ApiUpdateApproval }> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/approval", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials,
    body: JSON.stringify(body),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { approval: ApiUpdateApproval }
}

export async function cancelUpdateApproval(base: string, credentials: RequestCredentials = "include"): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/approval", { method: "DELETE", headers: { Accept: "application/json" }, credentials })
  if (!res.ok) throw await readApiError(res)
}

export async function stageUpdateBundle(base: string, file: File, credentials: RequestCredentials = "include", signal?: AbortSignal): Promise<ApiStagedBundle> {
  const fd = new FormData()
  fd.append("bundle", file)
  const timeout = AbortSignal.timeout(600_000)
  const res = await fetch(base + "/v1/instance/updates/bundle", {
    method: "POST",
    credentials,
    headers: { Accept: "application/json" },
    body: fd,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiStagedBundle
}

export async function dropUpdateBundle(base: string, credentials: RequestCredentials = "include"): Promise<void> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/bundle", { method: "DELETE", headers: { Accept: "application/json" }, credentials })
  if (!res.ok && res.status !== 409) throw await readApiError(res)
}

export async function fetchOldBackups(base: string, opts: { signal?: AbortSignal; credentials?: RequestCredentials } = {}): Promise<ApiOldBackups> {
  const res = await fetchWithDeadline(base + "/v1/instance/updates/old-backups", opts.signal, opts.credentials ?? "include")
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as ApiOldBackups
}

export async function deleteOldBackups(base: string, names: string[], credentials: RequestCredentials = "include"): Promise<{ results: { name: string; deleted: boolean }[] }> {
  const res = await fetchWithDeadlineInit(base + "/v1/instance/updates/old-backups/delete", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    credentials,
    body: JSON.stringify({ names }),
  })
  if (!res.ok) throw await readApiError(res)
  return (await res.json()) as { results: { name: string; deleted: boolean }[] }
}

/** The failure report as plain text (contract 1.8); null when the server has none. */
export async function fetchUpdateReport(base: string, runId: string, credentials: RequestCredentials = "include"): Promise<string | null> {
  const res = await fetch(base + "/v1/instance/updates/reports/" + encodeURIComponent(runId), { credentials, headers: { Accept: "text/plain" } })
  if (res.status === 404) return null
  if (!res.ok) throw await readApiError(res)
  return await res.text()
}
