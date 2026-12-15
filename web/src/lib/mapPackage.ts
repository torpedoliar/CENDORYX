import { addProtocol, removeProtocol, type StyleSpecification } from 'maplibre-gl'
import type { ApiMapConfig } from './api'

/**
 * The same-origin basemap package plumbing, shared by every map in the dashboard
 * (SiteMap on the Overview, LocationMap on the device page). One implementation of the
 * browser-side URL allowlist, the style fetch and the PMTiles protocol, so the two maps
 * cannot drift apart in what they trust.
 */

/**
 * isAllowedAssetURL is the browser-side allowlist for every asset a package style can
 * point at. The server already validates the style, but the dashboard must not trust it
 * blindly: a style that slipped through (or was replaced on disk) must never make the page
 * fetch another origin. The reference is parsed, never substring-matched.
 *
 * Allowed: an absolute local route under /v1/maps/, pmtiles:///v1/maps/... (empty host), or
 * a relative same-origin path. Everything else is refused: other schemes, a host (including
 * protocol-relative //host), userinfo, a query, a fragment, and any path outside /v1/maps/.
 */
export function isAllowedAssetURL(ref: string): boolean {
  const trimmed = ref.trim()
  if (!trimmed || /[\s\\]/.test(trimmed)) return false
  // A protocol-relative reference ("//host/x") names a foreign host.
  if (trimmed.startsWith('//')) return false
  // An absolute-URL form (scheme://...) is only acceptable for the pmtiles scheme, and only
  // with an empty host: "pmtiles:///v1/maps/..." carries the local route in the path.
  const abs = /^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/(.*)$/.exec(trimmed)
  if (abs) {
    const scheme = abs[1].toLowerCase()
    const rest = abs[2]
    if (scheme === 'pmtiles') {
      // rest must start with "/" so the host part is empty; then the path must be local.
      if (!rest.startsWith('/') || rest.startsWith('//')) return false
      // Normalise "." and ".." segments before the prefix check, exactly like the plain
      // path branch: "pmtiles:///v1/maps/../devices/x" must not pass as a map route.
      return localRoutePath(rest.split(/[?#]/)[0])
    }
    return false
  }
  // Anything with a scheme but no "//" (data:, javascript:, blob:) is refused.
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) return false
  // A path (relative or absolute): resolve against a dummy base only to normalise it, then
  // require it to stay under /v1/maps/. Query strings and fragments are refused.
  if (/[?#]/.test(trimmed)) return false
  let p: string
  try { p = new URL(trimmed, 'https://local.invalid/').pathname } catch { return false }
  return localRoutePath(p)
}

/**
 * localRoutePath accepts only a normalised path inside /v1/maps/. Segments are resolved
 * with posix rules first, so ".." can never be smuggled past the prefix check; a path that
 * escapes the route (or collapses to it) is refused.
 */
export function localRoutePath(rawPath: string): boolean {
  if (!rawPath.startsWith('/')) return false
  const segs: string[] = []
  for (const seg of rawPath.split('/')) {
    if (seg === '' || seg === '.') continue
    if (seg === '..') return false // any upward segment is refused outright
    segs.push(seg)
  }
  // At least one segment beyond /v1/maps: the route itself is not an asset.
  return segs.length >= 3 && segs[0] === 'v1' && segs[1] === 'maps'
}

/** assetRefs lists every URL-ish reference a MapLibre style can fetch. */
export function assetRefs(style: StyleSpecification): string[] {
  const refs: string[] = []
  const sources = (style.sources ?? {}) as Record<string, Record<string, unknown>>
  for (const source of Object.values(sources)) {
    if (typeof source.url === 'string') refs.push(source.url)
    if (Array.isArray(source.tiles)) for (const t of source.tiles) if (typeof t === 'string') refs.push(t)
    if (typeof source.data === 'string') refs.push(source.data)
  }
  if (typeof (style as { glyphs?: unknown }).glyphs === 'string') refs.push((style as { glyphs: string }).glyphs)
  const sprite = (style as { sprite?: unknown }).sprite
  if (typeof sprite === 'string') refs.push(sprite)
  if (Array.isArray(sprite)) for (const s of sprite) if (s && typeof (s as { url?: unknown }).url === 'string') refs.push((s as { url: string }).url)
  return refs
}

/** styleIsLocalOnly refuses the whole style when any asset reference is not local. */
export function styleIsLocalOnly(style: StyleSpecification): boolean {
  return assetRefs(style).every(isAllowedAssetURL)
}

/** The subset of the map's API the package attach needs; both maps satisfy it. */
type ProtocolMap = { on: (event: string, cb: (e: never) => void) => unknown; off: (event: string, cb: (e: never) => void) => unknown }

export type PackageHandle = {
  /** Remove the error listener and the global protocol. Call on unmount. */
  dispose: () => void
}

/**
 * attachPackage fetches the verified style, validates every asset reference against the
 * allowlist, registers the same-origin PMTiles protocol with the session cookie, and hands
 * the style to onStyle. It never attaches a style that failed validation.
 *
 * onFailure runs when the style cannot be read, validated or the archive is unreadable;
 * the caller is then expected to show its fallback (the plain basemap, or the list).
 */
export async function attachPackage(opts: {
  base: string
  config: ApiMapConfig
  map: ProtocolMap
  signal: AbortSignal
  onStyle: (style: StyleSpecification) => void
  onFailure: () => void
}): Promise<PackageHandle> {
  const { base, config, map, signal, onStyle, onFailure } = opts
  const stylePath = config.style_url ?? '/v1/maps/style.json'
  const tilesPath = config.tiles_url ?? '/v1/maps/tiles.pmtiles'
  if (!isAllowedAssetURL(stylePath) || !isAllowedAssetURL(tilesPath)) {
    onFailure()
    return { dispose: () => {} }
  }
  const styleRes = await fetch(base + stylePath, { credentials: 'include', signal, redirect: 'error' })
  if (!styleRes.ok) throw new Error('style unavailable')
  const serverStyle = (await styleRes.json()) as StyleSpecification
  if (signal.aborted) return { dispose: () => {} }
  if (!styleIsLocalOnly(serverStyle)) {
    onFailure()
    return { dispose: () => {} }
  }
  const { Protocol, PMTiles, FetchSource } = await import('pmtiles')
  const tiles = new PMTiles(new FetchSource(base + tilesPath, new Headers(), 'include'))
  const protocol = new Protocol()
  protocol.add(tiles)
  addProtocol('pmtiles', protocol.tile)
  const dispose = () => {
    map.off('error', onMapError as never)
    try { removeProtocol('pmtiles') } catch { /* not registered */ }
  }
  // A tile-read failure falls back; unrelated MapLibre warnings (glyph 404s, style nits)
  // must not tear the map down, so only basemap-scoped or unscoped tile errors count.
  const onMapError = (e: { sourceId?: string }) => {
    if (signal.aborted) return
    if (e.sourceId && e.sourceId !== 'basemap') return
    dispose()
    onFailure()
  }
  map.on('error', onMapError as never)
  onStyle(serverStyle)
  // The archive may look ready but be unreadable (404, broken Range). PMTiles reports that
  // inside a rejected promise, so probe the header once here.
  void tiles.getHeader().catch(() => {
    if (signal.aborted) return
    dispose()
    onFailure()
  })
  return { dispose }
}
