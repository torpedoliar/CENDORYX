import type { ApiMapConfig } from './api'

// Indonesia archipelago fallback when neither site coordinates nor package bounds/center exist.
export const DEFAULT_INDONESIA_CENTER: [number, number] = [118, -2.5]
export const DEFAULT_INDONESIA_ZOOM = 4
export const DEFAULT_MIN_ZOOM = 3
export const DEFAULT_MAX_ZOOM_ATTACHED = 14
export const DEFAULT_MAX_ZOOM_BASEMAP = 9
export const FIT_SITES_PADDING = { top: 76, bottom: 28, left: 76, right: 104 } as const
export const PIN_CLUSTER_RADIUS_X = 120
export const PIN_CLUSTER_RADIUS_Y = 58

export type PMTilesHeaderMeta = {
  minLon?: number
  minLat?: number
  maxLon?: number
  maxLat?: number
  centerLon?: number
  centerLat?: number
  centerZoom?: number
  minZoom?: number
  maxZoom?: number
}

export type SiteMapCameraPlan =
  | {
      kind: 'fit-sites'
      bounds: [number, number, number, number]
      minZoom: number
      maxZoom: number
      hasValidSites: true
    }
  | {
      kind: 'fit-package'
      bounds: [number, number, number, number]
      minZoom: number
      maxZoom: number
      hasValidSites: false
    }
  | {
      kind: 'center'
      center: [number, number]
      zoom: number
      minZoom: number
      maxZoom: number
      hasValidSites: false
    }

/**
 * Valid site coordinates must be finite numbers in WGS84 range and must not be
 * the sentinel/unset origin (0, 0). Equatorial points with a real longitude
 * (e.g. Pontianak at 0, 109.33) remain valid.
 */
export function hasValidSiteCoords(lat?: number | null, lng?: number | null): boolean {
  if (typeof lat !== 'number' || typeof lng !== 'number') return false
  if (!Number.isFinite(lat) || !Number.isFinite(lng)) return false
  if (lat < -90 || lat > 90 || lng < -180 || lng > 180) return false
  if (lat === 0 && lng === 0) return false
  return true
}

function isFiniteZoom(z: unknown): z is number {
  return typeof z === 'number' && Number.isFinite(z) && z >= 0 && z <= 24
}

/**
 * Accepts [minLng, minLat, maxLng, maxLat] only when non-degenerate and narrower
 * than a full-planet placeholder (like [-180, -85, 180, 85] in test fixtures).
 */
export function sanitizeBounds(raw: unknown): [number, number, number, number] | null {
  if (!Array.isArray(raw) || raw.length !== 4) return null
  const [minLng, minLat, maxLng, maxLat] = raw
  if (
    typeof minLng !== 'number' ||
    typeof minLat !== 'number' ||
    typeof maxLng !== 'number' ||
    typeof maxLat !== 'number'
  ) {
    return null
  }
  if (![minLng, minLat, maxLng, maxLat].every(Number.isFinite)) return null
  if (minLng < -180 || maxLng > 180 || minLng >= maxLng) return null
  if (minLat < -90 || maxLat > 90 || minLat >= maxLat) return null
  if (maxLng - minLng >= 350 && maxLat - minLat >= 160) return null
  return [minLng, minLat, maxLng, maxLat]
}

/**
 * Accepts [lng, lat] when finite, inside WGS84, non-(0, 0), and (when bounds
 * are known) contained within those bounds.
 */
export function sanitizeCenter(
  raw: unknown,
  bounds?: [number, number, number, number] | null,
): [number, number] | null {
  if (!Array.isArray(raw) || raw.length !== 2) return null
  const [lng, lat] = raw
  if (!hasValidSiteCoords(lat, lng)) return null
  const vLng = lng as number
  const vLat = lat as number
  if (bounds) {
    const [minLng, minLat, maxLng, maxLat] = bounds
    if (vLng < minLng || vLng > maxLng || vLat < minLat || vLat > maxLat) return null
  }
  return [vLng, vLat]
}

/**
 * Picks the camera target and zoom constraints for SiteMap.
 * - Sites with valid coordinates: fit to those sites, enforcing package minZoom.
 * - No valid sites: center/fit on manifest or PMTiles header coverage if valid,
 *   otherwise fall back to Indonesia (-2.5, 118, zoom 4).
 */
