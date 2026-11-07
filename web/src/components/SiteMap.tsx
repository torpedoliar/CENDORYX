import { useEffect, useRef, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { LngLatBounds, Map as MlMap, Marker, setWorkerUrl, type StyleSpecification } from 'maplibre-gl'
import workerSrc from 'maplibre-gl/dist/maplibre-gl-worker.mjs?raw'
import 'maplibre-gl/dist/maplibre-gl.css'
import { Box, Maximize2, Minus, Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { usePrefs } from '../lib/prefs'
import { cx } from './ui'
import geo from '../mock/geo-sea.json'

// Embed the MapLibre worker as a Blob URL so the map also renders from a double-clicked file:// HTML
// and on air-gapped on-prem installs (no separate worker file to fetch).
// The worker bundle's only ES-module syntax is its trailing `export{…}`; strip it so it can run as a
// classic worker (module workers from blob: URLs are rejected on file:// origins). The URL ends in
// ".cjs" because MapLibre uses that suffix to choose a classic Worker.
const classicWorker = workerSrc.replace(/export\s*\{[^}]*\};?\s*(\/\/# sourceMappingURL=.*)?\s*$/, '')
setWorkerUrl(URL.createObjectURL(new Blob([classicWorker], { type: 'text/javascript' })) + '#.cjs')

export type MapSite = { id: string; name: string; lat: number; lng: number; total: number; online: number; worst: 'online' | 'warning' | 'danger' | 'offline' }

/**
 * Offline-first site map (ADR 0013). Mockup uses an embedded Natural Earth basemap so it works
 * without internet. Production: vector tiles (Cloud) or PMTiles Indonesia served by the server (on-prem).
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

const TILT_PITCH = 55
const TILT_BEARING = -20

export function SiteMap({ sites, onSelect, selected, className }: { sites: MapSite[]; onSelect: (id: string) => void; selected: string | null; className?: string }) {
  const { t } = useTranslation()
  const { theme } = usePrefs()
  const el = useRef<HTMLDivElement>(null)
  const map = useRef<MlMap | null>(null)
  const markers = useRef<{ m: Marker; root: Root }[]>([])
  const [view, setView] = useState(0)
  // 2D/3D: MapLibre tilts the same offline basemap into a perspective view. No terrain or
  // extrusions — those need external DEM/vector tiles, which the air-gapped install avoids.
  const [tilted, setTilted] = useState(false)

  const fit = (animate = true) => {
    if (!map.current || sites.length === 0) return
    const b = new LngLatBounds()
    sites.forEach((s) => b.extend([s.lng, s.lat]))
    // "Fit all" returns to the top-down view: a tilted camera and fitted bounds fight each other.
    setTilted(false)
    map.current.fitBounds(b, { padding: { top: 110, bottom: 50, left: 110, right: 110 }, maxZoom: 9, duration: animate ? 600 : 0, bearing: 0, pitch: 0 })
  }

  const toggleTilt = () => {
    const m = map.current
    if (!m) return
    const next = !tilted
    setTilted(next)
    m.easeTo({ pitch: next ? TILT_PITCH : 0, bearing: next ? TILT_BEARING : 0, duration: 600 })
  }

  useEffect(() => {
    if (!el.current) return
    const m = new MlMap({
      container: el.current, style: styleFor(theme), center: [110, -6.5], zoom: 4.6,
      attributionControl: false, dragRotate: true, pitchWithRotate: true, renderWorldCopies: false,
      maxBounds: [[85, -20], [150, 16]],
    })
    m.touchZoomRotate.disableRotation()
    map.current = m
    m.on('load', () => { fit(false); setView((v) => v + 1) })
    m.on('moveend', () => setView((v) => v + 1))
    return () => { markers.current.forEach((x) => x.root.unmount()); markers.current = []; m.remove(); map.current = null }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Restyle only when the theme actually changes (not on mount, while the first style is still loading).
  const appliedTheme = useRef(theme)
  useEffect(() => {
    const m = map.current
    if (!m || appliedTheme.current === theme) return
    appliedTheme.current = theme
    const apply = () => m.setStyle(styleFor(theme))
    if (m.isStyleLoaded()) apply()
    else m.once('load', apply)
  }, [theme])

  useEffect(() => {
    const m = map.current
    if (!m || view === 0) return
    const old = markers.current
    queueMicrotask(() => old.forEach((x) => x.root.unmount()))
    old.forEach((x) => x.m.remove())
    // Greedy pixel clustering: sites closer than 150 px on screen share one pin.
    const clusters: MapSite[][] = []
    const centers: { x: number; y: number }[] = []
    for (const s of sites) {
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
  }, [sites, selected, onSelect, view, t])

  return (
    <div className={cx('relative overflow-hidden', className)}>
      {/* explicit size: maplibre-gl.css sets .maplibregl-map { position: relative }, which defeats inset-0 */}
      <div ref={el} style={{ position: 'absolute', inset: 0, width: '100%', height: '100%' }} />
      <div className="absolute top-3 right-3 flex flex-col overflow-hidden rounded-ctl border border-line bg-surface shadow-sm">
        <MapBtn label={t('overview.zoomIn')} onClick={() => map.current?.zoomIn()}><Plus className="size-4" /></MapBtn>
        <MapBtn label={t('overview.zoomOut')} onClick={() => map.current?.zoomOut()}><Minus className="size-4" /></MapBtn>
        <MapBtn label={tilted ? t('overview.map2d') : t('overview.map3d')} onClick={toggleTilt} active={tilted}><Box className="size-4" /></MapBtn>
        <MapBtn label={t('overview.fitAll')} onClick={() => fit()}><Maximize2 className="size-3.5" /></MapBtn>
      </div>
      <div className="pointer-events-none absolute bottom-2 left-3 font-mono text-[10px] text-ink-3">{t('overview.mapNote')}</div>
    </div>
  )
}
function MapBtn({ label, onClick, active, children }: { label: string; onClick: () => void; active?: boolean; children: React.ReactNode }) {
  return <button aria-label={label} aria-pressed={active} title={label} onClick={onClick} className={cx('flex size-8 items-center justify-center border-b border-line last:border-0 hover:bg-sunken hover:text-ink', active ? 'bg-safety-soft text-safety-ink' : 'text-ink-2')}>{children}</button>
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
