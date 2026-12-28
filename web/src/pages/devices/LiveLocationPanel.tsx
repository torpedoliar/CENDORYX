import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { LngLatBounds, Map as MlMap, setWorkerUrl, type StyleSpecification } from 'maplibre-gl'
import workerSrc from 'maplibre-gl/dist/maplibre-gl-worker.mjs?raw'
import 'maplibre-gl/dist/maplibre-gl.css'
import { Badge, Button, Card } from '../../components/ui'
import { fetchDeviceLocations, fetchMapConfig, resolveApiBase, type ApiDeviceLocation, type ApiMapConfig } from '../../lib/api'
import { attachPackage } from '../../lib/mapPackage'
import { fmtAgo, fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

// MapLibre's worker is embedded here too (this panel can render the map on a device page
// that never mounts SiteMap). Same Blob trick as SiteMap: works from file:// and air-gapped.
const classicWorker = workerSrc.replace(/export\s*\{[^}]*\};?\s*(\/\/\# sourceMappingURL=.*)?\s*$/, '')
setWorkerUrl(URL.createObjectURL(new Blob([classicWorker], { type: 'text/javascript' })) + '#.cjs')

/**
 * accuracyCircle builds a geodesically sensible circle: the radius is in metres, so the
 * longitude span is scaled by cos(latitude). Vertices are sampled from the same metre
 * radius on every side; nothing here changes the fix's lat/lng/accuracy_m, it only draws
 * what the server reported. No accuracy means no circle.
 */
export function accuracyCircle(fix: ApiDeviceLocation, steps = 48): [number, number][] | null {
  if (fix.accuracy_m == null || !(fix.accuracy_m > 0)) return null
  const mPerDegLat = 111_320
  const mPerDegLng = mPerDegLat * Math.max(Math.cos((fix.lat * Math.PI) / 180), 1e-6)
  const dLat = fix.accuracy_m / mPerDegLat
  const dLng = fix.accuracy_m / mPerDegLng
  const ring: [number, number][] = []
  for (let i = 0; i <= steps; i++) {
    const a = (i / steps) * 2 * Math.PI
    ring.push([fix.lng + dLng * Math.cos(a), fix.lat + dLat * Math.sin(a)])
  }
  return ring
}

/**
 * The live half of the T10 read side: the fixes a device actually uploaded, newest first,
 * with a small scale-free trail plot (SVG, no basemap — honest about what the server has).
 * Location collection itself is opt-in per policy; a device that never reported shows the
 * empty state, never a placeholder trail.
 */
export function LiveLocationPanel({ base, deviceId, credentials }: {
  base: string
  deviceId: string
  credentials: RequestCredentials
}) {
  const { t } = useTranslation()
  const [fixes, setFixes] = useState<ApiDeviceLocation[] | null>(null)
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const [mapConfig, setMapConfig] = useState<ApiMapConfig | null>(null)
  const locked = useLocked('location')

  const load = useCallback(async (signal?: AbortSignal) => {
    setBusy(true)
    setFailure('')
    try {
      const v = await fetchDeviceLocations(base, deviceId, { credentials, signal })
      if (!signal?.aborted) setFixes(v)
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'device.locationError'))
    } finally {
      if (!signal?.aborted) setBusy(false)
    }
  }, [base, deviceId, credentials, t])

  useEffect(() => {
    if (locked) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, locked])

  // Whether a usable local package exists decides if the optional map is offered at all.
  // A failed read simply means no map: the list and TrailPlot are the guaranteed view.
  useEffect(() => {
    const base = resolveApiBase()
    if (!base) return
    const c = new AbortController()
    fetchMapConfig(base, { signal: c.signal, credentials: 'include' })
      .then((cfg) => { if (!c.signal.aborted) setMapConfig(cfg) })
      .catch(() => { if (!c.signal.aborted) setMapConfig(null) })
    return () => c.abort()
  }, [])

  if (locked) {
    return (
      <div className="mt-4" aria-label={t('device.locationTitle')} data-testid="location-panel">
        <Card className="p-5">
          <h2 className="title-card">{t('device.locationTitle')}</h2>
          <EditionNotice feature="location" className="mt-2" />
        </Card>
      </div>
    )
  }

  return (
    <div className="mt-4" aria-label={t('device.locationTitle')} data-testid="location-panel">
      <Card className="p-5">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="title-card">{t('device.locationTitle')}</h2>
          {fixes && fixes.length > 0 && <span className="text-[12px] text-ink-3">{t('device.locationCount', { n: fixes.length })}</span>}
          <Button size="sm" className="ml-auto" onClick={() => void load()} disabled={busy}>{t('live.reload')}</Button>
        </div>
        <p className="mt-1 text-[12px] text-ink-3">{t('device.locationHint')}</p>
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{failure}</p>}
        {!failure && fixes == null && <p className="mt-3 text-[13px] text-ink-3">{t('device.locationLoading')}</p>}
        {!failure && fixes != null && fixes.length === 0 && <p className="mt-3 text-[13px] text-ink-3">{t('device.locationEmpty')}</p>}
        {!failure && fixes != null && fixes.length > 0 &&
          <>
            {mapConfig?.state === 'ready' && <LocationMap fixes={fixes} />}
            <TrailPlot fixes={fixes} />
            <ul className="mt-3 divide-y divide-line/60 text-[12.5px]">
              {fixes.slice(0, 12).map((f, i) => (
                <li key={f.occurred_at + i} data-testid="location-fix" className="flex flex-wrap items-baseline gap-x-4 gap-y-0.5 py-1.5">
                  <span className="w-40 shrink-0 text-ink-3">{fmtDateTime(Date.parse(f.occurred_at))} <span className="text-ink-3/70">· {fmtAgo(Date.parse(f.occurred_at))}</span></span>
                  <span className="font-mono">{f.lat.toFixed(5)}, {f.lng.toFixed(5)}</span>
                  {f.accuracy_m != null && <span className="text-ink-3">± {Math.round(f.accuracy_m)} m</span>}
                  {i === 0 && <Badge tone="ok">{t('device.locationLatest')}</Badge>}
                </li>
              ))}
            </ul>
            {fixes.length > 12 && <p className="mt-2 text-[12px] text-ink-3">{t('device.locationMore', { n: fixes.length - 12 })}</p>}
          </>}
      </Card>
    </div>
  )
}

