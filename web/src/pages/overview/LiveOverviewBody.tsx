import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Building2, MapPin, Rocket } from 'lucide-react'
import { Badge, Button, Card, Led, MechLabel } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { useSession } from '../../app/AuthSession'
import { fetchAlerts, fetchOverview, fetchSites, fetchTenant, resolveApiBase, type ApiAlert, type ApiSite } from '../../lib/api'
import { fmtAgo } from '../../lib/format'
import { LiveOverviewStrip } from './LiveOverviewStrip'

/**
 * The live landing page (ADR 0051 same-origin / API mode). It deliberately holds NO sample
 * data: only the server's counts (LiveOverviewStrip), the tenant's real sites and the open
 * alerts. When the fleet is empty it shows the bootstrap next step instead of fake numbers.
 * Demo mode renders the labelled sample page separately in OverviewPage.
 */
export function LiveOverviewBody() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && admin != null && base != null

  const [tenantName, setTenantName] = useState<string | null>(null)
  const [alerts, setAlerts] = useState<ApiAlert[] | null>(null)
  const [sites, setSites] = useState<ApiSite[] | null>(null)
  const [overview, setOverview] = useState<{ devices_total: number } | null>(null)

  useEffect(() => {
    if (!live || !base) return
    const c = new AbortController()
    fetchTenant(base, c.signal).then((v) => { if (!c.signal.aborted) setTenantName(v.name) }).catch(() => {})
    fetchAlerts(base, { status: 'open', signal: c.signal }).then((v) => { if (!c.signal.aborted) setAlerts(v) }).catch(() => {})
    fetchSites(base, c.signal).then((v) => { if (!c.signal.aborted) setSites(v.sites) }).catch(() => {})
    fetchOverview(base, { signal: c.signal, credentials: 'include' }).then((v) => { if (!c.signal.aborted) setOverview(v) }).catch(() => {})
    return () => c.abort()
  }, [live, base])

  const emptyFleet = overview != null && overview.devices_total === 0 && (sites?.length ?? 0) === 0

  return (
    <div className="pb-8">
      <LiveOverviewStrip />
      <PageHeader
        title={t('overview.title')}
        subtitle={tenantName ? t('overview.subtitle', { tenant: tenantName }) : ''}
      />

      {emptyFleet && (
        <div className="px-6">
          <Card className="p-5">
            <div className="flex items-center gap-2">
              <MechLabel>{t('overview.liveBody.getStarted')}</MechLabel>
              <Badge tone="ok">{t('shell.live')}</Badge>
            </div>
            <ol className="mt-3 space-y-1.5 text-[13px] text-ink-2">
              <li>1. {t('overview.liveBody.step1')}</li>
              <li>2. {t('overview.liveBody.step2')}</li>
              <li>3. {t('overview.liveBody.step3')}</li>
            </ol>
            <div className="mt-4 flex flex-wrap gap-2">
              <Link to="/enrollment"><Button variant="primary"><Rocket className="size-4" />{t('overview.liveBody.enroll')}</Button></Link>
              <Link to="/policies"><Button variant="secondary">{t('overview.liveBody.policies')}</Button></Link>
            </div>
          </Card>
        </div>
      )}

      <div className="mt-4 grid gap-4 px-6 lg:grid-cols-2">
        <Card className="p-5">
          <div className="flex items-center gap-2">
            <Building2 className="size-4 text-ink-3" />
            <MechLabel>{t('overview.liveBody.sites')}</MechLabel>
            {sites != null && <Badge tone="neutral">{String(sites.length)}</Badge>}
          </div>
          {sites == null
            ? <p className="mt-3 text-[13px] text-ink-3">{t('live.loading')}</p>
            : sites.length === 0
              ? <p className="mt-3 flex items-start gap-2 text-[13px] text-ink-3"><MapPin className="mt-0.5 size-4 shrink-0" />{t('overview.liveBody.noSites')}</p>
              : <ul className="mt-3 divide-y divide-line/60">
                  {sites.map((s) => (
                    <li key={s.id} className="flex items-center gap-2 py-2 text-[14px]">
<Led tone="offline" size={7} />
                    <span className="font-medium">{s.name}</span>
                      <span className="ml-auto font-mono text-[12px] text-ink-3">{s.time_zone}</span>
                    </li>
                  ))}
                </ul>}
        </Card>

        <Card className="p-5">
          <div className="flex items-center gap-2">
            <AlertTriangle className="size-4 text-safety-ink" />
            <MechLabel>{t('overview.liveBody.attention')}</MechLabel>
            {alerts != null && alerts.length > 0 && <Badge tone={alerts.some((a) => a.severity === 'critical') ? 'danger' : 'warn'}>{String(alerts.length)}</Badge>}
          </div>
          {alerts == null
            ? <p className="mt-3 text-[13px] text-ink-3">{t('live.loading')}</p>
            : alerts.length === 0
              ? <p className="mt-3 text-[13px] text-ink-3">{t('overview.liveBody.noAlerts')}</p>
              : <>
                  <ul className="mt-3 divide-y divide-line/60">
                    {alerts.slice(0, 8).map((a) => (
                      <li key={a.id} className="flex items-start gap-2 py-2">
                        <Led tone={a.severity === 'critical' ? 'danger' : a.severity === 'warning' ? 'warning' : 'info'} size={7} />
                        <div className="min-w-0">
                          <div className="text-[13px] text-ink">{a.summary}</div>
                          <div className="font-mono text-[11.5px] text-ink-3">{t('overview.liveBody.raised')} {fmtAgo(Date.parse(a.raised_at))}</div>
                        </div>
                      </li>
                    ))}
                  </ul>
                  <Link to="/alerts" className="mt-3 inline-block text-[13px] text-ink-2 underline-offset-2 hover:text-ink hover:underline">{t('overview.liveBody.viewAlerts')}</Link>
                </>}
        </Card>
      </div>
    </div>
  )
}