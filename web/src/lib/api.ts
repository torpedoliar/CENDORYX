/** Base URL of a running Cendoryx demo read API, or null when the mockup runs standalone. */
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


/**
 * An HTTP error that keeps its status, so a caller can tell "session required" (401)
 * apart from a transport failure without matching message text.
 */
export class ApiError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.name = "ApiError"
    this.status = status
  }
}

export async function fetchDevices(
  base: string,
  opts: { pageSize?: number; pageToken?: string; siteId?: string; groupId?: string; signal?: AbortSignal } = {},
): Promise<ApiDevicesPage> {
  const q = new URLSearchParams()
  if (opts.pageSize) q.set("page_size", String(opts.pageSize))
  if (opts.pageToken) q.set("page_token", opts.pageToken)
  if (opts.siteId) q.set("site_id", opts.siteId)
  if (opts.groupId) q.set("group_id", opts.groupId)
  const res = await fetch(base + "/v1/devices" + (q.toString() ? "?" + q.toString() : ""), {
    signal: opts.signal,
    headers: { Accept: "application/json" },
  })
  if (!res.ok) {
    let reason = "HTTP " + res.status
    try {
      const body = await res.json()
      if (body && typeof body.reason === "string") reason = body.reason
    } catch {
      // keep status-only reason
    }
    throw new ApiError(res.status, reason)
  }
  const body = (await res.json()) as ApiDevicesPage
  if (!Array.isArray(body.devices)) throw new Error("Malformed response")
  return body
}

/** Short stable label for an opaque UUID: first 8 characters. */
export const shortId = (id: string) => id.slice(0, 8)