/**
 * Optional local map for the device page. It attaches the SAME verified basemap as the
 * Overview (same-origin style, URL allowlist and PMTiles protocol from lib/mapPackage),
 * then draws the fixes on top: a trail LineString, one point per fix and a geographically
 * correct accuracy circle for each fix that has an accuracy value.
 *
 * It renders the plain fallback (nothing; the panel keeps the list and TrailPlot) when the
 * package is not ready, WebGL is unavailable, or the WebGL context is lost.
 */
function LocationMap({ fixes }: { fixes: ApiDeviceLocation[] }) {
  const { t } = useTranslation()
  const el = useRef<HTMLDivElement>(null)
  const mapRef = useRef<MlMap | null>(null)
  const [webglFailed, setWebglFailed] = useState(false)
  // pending until the package attach settles; only "attached" renders the canvas, so a
  // package that fails after mounting is hidden, not left as a stale map.
  const [attachState, setAttachState] = useState<'pending' | 'attached' | 'failed'>('pending')

  // Overlay data: the trail is a LINE (a line layer over points draws nothing), plus one
  // point per fix and one polygon per fix with a real accuracy.
  const overlay = useMemo(() => {
    const line = fixes.length > 1 ? [{
      type: 'Feature' as const,
      properties: {},
      geometry: { type: 'LineString' as const, coordinates: fixes.map((f) => [f.lng, f.lat]) },
    }] : []
    const points = fixes.map((f) => ({
      type: 'Feature' as const,
      properties: { latest: f === fixes[0] },
      geometry: { type: 'Point' as const, coordinates: [f.lng, f.lat] },
    }))
    const circles = fixes
      .map((f) => ({ fix: f, ring: accuracyCircle(f) }))
      .filter((x): x is { fix: ApiDeviceLocation; ring: [number, number][] } => x.ring != null)
      .map(({ ring }) => ({
        type: 'Feature' as const,
        properties: {},
        geometry: { type: 'Polygon' as const, coordinates: [ring] },
      }))
    return {
      trail: { type: 'FeatureCollection' as const, features: line },
      fixes: { type: 'FeatureCollection' as const, features: points },
      circles: { type: 'FeatureCollection' as const, features: circles },
      circleCount: circles.length,
    }
  }, [fixes])

  useEffect(() => {
    if (!el.current) return
    const probe = document.createElement('canvas')
    if (!probe.getContext('webgl2') && !probe.getContext('webgl')) {
      setWebglFailed(true)
      return
    }
    const empty: StyleSpecification = {
      version: 8,
      sources: {},
      layers: [{ id: 'bg', type: 'background', paint: { 'background-color': '#e9eef1' } }],
    }
    let m: MlMap
    try {
      m = new MlMap({ container: el.current, style: empty, attributionControl: false, interactive: true, renderWorldCopies: false })
    } catch {
      setWebglFailed(true)
      return
    }
    mapRef.current = m
    // The live instance on the root element: the same diagnostic surface the Overview map
    // exposes, used by the browser test to read real layers and rendered features.
    ;(window as unknown as { __locationMap?: MlMap }).__locationMap = m
    // A lost context degrades exactly like no WebGL at all.
    const onLost = () => { setWebglFailed(true); setAttachState('failed') }
    m.getCanvas().addEventListener('webglcontextlost', onLost)

    const c = new AbortController()
    const base = resolveApiBase()
    let dispose: (() => void) | null = null
    if (base) {
      void fetchMapConfig(base, { signal: c.signal, credentials: 'include' })
        .then((cfg) => {
          if (cfg.state !== 'ready' || c.signal.aborted) return
          return attachPackage({
            base, config: cfg, map: m as never, signal: c.signal,
            onStyle: (serverStyle) => {
              m.setStyle(withOverlay(serverStyle, overlay))
              setAttachState('attached')
            },
            onFailure: () => { setAttachState('failed') },
          }).then((handle) => { dispose = handle.dispose })
        })
        .catch(() => { if (!c.signal.aborted) setAttachState('failed') })
    }
    const b = new LngLatBounds()
    fixes.forEach((f) => b.extend([f.lng, f.lat]))
    m.on('load', () => {
      m.resize()
      if (fixes.length > 0) m.fitBounds(b, { padding: 32, maxZoom: 16, duration: 0 })
    })
    return () => {
      c.abort()
      if (dispose) dispose()
      m.getCanvas().removeEventListener('webglcontextlost', onLost)
      m.remove()
      mapRef.current = null
      delete (window as unknown as { __locationMap?: MlMap }).__locationMap
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [overlay])

  // The container must exist while the attach is pending, so the map can be created and
  // verified in it. Once the attach fails (bad package, broken Range, lost context) the
  // whole map is removed from the page: the list and TrailPlot remain.
  if (webglFailed || fixes.length === 0 || attachState === 'failed') return null
  return (
    <div
      className="mt-3"
      data-testid="location-map"
      data-map-attached={attachState === 'attached' ? 'yes' : 'no'}
      data-accuracy-circles={String(overlay.circleCount)}
      data-trail-points={String(overlay.trail.features.length ? fixes.length : 0)}
    >
      <div ref={el} className="h-48 w-full overflow-hidden rounded-lg border border-line" />
      <p className="mt-1 text-[11px] text-ink-3">{t('device.locationMapHint')}</p>
    </div>
  )
}

/** withOverlay appends the fix/trail/circle layers to the verified package style. */
function withOverlay(serverStyle: StyleSpecification, o: { trail: unknown; fixes: unknown; circles: unknown }): StyleSpecification {
  const sources = { ...(serverStyle.sources ?? {}) } as Record<string, unknown>
  sources['fix-trail'] = { type: 'geojson', data: o.trail }
  sources['fix-points'] = { type: 'geojson', data: o.fixes }
  sources['fix-circles'] = { type: 'geojson', data: o.circles }
  return {
    ...serverStyle,
    sources: sources as never,
    layers: [
      ...(serverStyle.layers ?? []),
      { id: 'fix-accuracy-fill', type: 'fill', source: 'fix-circles', paint: { 'fill-color': '#2f6f9f', 'fill-opacity': 0.15 } },
      { id: 'fix-accuracy-edge', type: 'line', source: 'fix-circles', paint: { 'line-color': '#2f6f9f', 'line-width': 1 } },
      { id: 'fix-trail-line', type: 'line', source: 'fix-trail', layout: { 'line-join': 'round' }, paint: { 'line-color': '#2f6f9f', 'line-width': 1.5, 'line-dasharray': [4, 3] } },
      { id: 'fix-points-dot', type: 'circle', source: 'fix-points', paint: { 'circle-radius': 4, 'circle-color': '#1f7a4d' } },
    ] as never,
  }
}

/** Scale-free SVG trail: fixes plotted in their own bounding box, oldest → newest. */
function TrailPlot({ fixes }: { fixes: ApiDeviceLocation[] }) {
  const { t } = useTranslation()
  const w = 720
  const h = 180
  const pad = 16
  const lats = fixes.map((f) => f.lat)
  const lngs = fixes.map((f) => f.lng)
  const minLat = Math.min(...lats); const maxLat = Math.max(...lats)
  const minLng = Math.min(...lngs); const maxLng = Math.max(...lngs)
  const spanLat = Math.max(maxLat - minLat, 1e-4)
  const spanLng = Math.max(maxLng - minLng, 1e-4)
  const x = (lng: number) => pad + ((lng - minLng) / spanLng) * (w - 2 * pad)
  const y = (lat: number) => h - pad - ((lat - minLat) / spanLat) * (h - 2 * pad)
  const pts = fixes.map((f) => `${x(f.lng).toFixed(1)},${y(f.lat).toFixed(1)}`)
  const last = fixes[fixes.length - 1]
  return (
    <div className="mt-3">
      <svg viewBox={`0 0 ${w} ${h}`} className="h-40 w-full rounded-lg border border-line bg-sunken" role="img" aria-label={t('device.locationPlot')} data-testid="location-trail">
        <line x1={pad} y1={h - pad} x2={w - pad} y2={h - pad} className="stroke-line-strong" strokeWidth="1" />
        <line x1={pad} y1={pad} x2={pad} y2={h - pad} className="stroke-line-strong" strokeWidth="1" />
        {fixes.length > 1 && <polyline points={pts.join(' ')} fill="none" className="stroke-info" strokeWidth="1.5" strokeDasharray="4 3" />}
        {fixes.slice(0, -1).map((f, i) => (
          <circle key={i} cx={x(f.lng)} cy={y(f.lat)} r="3.5" className="fill-info/50" />
        ))}
        <circle cx={x(last.lng)} cy={y(last.lat)} r="5" className="fill-ok" />
        <text x={x(last.lng) + 8} y={y(last.lat) - 8} className="fill-ink-2 text-[11px]">{t('device.locationLatest')}</text>
      </svg>
      <p className="mt-1 text-[11px] text-ink-3">{t('device.locationPlotHint')}</p>
    </div>
  )
}
