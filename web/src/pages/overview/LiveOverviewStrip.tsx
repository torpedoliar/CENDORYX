import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel } from '../../components/ui'
import { fetchOverview, resolveApiBase, type ApiOverview } from '../../lib/api'
import { useSession } from '../../app/AuthSession'

/**
 * The landing page's real numbers. The sample cards below keep their own (clearly
 * sample) data and animation; this strip is the server's answer and is never jittered.
 */
export function LiveOverviewStrip() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const signedIn = mode === 'api' && admin != null
  const [counts, setCounts] = useState<ApiOverview | null>(null)
  const [failure, setFailure] = useState(false)
  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      setCounts(await fetchOverview(base, { signal, credentials: 'include' }))
      setFailure(false)
    } catch {
      if (!signal?.aborted) setFailure(true)
    }
  }, [base])
  useEffect(() => {
    if (!base || !signedIn) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, base, signedIn])
  if (!base || !signedIn) return null
  const items: [string, string, string?][] = counts ? [
    [t('overview.live.devices'), String(counts.devices_total)],
    [t('overview.live.online'), String(counts.devices_online), 'ok'],
    [t('overview.live.offline'), String(counts.devices_offline), counts.devices_offline > 0 ? 'warn' : undefined],
    [t('overview.live.alertsOpen'), String(counts.alerts_open), counts.alerts_open > 0 ? 'warn' : undefined],
    [t('overview.live.activeShifts'), String(counts.shifts_active)],
    [t('overview.live.appReleases'), String(counts.app_releases)],
  ] : []
  return (
    <div className="px-4 pt-4 sm:px-6 sm:pt-5">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3 sm:px-5">
          <MechLabel>{t('overview.live.title')}</MechLabel>
          <Badge tone="ok">{t('shell.live')}</Badge>
          <span className="text-[13px] text-ink-3">{t('overview.live.hint')}</span>
          <Button size="sm" className="ml-auto" onClick={() => void load()}>{t('live.reload')}</Button>
        </div>
        {failure && <p role="alert" className="px-4 py-2 text-[13px] text-danger sm:px-5">{t('overview.live.error')}</p>}
        {counts && (
          <div className="grid grid-cols-2 divide-line sm:grid-cols-3 lg:grid-cols-6">
            {items.map(([label, value, tone]) => (
              <div key={label} className="border-b border-line px-4 py-3 last:border-0 sm:px-5 lg:border-b-0 lg:border-r lg:last:border-r-0">
                <div className="label-mech">{label}</div>
                <div className="mt-1 flex items-center gap-2 font-display text-[26px] leading-none font-semibold tnum">
                  {tone === 'ok' ? <Led tone="online" size={7} /> : tone === 'warn' ? <Led tone="warning" size={7} /> : null}
                  {value}
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  )
}
