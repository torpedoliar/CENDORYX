import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { fetchDeviceLocations, type ApiDeviceLocation } from '../../lib/api'
import { fmtAgo, fmtDateTime } from '../../lib/format'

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
  const [failure, setFailure] = useState(false)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async (signal?: AbortSignal) => {
    setBusy(true)
    setFailure(false)
    try {
      const v = await fetchDeviceLocations(base, deviceId, { credentials, signal })
      if (!signal?.aborted) setFixes(v)
    } catch {
      if (!signal?.aborted) setFailure(true)
    } finally {
      if (!signal?.aborted) setBusy(false)
    }
  }, [base, deviceId, credentials])

  useEffect(() => {
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load])

  return (
    <div className="mt-4" aria-label={t('device.locationTitle')}>
      <Card className="p-5">
        <div className="flex flex-wrap items-center gap-2">
          <MechLabel>{t('device.locationTitle')}</MechLabel>
          <Badge tone="ok">{t('shell.live')}</Badge>
          {fixes && fixes.length > 0 && <span className="text-[12px] text-ink-3">{t('device.locationCount', { n: fixes.length })}</span>}
          <Button size="sm" className="ml-auto" onClick={() => void load()} disabled={busy}>{t('live.reload')}</Button>
        </div>
        <p className="mt-1 text-[12px] text-ink-3">{t('device.locationHint')}</p>
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{t('device.locationError')}</p>}
        {!failure && fixes == null && <p className="mt-3 text-[13px] text-ink-3">{t('device.locationLoading')}</p>}
        {!failure && fixes != null && fixes.length === 0 && <p className="mt-3 text-[13px] text-ink-3">{t('device.locationEmpty')}</p>}
        {!failure && fixes != null && fixes.length > 0 &&
          <>
            <TrailPlot fixes={fixes} />
            <ul className="mt-3 divide-y divide-line/60 text-[12.5px]">
              {fixes.slice(0, 12).map((f, i) => (
                <li key={f.occurred_at + i} className="flex flex-wrap items-baseline gap-x-4 gap-y-0.5 py-1.5">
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
      <svg viewBox={`0 0 ${w} ${h}`} className="h-40 w-full rounded-lg border border-line bg-sunken" role="img" aria-label={t('device.locationPlot')}>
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
