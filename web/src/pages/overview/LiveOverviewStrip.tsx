import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { BellRing, CalendarClock, Package, Smartphone, Wifi, WifiOff, type LucideIcon } from 'lucide-react'
import { Button, Card, IconTile, Led, MechLabel, type Tone } from '../../components/ui'
import { fetchOverview, resolveApiBase, type ApiOverview } from '../../lib/api'
import { useSession } from '../../app/AuthSession'
import { formatUserError } from '../../lib/errors'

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
  const [failure, setFailure] = useState('')
  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      setCounts(await fetchOverview(base, { signal, credentials: 'include' }))
      setFailure('')
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'overview.live.error'))
    }
  }, [base, t])
  useEffect(() => {
    if (!base || !signedIn) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, base, signedIn])
  if (!base || !signedIn) return null
  const items: [label: string, value: number, icon: LucideIcon, tone: Tone][] = counts ? [
    [t('overview.live.devices'), counts.devices_total, Smartphone, 'neutral'],
    [t('overview.live.online'), counts.devices_online, Wifi, 'ok'],
    [t('overview.live.offline'), counts.devices_offline, WifiOff, counts.devices_offline > 0 ? 'warn' : 'neutral'],
    [t('overview.live.alertsOpen'), counts.alerts_open, BellRing, counts.alerts_open > 0 ? 'warn' : 'neutral'],
    [t('overview.live.activeShifts'), counts.shifts_active, CalendarClock, 'neutral'],
    [t('overview.live.appReleases'), counts.app_releases, Package, 'neutral'],
  ] : []
  return (
    <div className="px-4 sm:px-6">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <MechLabel>{t('overview.live.title')}</MechLabel>
        <Button size="sm" onClick={() => void load()}>{t('live.reload')}</Button>
      </div>
      {failure && <p role="alert" className="mb-2 rounded-ctl bg-danger-soft px-3 py-2 text-[13px] text-danger">{failure}</p>}
      {counts && (
        <div className="grid grid-cols-2 gap-3 md:grid-cols-3 2xl:grid-cols-6">
          {items.map(([label, value, Icon, tone]) => (
            <Card key={label} className="flex items-center gap-3 p-3 sm:p-4">
              <IconTile tone={tone} className="max-sm:hidden"><Icon className="size-5" /></IconTile>
              <div className="min-w-0">
                <div className="label-mech">{label}</div>
                <div className="mt-1 flex items-center gap-2 font-display text-[28px] leading-none font-semibold tnum">
                  {tone === 'ok' ? <Led tone="online" size={8} /> : tone === 'warn' ? <Led tone="warning" size={8} /> : null}
                  {value}
                </div>
              </div>
            </Card>
          ))}
        </div>
      )}
    </div>
  )
}