export function selectSiteMapCamera(opts: {
  sites: readonly { lat?: number | null; lng?: number | null }[]
  attached: boolean
  config?: ApiMapConfig | null
  header?: PMTilesHeaderMeta | null
}): SiteMapCameraPlan {
  const { sites, attached, config, header } = opts
  const valid = sites.filter((s): s is { lat: number; lng: number } => hasValidSiteCoords(s.lat, s.lng))

  const configMin = attached && isFiniteZoom(config?.min_zoom) && config!.min_zoom! > 0 ? config!.min_zoom! : 0
  const headerMin = attached && isFiniteZoom(header?.minZoom) && header!.minZoom! > 0 ? header!.minZoom! : 0
  const minZoom = Math.max(DEFAULT_MIN_ZOOM, configMin, headerMin)

  const pkgMax = attached
    ? isFiniteZoom(config?.max_zoom) && config!.max_zoom! > 0
      ? config!.max_zoom!
      : isFiniteZoom(header?.maxZoom) && header!.maxZoom! > 0
        ? header!.maxZoom!
        : DEFAULT_MAX_ZOOM_ATTACHED
    : DEFAULT_MAX_ZOOM_BASEMAP
  const maxZoom = Math.max(
    minZoom,
    Math.min(attached ? DEFAULT_MAX_ZOOM_ATTACHED : DEFAULT_MAX_ZOOM_BASEMAP, pkgMax),
  )

  if (valid.length > 0) {
    let minLng = Infinity
    let minLat = Infinity
    let maxLng = -Infinity
    let maxLat = -Infinity
    for (const s of valid) {
      if (s.lng < minLng) minLng = s.lng
      if (s.lat < minLat) minLat = s.lat
      if (s.lng > maxLng) maxLng = s.lng
      if (s.lat > maxLat) maxLat = s.lat
    }
    return {
      kind: 'fit-sites',
      bounds: [minLng, minLat, maxLng, maxLat],
      minZoom,
      maxZoom,
      hasValidSites: true,
    }
  }

  if (attached) {
    const configBounds = sanitizeBounds(config?.bounds)
    const headerBounds = header
      ? sanitizeBounds([header.minLon, header.minLat, header.maxLon, header.maxLat])
      : null
    const bounds = configBounds ?? headerBounds

    const configCenter = sanitizeCenter(config?.center, configBounds ?? bounds)
    const headerCenter = header
      ? sanitizeCenter([header.centerLon, header.centerLat], headerBounds ?? bounds)
      : null
    const center = configCenter ?? headerCenter
    const rawCenterZoom = configCenter ? config?.center_zoom : headerCenter ? header?.centerZoom : undefined
    const centerZoom = isFiniteZoom(rawCenterZoom) && rawCenterZoom > 0 ? rawCenterZoom : null

    if (center && centerZoom != null) {
      return {
        kind: 'center',
        center,
        zoom: Math.min(maxZoom, Math.max(minZoom, centerZoom)),
        minZoom,
        maxZoom,
        hasValidSites: false,
      }
    }
    if (bounds) {
      return {
        kind: 'fit-package',
        bounds,
        minZoom,
        maxZoom,
        hasValidSites: false,
      }
    }
    if (center) {
      return {
        kind: 'center',
        center,
        zoom: Math.min(maxZoom, Math.max(DEFAULT_INDONESIA_ZOOM, minZoom)),
        minZoom,
        maxZoom,
        hasValidSites: false,
      }
    }
  }

  return {
    kind: 'center',
    center: DEFAULT_INDONESIA_CENTER,
    zoom: Math.min(maxZoom, Math.max(DEFAULT_INDONESIA_ZOOM, minZoom)),
    minZoom,
    maxZoom,
    hasValidSites: false,
  }
}

/**
 * Greedy elliptical clustering matched to SitePin dimensions (~130x57 px, bottom-anchored):
 * pins whose cards would visually overlap share one cluster, while distinct islands on
 * an archipelago fit-bounds view (e.g. Balikpapan & Makassar) stay separate.
 */
export function clusterProjectedSites<T>(
  projected: readonly { site: T; x: number; y: number }[],
): T[][] {
  const clusters: T[][] = []
  const centers: { x: number; y: number }[] = []
  for (const item of projected) {
    const idx = centers.findIndex(
      (c) =>
        Math.hypot(
          (c.x - item.x) / PIN_CLUSTER_RADIUS_X,
          (c.y - item.y) / PIN_CLUSTER_RADIUS_Y,
        ) < 1,
    )
    if (idx >= 0) {
      clusters[idx].push(item.site)
    } else {
      clusters.push([item.site])
      centers.push({ x: item.x, y: item.y })
    }
  }
  return clusters
}
