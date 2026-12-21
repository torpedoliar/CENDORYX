import { useEffect, useMemo, useRef, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { LngLatBounds, Map as MlMap, Marker, addProtocol, removeProtocol, setWorkerUrl, type StyleSpecification } from 'maplibre-gl'
import workerSrc from 'maplibre-gl/dist/maplibre-gl-worker.mjs?raw'
import 'maplibre-gl/dist/maplibre-gl.css'
import { Box, Maximize2, Minus, Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { usePrefs } from '../lib/prefs'
import { cx } from './ui'
import { fetchMapConfig, reverifyMapConfig, resolveApiBase, type ApiMapConfig } from '../lib/api'
import {
  DEFAULT_INDONESIA_CENTER,
  DEFAULT_INDONESIA_ZOOM,
  DEFAULT_MIN_ZOOM,
  hasValidSiteCoords,
  selectSiteMapCamera,
  type PMTilesHeaderMeta,
} from '../lib/siteMapCamera'
import geo from '../mock/geo-sea.json'

// Embed the MapLibre worker as a Blob URL so the map also renders from a double-clicked file:// HTML
// and on air-gapped on-prem installs (no separate worker file to fetch).
// The worker bundle's only ES-module syntax is its trailing `export{…}`; strip it so it can run as a
// classic worker (module workers from blob: URLs are rejected on file:// origins). The URL ends in
// ".cjs" because MapLibre uses that suffix to choose a classic Worker.
const classicWorker = workerSrc.replace(/export\s*\{[^}]*\};?\s*(\/\/# sourceMappingURL=.*)?\s*$/, '')
setWorkerUrl(URL.createObjectURL(new Blob([classicWorker], { type: 'text/javascript' })) + '#.cjs')

export type MapSite = { id: string; name: string; lat?: number | null; lng?: number | null; total: number; online: number; worst: 'online' | 'warning' | 'danger' | 'offline' }
type ValidMapSite = MapSite & { lat: number; lng: number }

/**
 * Offline-first site map (ADR 0013). The embedded Natural Earth basemap always works with
 * no network. When the server has a verified local map package (`/v1/maps/config` ready),
 * the map upgrades to those PMTiles served from the same origin: same-origin only, no
 * tile, glyph or style request ever leaves the installation (revisi pilot Task 6).
 *
 * Fallbacks, in order: a missing/invalid package, an unreadable config, a tile Range that
 * fails after the package looked ready, and a browser without WebGL all end at the 2D
 * Natural Earth map; without WebGL the map is replaced by a readable site list. The 3D
 * toggle only adds building extrusion when the package actually carries height attributes.
 */
const PALETTE = {
  light: { sea: '#E9EEF1', land: '#FBFAF7', home: '#FFFFFF', border: '#C9C6BD', grid: 'rgba(31,35,40,0.06)' },
  dark: { sea: '#0E1012', land: '#1A1D21', home: '#202428', border: '#3A3F45', grid: 'rgba(236,234,229,0.05)' },
}
function styleFor(theme: 'light' | 'dark'): StyleSpecification {
  const p = PALETTE[theme]
  type Line = { type: 'Feature'; properties: object; geometry: { type: 'LineString'; coordinates: number[][] } }
  const grat: Line[] = []
  for (let lng = 90; lng <= 145; lng += 5) grat.push({ type: 'Feature', properties: {}, geometry: { type: 'LineString', coordinates: [[lng, -15], [lng, 12]] } })
  for (let lat = -15; lat <= 12; lat += 5) grat.push({ type: 'Feature', properties: {}, geometry: { type: 'LineString', coordinates: [[90, lat], [145, lat]] } })
  return {
    version: 8,
    sources: {
      land: { type: 'geojson', data: geo as never },
      grid: { type: 'geojson', data: { type: 'FeatureCollection', features: grat } as never },
    },
    layers: [
      { id: 'sea', type: 'background', paint: { 'background-color': p.sea } },
      { id: 'grid', type: 'line', source: 'grid', paint: { 'line-color': p.grid, 'line-width': 1 } },
      { id: 'land', type: 'fill', source: 'land', paint: { 'fill-color': ['case', ['get', 'home'], p.home, p.land] } },
      { id: 'coast', type: 'line', source: 'land', paint: { 'line-color': p.border, 'line-width': ['interpolate', ['linear'], ['zoom'], 3, 0.6, 9, 1.4] } },
    ],
  }
}

// The building layer is the only 3D content, and it reads heights that exist in the tile.
// There is no fallback constant: a feature without height data is simply not extruded.
const BUILDINGS_LAYER = {
  id: 'buildings-3d',
  type: 'fill-extrusion' as const,
  source: 'basemap',
  'source-layer': 'building',
  minzoom: 15,
  filter: ['any', ['has', 'render_height'], ['has', 'height'], ['has', 'levels'], ['has', 'building:levels']] as never,
  paint: {
    'fill-extrusion-height': ['coalesce', ['get', 'render_height'], ['get', 'height'], ['*', ['get', 'levels'], 3], ['*', ['get', 'building:levels'], 3]] as never,
    'fill-extrusion-base': ['coalesce', ['get', 'render_min_height'], ['get', 'min_height'], 0] as never,
    'fill-extrusion-opacity': 0.8,
  },
}

const TILT_PITCH = 55
const TILT_BEARING = -20

/**
 * validateClientAssetURL is the browser-side allowlist for every asset a package style can
 * point at. The server already validates the style, but the dashboard must not trust it
 * blindly: a style that slipped through (or was replaced on disk) must never make the page
 * fetch another origin. The reference is parsed, never substring-matched.
 *
 * Allowed: an absolute local route under /v1/maps/, pmtiles:///v1/maps/... (empty host), or
 * a relative same-origin path. Everything else is refused: other schemes, a host (including
 * protocol-relative //host), userinfo, a query, a fragment, and any path outside /v1/maps/.
 */
function isAllowedAssetURL(ref: string): boolean {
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
function localRoutePath(rawPath: string): boolean {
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
function assetRefs(style: StyleSpecification): string[] {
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
function styleIsLocalOnly(style: StyleSpecification): boolean {
  return assetRefs(style).every(isAllowedAssetURL)
}

/** Layer order for an attached package: the server style, then the building layer last. */
function packageStyle(serverStyle: StyleSpecification, theme: 'light' | 'dark', withBuildings: boolean): StyleSpecification {
  const p = PALETTE[theme]
  const style: StyleSpecification = {
    ...serverStyle,
    // A slightly darker background behind the tiles keeps the pins legible while they load.
    layers: [
      { id: 'backdrop', type: 'background', paint: { 'background-color': p.sea } } as never,
      ...(serverStyle.layers ?? []),
    ],
  }
  if (withBuildings) {
    const sources = { ...(style.sources ?? {}) } as Record<string, unknown>
    // The style already names the vector source "basemap"; only add the layer when it does.
    if (sources.basemap) {
      style.layers = [...(style.layers ?? []), BUILDINGS_LAYER as never]
    }
  }
  return style
}

type MapMode = 'package-2d' | 'package-3d' | 'basemap-2d'
type MapState = 'loading' | 'ready' | 'missing' | 'invalid' | 'verifying' | 'unreadable' | 'rangefailed'

// The server hashes a national package in the background and answers `verifying` meanwhile.
const VERIFY_POLL_MS = 5_000

export function SiteMap({ sites, onSelect, selected, className }: { sites: MapSite[]; onSelect: (id: string) => void; selected: string | null; className?: string }) {
  const { t } = useTranslation()
  const { theme } = usePrefs()
  const el = useRef<HTMLDivElement>(null)
  const map = useRef<MlMap | null>(null)
  const markers = useRef<{ m: Marker; root: Root }[]>([])
  // Set while a package is attached, so a Range failure can detach its error listener.
  const mapErrorCleanup = useRef<(() => void) | null>(null)
  // Whether this component currently has a map handler armed (error or the styledata
  // one-shot). Surfaced as data-map-listeners on the root so a test can assert the
  // handlers were released instead of trusting MapLibre's own bookkeeping.
  const [armed, setArmed] = useState(false)
  const [view, setView] = useState(0)
  const [tilted, setTilted] = useState(false)
  const [webglFailed, setWebglFailed] = useState(false)
  const [config, setConfig] = useState<ApiMapConfig | null>(null)
  const [headerMeta, setHeaderMeta] = useState<PMTilesHeaderMeta | null>(null)
  const [state, setState] = useState<MapState>('loading')
  const [retrying, setRetrying] = useState(false)
  const [pollNonce, setPollNonce] = useState(0)
  // The map object is created in its own effect; this flips once so the package effect can
  // depend on it (StrictMode remounts the component and would otherwise run too early).
  const [mapReady, setMapReady] = useState(false)

  const attached = state === 'ready' && config != null && config.state === 'ready'
  const mapMode: MapMode = attached ? (tilted ? 'package-3d' : 'package-2d') : 'basemap-2d'
  const withBuildings = attached && config?.has_buildings === true
  const validSites = useMemo(
    () => sites.filter((s): s is ValidMapSite => hasValidSiteCoords(s.lat, s.lng)),
    [sites],
  )
  const cameraPlan = useMemo(
    () => selectSiteMapCamera({ sites: validSites, attached, config, header: headerMeta }),
    [validSites, attached, config, headerMeta],
  )

  // Resolve the package once per page: the same ?api= base the rest of the dashboard uses.
  const base = resolveApiBase()
  useEffect(() => {
    if (!base) { setState('missing'); return }
    const c = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = () => {
      fetchMapConfig(base, { signal: c.signal, credentials: 'include' })
        .then((cfg) => {
          if (c.signal.aborted) return
          setConfig(cfg)
          setState(cfg.state === 'ready' ? 'ready' : cfg.state === 'invalid' ? 'invalid' : cfg.state === 'verifying' ? 'verifying' : 'missing')
          if (cfg.state === 'verifying') timer = setTimeout(poll, VERIFY_POLL_MS)
        })
        .catch(() => { if (!c.signal.aborted) { setConfig(null); setState('unreadable') } })
    }
    poll()
    return () => { c.abort(); clearTimeout(timer) }
  }, [base, pollNonce])

  const reverify = () => {
    if (!base || retrying) return
    setRetrying(true)
    void reverifyMapConfig(base, { credentials: 'include' })
      .then((cfg) => {
        setConfig(cfg)
        const next: MapState = cfg.state === 'ready' ? 'ready' : cfg.state === 'invalid' ? 'invalid' : cfg.state === 'verifying' ? 'verifying' : 'missing'
        setState(next)
        if (next === 'verifying') setPollNonce((n) => n + 1)
      })
      .catch(() => { setConfig(null); setState('unreadable') })
      .finally(() => setRetrying(false))
  }

  const applyCamera = (animate = true) => {
    const m = map.current
    if (!m) return
    m.setMinZoom(cameraPlan.minZoom)
    setTilted(false)
    const duration = animate ? 600 : 0
    if (cameraPlan.kind === 'fit-sites') {
      const [w, s, e, n] = cameraPlan.bounds
      m.fitBounds([[w, s], [e, n]], {
        padding: { top: 110, bottom: 50, left: 110, right: 110 },
        maxZoom: cameraPlan.maxZoom,
        duration,
        bearing: 0,
        pitch: 0,
      })
    } else if (cameraPlan.kind === 'fit-package') {
      const [w, s, e, n] = cameraPlan.bounds
      m.fitBounds([[w, s], [e, n]], {
        padding: 24,
        maxZoom: cameraPlan.maxZoom,
        duration,
        bearing: 0,
        pitch: 0,
      })
    } else if (animate) {
      m.easeTo({ center: cameraPlan.center, zoom: cameraPlan.zoom, bearing: 0, pitch: 0, duration })
    } else {
      m.jumpTo({ center: cameraPlan.center, zoom: cameraPlan.zoom, bearing: 0, pitch: 0 })
    }
  }
  const applyCameraRef = useRef(applyCamera)
  applyCameraRef.current = applyCamera

  const toggleTilt = () => {
    const m = map.current
    if (!m) return
    const next = !tilted
    setTilted(next)
    m.easeTo({ pitch: next ? TILT_PITCH : 0, bearing: next ? TILT_BEARING : 0, duration: 600 })
  }

  // Create the map once; the style is swapped by the effect below when the package resolves.
  useEffect(() => {
    if (!el.current) return
    // No WebGL: do not construct MapLibre at all, show the list fallback instead.
    const probe = document.createElement('canvas')
    if (!probe.getContext('webgl2') && !probe.getContext('webgl')) {
      setWebglFailed(true)
      return
    }
    let m: MlMap
    try {
      m = new MlMap({
        container: el.current, style: styleFor(theme), center: DEFAULT_INDONESIA_CENTER, zoom: DEFAULT_INDONESIA_ZOOM,
        minZoom: DEFAULT_MIN_ZOOM,
        attributionControl: false, dragRotate: true, pitchWithRotate: true, renderWorldCopies: false,
        maxBounds: [[85, -20], [150, 16]],
      })
    } catch {
      setWebglFailed(true)
      return
    }
    map.current = m
    setMapReady(true)
    // A context that dies later (driver reset, too many contexts) degrades like no WebGL.
    const onCtxLost = () => setWebglFailed(true)
    m.getCanvas().addEventListener('webglcontextlost', onCtxLost)
    m.on('load', () => { applyCameraRef.current(false); setView((v) => v + 1) })
    m.on('moveend', () => setView((v) => v + 1))
    return () => {
      m.getCanvas().removeEventListener('webglcontextlost', onCtxLost)
      markers.current.forEach((x) => x.root.unmount()); markers.current = []
      m.remove(); map.current = null; setMapReady(false)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Re-apply camera when valid sites, package attachment, or package header coverage change.
  const cameraKey = JSON.stringify(cameraPlan)
  useEffect(() => {
    if (!mapReady) return
    applyCameraRef.current(false)
  }, [mapReady, cameraKey])

  // Attach the verified package once it is ready; remove it again on any failure.
  useEffect(() => {
    const m = map.current
    if (!m || !mapReady || webglFailed) return
    if (!attached || !config) {
      setHeaderMeta(null)
      return
    }
    const c = new AbortController()
    let cancelled = false
    void (async () => {
      try {
        // Control attributes from the same origin only: a style with a remote URL would
        // make the browser leave the installation, and the server already validates it.
        // The style route comes from the server config, but it must still be a local map
        // route: a config that named another origin is refused here, not fetched.
        const stylePath = config.style_url ?? '/v1/maps/style.json'
        const styleOK = isAllowedAssetURL(stylePath)
        if (!styleOK) {
          setState('rangefailed')
          return
        }
        const styleRes = await fetch(base + stylePath, { credentials: 'include', signal: c.signal, redirect: 'error' })
        if (!styleRes.ok) throw new Error('style unavailable')
        const serverStyle = (await styleRes.json()) as StyleSpecification
        if (cancelled) return
        // Refuse the whole style when any asset it names is not a local map route. This runs
        // before setStyle, so nothing is fetched first and then replaced.
        if (!styleIsLocalOnly(serverStyle)) {
          setState('rangefailed')
          return
        }
        // PMTiles needs a protocol handler that stays on this origin. FetchSource performs
        // ordinary fetches with the given credentials, so the session cookie rides along;
        // the archive is a fixed local route, never a client-chosen path.
        const tilesPath = config.tiles_url ?? '/v1/maps/tiles.pmtiles'
        if (!isAllowedAssetURL(tilesPath)) {
          setState('rangefailed')
          return
        }
        const { Protocol, PMTiles, FetchSource } = await import('pmtiles')
        const tiles = new PMTiles(new FetchSource(base + tilesPath, new Headers(), 'include'))
        const protocol = new Protocol()
        protocol.add(tiles)
        addProtocol('pmtiles', protocol.tile)
        // A failure to read the archive drops the whole package, not just that tile: the
        // map falls back cleanly instead of rendering holes. Only errors that come from the
        // package's own tile source count: MapLibre also emits unrelated warnings (glyph
        // 404s, style nits) that must not tear the package down.
        // A tile-read failure is reported per source. A single error while the map is still
        // settling must not tear the package down; after a short grace period, a basemap
        // that still has no tiles loaded is treated as unreadable and the 2D basemap comes
        // back. The check runs once and the listener is always removed.
        let fallbackTimer: ReturnType<typeof setTimeout> | null = null
        let styledataArmed = true
        const onMapError = (e: { sourceId?: string }) => {
          if (cancelled || fallbackTimer) return
          const sourceId = e.sourceId
          // Errors are scoped by source when MapLibre knows; an unscoped error while the
          // package style is attached is the tile fetch itself (e.g. a 404 from the
          // archive route), which is exactly the Range failure this fallback is for.
          if (sourceId && sourceId !== 'basemap') return
          fallbackTimer = setTimeout(() => {
            fallbackTimer = null
            if (cancelled) return
            const loaded = m.isSourceLoaded && m.isSourceLoaded('basemap')
            const tiles = m.areTilesLoaded ? m.areTilesLoaded() : true
            if (loaded && tiles) return
            m.off('error', onMapError as never)
            setArmed(false)
            m.setStyle(styleFor(theme))
            setState('rangefailed')
          }, 3000)
        }
        // Cleanup releases BOTH handlers: the error listener and the styledata one-shot
        // that has not fired yet (once() leaves it registered until it does).
        mapErrorCleanup.current = () => {
          m.off('error', onMapError as never)
          if (styledataArmed) {
            m.off('styledata', armErrors as never)
            styledataArmed = false
          }
          if (fallbackTimer) { clearTimeout(fallbackTimer); fallbackTimer = null }
          setArmed(false)
        }
        const armErrors = () => {
          styledataArmed = false
          if (cancelled) return
          m.on('error', onMapError as never)
          setArmed(true)
        }
        m.once('styledata', armErrors)
        // The styledata one-shot is a live handler too: the component counts itself armed
        // from the moment either handler is registered, so "released" can only be reached
        // by an actual release (the fallback path or cleanup).
        setArmed(true)
        m.setStyle(packageStyle(serverStyle, theme, withBuildings))
        // Health probe: the package looked ready, but the archive may still be unreadable
        // (a 404, a broken Range response, a deleted file). The PMTiles protocol surfaces
        // that inside a rejected promise rather than as a map error event, so the archive
        // header is fetched directly once the style is attached. Failure means the whole
        // package is unusable and the 2D basemap belongs on the canvas.
        void tiles.getHeader()
          .then((h) => {
            if (cancelled) return
            setHeaderMeta({
              minLon: h.minLon, minLat: h.minLat, maxLon: h.maxLon, maxLat: h.maxLat,
              centerLon: h.centerLon, centerLat: h.centerLat, centerZoom: h.centerZoom,
              minZoom: h.minZoom, maxZoom: h.maxZoom,
            })
          })
          .catch(() => {
            if (cancelled) return
            if (mapErrorCleanup.current) { mapErrorCleanup.current(); mapErrorCleanup.current = null }
            setHeaderMeta(null)
            m.setStyle(styleFor(theme))
            setState('rangefailed')
          })
      } catch (err) {
        if (!cancelled) {
          if (mapErrorCleanup.current) { mapErrorCleanup.current(); mapErrorCleanup.current = null }
          m.setStyle(styleFor(theme))
          setState('rangefailed')
        }
      }
    })()
    return () => {
      cancelled = true
      c.abort()
      if (mapErrorCleanup.current) { mapErrorCleanup.current(); mapErrorCleanup.current = null }
      // The protocol is global; drop it so a later mount registers a fresh handler.
      try { removeProtocol('pmtiles') } catch { /* not registered */ }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attached, withBuildings, theme, base, mapReady])

  // Restyle the fallback map when the theme changes, unless a package style is attached.
  const appliedTheme = useRef(theme)
  useEffect(() => {
    const m = map.current
    if (!m || attached || appliedTheme.current === theme) return
    appliedTheme.current = theme
    const apply = () => m.setStyle(styleFor(theme))
    if (m.isStyleLoaded()) apply()
    else m.once('load', apply)
  }, [theme, attached])

  useEffect(() => {
    const m = map.current
    if (!m || view === 0) return
    const old = markers.current
    queueMicrotask(() => old.forEach((x) => x.root.unmount()))
    old.forEach((x) => x.m.remove())
    // Greedy pixel clustering: sites closer than 150 px on screen share one pin.
    const clusters: ValidMapSite[][] = []
    const centers: { x: number; y: number }[] = []
    for (const s of validSites) {
      const p = m.project([s.lng, s.lat])
      const i = centers.findIndex((c) => Math.hypot(c.x - p.x, c.y - p.y) < 150)
      if (i >= 0) clusters[i].push(s)
      else { clusters.push([s]); centers.push({ x: p.x, y: p.y }) }
    }
    markers.current = clusters.map((group) => {
      const node = document.createElement('div')
      const root = createRoot(node)
      const lng = group.reduce((a, s) => a + s.lng, 0) / group.length
      const lat = group.reduce((a, s) => a + s.lat, 0) / group.length
      if (group.length === 1) {
        const s = group[0]
        root.render(<SitePin s={s} on={selected === s.id} onClick={() => onSelect(s.id)} />)
      } else {
        const zoomTo = () => {
          const b = new LngLatBounds()
          group.forEach((s) => b.extend([s.lng, s.lat]))
          m.fitBounds(b, { padding: 160, maxZoom: 10, duration: 600 })
        }
        root.render(<ClusterPin sites={group} on={group.some((s) => s.id === selected)} onClick={zoomTo} label={t('overview.sitesN', { n: group.length })} />)
      }
      return { m: new Marker({ element: node, anchor: 'bottom' }).setLngLat([lng, lat]).addTo(m), root }
    })
  }, [validSites, selected, onSelect, view, t])

  // Expose the live map for tests and diagnostics (no data leaves the page).
  useEffect(() => {
    ;(window as unknown as { __cendoryxMap?: MlMap | null }).__cendoryxMap = map.current
  }, [view, state])

  const attribution = attached ? (config?.attribution || '© OpenStreetMap contributors') : 'Natural Earth'
  const statusBadge =
    state === 'missing' ? t('overview.mapFallback.missing')
      : state === 'invalid' ? (config?.reason ? `${t('overview.mapFallback.invalid')}: ${config.reason}` : t('overview.mapFallback.invalid'))
        : state === 'verifying' ? (config?.total_bytes ? t('overview.mapFallback.verifyingPct', { pct: Math.min(100, Math.floor(((config.progress_bytes ?? 0) * 100) / config.total_bytes)) }) : t('overview.mapFallback.verifying'))
        : state === 'unreadable' ? t('overview.mapFallback.unreadable')
          : state === 'rangefailed' ? t('overview.mapFallback.rangeFailed')
            : null

  if (webglFailed) {
    return (
      <div data-testid="map-webgl-fallback" role="region" aria-label={t('overview.mapWebglFallback')} className={cx('overflow-auto rounded-card border border-line bg-surface', className)}>
        <p className="border-b border-line px-4 py-2 text-[13px] text-ink-3">{t('overview.mapWebglFallback')}</p>
        <ul className="divide-y divide-line/60">
          {sites.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-2 px-4 py-2 text-[13px]">
              <span className="font-medium text-ink">{s.name}</span>
              <span className="font-mono text-[12px] text-ink-3">{hasValidSiteCoords(s.lat, s.lng) ? `${s.lat!.toFixed(4)}, ${s.lng!.toFixed(4)}` : '—'}</span>
              <span className="ml-auto text-[12px] text-ink-3">{t('overview.onlineOf', { on: s.online, total: s.total })}</span>
            </li>
          ))}
        </ul>
      </div>
    )
  }

  return (
    <div data-testid="site-map" data-map-mode={mapMode === 'package-3d' ? '3d' : '2d'} data-map-source={attached ? 'package' : 'basemap'} data-map-listeners={armed ? 'armed' : 'released'} className={cx('relative overflow-hidden', className)}>
      {/* explicit size: maplibre-gl.css sets .maplibregl-map { position: relative }, which defeats inset-0 */}
      <div ref={el} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%' }} />
      <div className="absolute top-3 right-3 flex flex-col overflow-hidden rounded-ctl border border-line bg-surface shadow-sm">
        <MapBtn label={t('overview.zoomIn')} onClick={() => map.current?.zoomIn()}><Plus className="size-4" /></MapBtn>
        <MapBtn label={t('overview.zoomOut')} onClick={() => map.current?.zoomOut()}><Minus className="size-4" /></MapBtn>
        {attached && (
          <MapBtn label={tilted ? t('overview.map2d') : t('overview.map3d')} onClick={toggleTilt} active={tilted} testId="map-3d-toggle"><Box className="size-4" /></MapBtn>
        )}
        <MapBtn label={t('overview.fitAll')} onClick={() => applyCamera(true)}><Maximize2 className="size-3.5" /></MapBtn>
      </div>
      {(statusBadge || validSites.length === 0) && (
        <div className="pointer-events-none absolute top-3 right-14 left-3 flex flex-col items-start gap-1.5">
          {statusBadge && (
            <div className="flex flex-wrap items-center gap-2">
              <div data-testid="map-status-badge" role="status" className="rounded-ctl border border-line bg-surface/95 px-2.5 py-1 text-[12px] text-ink-2 shadow-sm">
                {statusBadge}
              </div>
              {(state === 'invalid' || state === 'rangefailed' || state === 'unreadable') && (
                <button
                  type="button"
                  data-testid="map-reverify-btn"
                  disabled={retrying}
                  onClick={reverify}
                  className="pointer-events-auto cursor-pointer rounded-ctl border border-line bg-surface/95 px-2.5 py-1 text-[12px] font-medium text-ink shadow-sm hover:bg-sunken disabled:cursor-not-allowed disabled:opacity-60"
                >
                  {t('overview.mapFallback.retry')}
                </button>
              )}
            </div>
          )}
          {validSites.length === 0 && (
            <div data-testid="map-no-coords-hint" className="max-w-full truncate rounded-ctl border border-line bg-surface/95 px-2.5 py-1 text-[12px] text-ink-2 shadow-sm">
              {t('overview.mapNoCoordsHint')}
            </div>
          )}
        </div>
      )}
      <div data-testid="map-attribution" className="pointer-events-none absolute bottom-2 left-3 font-mono text-[10px] text-ink-3">
        {attached ? attribution : t('overview.mapNote')}
      </div>
    </div>
  )
}
function MapBtn({ label, onClick, active, testId, children }: { label: string; onClick: () => void; active?: boolean; testId?: string; children: React.ReactNode }) {
  return <button aria-label={label} aria-pressed={active} title={label} data-testid={testId} onClick={onClick} className={cx('flex size-8 items-center justify-center border-b border-line last:border-0 hover:bg-sunken hover:text-ink', active ? 'bg-safety-soft text-safety-ink' : 'text-ink-2')}>{children}</button>
}

const RANK = { online: 0, offline: 1, warning: 2, danger: 3 } as const
function ClusterPin({ sites, on, onClick, label }: { sites: MapSite[]; on: boolean; onClick: () => void; label: string }) {
  const total = sites.reduce((a, s) => a + s.total, 0)
  const online = sites.reduce((a, s) => a + s.online, 0)
  const worst = sites.reduce<MapSite['worst']>((w, s) => (RANK[s.worst] > RANK[w] ? s.worst : w), 'online')
  return (
    <button onClick={onClick} className="group flex cursor-pointer flex-col items-center" aria-label={label + ': ' + sites.map((s) => s.name).join(', ')}>
      <span className={cx(
        'flex items-center gap-2 rounded-[5px] border py-1 pr-2.5 pl-1 shadow-[0_4px_14px_rgba(0,0,0,.16)] transition-colors duration-[120ms]',
        on ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink group-hover:border-ink-3',
      )}>
        <span className={cx('flex size-7 items-center justify-center rounded-[4px] font-display text-[15px] font-semibold', on ? 'bg-safety text-on-safety' : 'bg-graphite text-on-graphite')}>{sites.length}</span>
        <span className="text-left leading-tight">
          <span className="flex items-center gap-1.5 text-[12px] font-semibold whitespace-nowrap"><span className={cx('size-2 rounded-full', LED[worst])} />{label}</span>
          <span className={cx('block font-mono text-[11px]', on ? 'opacity-70' : 'text-ink-3')}>{online.toLocaleString()} / {total.toLocaleString()}</span>
        </span>
      </span>
      <span className={cx('h-2.5 w-[2px]', on ? 'bg-graphite' : 'bg-line-strong')} />
      <span className={cx('size-2 rounded-full border-2 border-surface', on ? 'bg-safety' : 'bg-graphite')} />
    </button>
  )
}

const LED: Record<MapSite['worst'], string> = { online: 'bg-ok', warning: 'bg-safety', danger: 'bg-danger', offline: 'bg-idle' }
function SitePin({ s, on, onClick }: { s: MapSite; on: boolean; onClick: () => void }) {
  return (
    <button onClick={onClick} className="group flex cursor-pointer flex-col items-center" aria-label={s.name}>
      <span className={cx(
        'flex items-center gap-2 rounded-[5px] border py-1 pr-2.5 pl-2 shadow-[0_4px_14px_rgba(0,0,0,.16)] transition-colors duration-[120ms]',
        on ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink group-hover:border-ink-3',
      )}>
        <span className={cx('size-2 rounded-full', LED[s.worst])} style={s.worst !== 'online' ? { animation: 'led-busy 1.4s linear infinite' } : undefined} />
        <span className="text-left leading-tight">
          <span className="block text-[12px] font-semibold whitespace-nowrap">{s.name}</span>
          <span className={cx('block font-mono text-[11px]', on ? 'opacity-70' : 'text-ink-3')}>{s.online.toLocaleString()} / {s.total.toLocaleString()}</span>
        </span>
      </span>
      <span className={cx('h-2.5 w-[2px]', on ? 'bg-graphite' : 'bg-line-strong')} />
      <span className={cx('size-2 rounded-full border-2 border-surface', on ? 'bg-safety' : 'bg-graphite')} />
    </button>
  )
}
