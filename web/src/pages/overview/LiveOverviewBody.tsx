import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, ArrowRight, Building2, CheckCircle2, Circle, MapPin, X } from 'lucide-react'
import { Badge, Button, Card, Led, MechLabel } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { useSession } from '../../app/AuthSession'
import {
  fetchAlerts, fetchDevices, fetchGroups, fetchOverview, fetchPolicies, fetchSites, fetchTenant,
  resolveApiBase, type ApiAlert, type ApiDevice, type ApiGroup, type ApiOverview, type ApiPolicy, type ApiSite,
} from '../../lib/api'
import { formatAlertSummary } from '../../lib/errors'
import { fmtAgo } from '../../lib/format'
import { SiteMap, type MapSite } from '../../components/SiteMap'
import { LiveOverviewStrip } from './LiveOverviewStrip'

/**
 * The live landing page (ADR 0051 same-origin / API mode). It deliberately holds NO sample
 * data: only the server's counts (LiveOverviewStrip), the tenant's real sites and the open
 * alerts. When onboarding is incomplete or no devices are online yet, it shows a live
 * API-driven checklist instead of fake numbers.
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
  const [groups, setGroups] = useState<ApiGroup[] | null>(null)
  const [policies, setPolicies] = useState<ApiPolicy[] | null>(null)
  const [overview, setOverview] = useState<ApiOverview | null>(null)
  const [devices, setDevices] = useState<ApiDevice[] | null>(null)
  const [checklistDismissed, setChecklistDismissed] = useState(false)

  useEffect(() => {
    if (!live || !base) return
    const c = new AbortController()
    fetchTenant(base, c.signal).then((v) => { if (!c.signal.aborted) setTenantName(v.name) }).catch(() => {})
    fetchAlerts(base, { status: 'open', signal: c.signal }).then((v) => { if (!c.signal.aborted) setAlerts(v) }).catch(() => {})
    fetchSites(base, c.signal).then((v) => { if (!c.signal.aborted) setSites(v.sites) }).catch(() => { if (!c.signal.aborted) setSites([]) })
    fetchGroups(base, c.signal, 'include').then((v) => { if (!c.signal.aborted) setGroups(v.groups) }).catch(() => { if (!c.signal.aborted) setGroups([]) })
    fetchPolicies(base, { signal: c.signal, credentials: 'include' }).then((v) => { if (!c.signal.aborted) setPolicies(v.policies) }).catch(() => { if (!c.signal.aborted) setPolicies([]) })
    fetchOverview(base, { signal: c.signal, credentials: 'include' }).then((v) => { if (!c.signal.aborted) setOverview(v) }).catch(() => {})
    void (async () => {
      // The map's per-site counts need the fleet; page with the same cap the reports panel
      // uses so a very large fleet cannot stall the landing page.
      try {
        const all: ApiDevice[] = []
        let token = ''
        for (let page = 0; page < 10; page++) {
          const r = await fetchDevices(base, { pageSize: 100, pageToken: token || undefined, signal: c.signal, credentials: 'include' })
          all.push(...r.devices)
          token = r.next_page_token
          if (!token) break
        }
        if (!c.signal.aborted) setDevices(all)
      } catch { /* counts stay absent; the basemap and site pins still render */ }
    })()
    return () => c.abort()
  }, [live, base])

  const mapSites: MapSite[] = useMemo(() => {
    if (!sites) return []
    const fleet = devices ?? []
    return sites
      .filter((s) => s.latitude != null && s.longitude != null)
      .map((s) => {
        const own = fleet.filter((d) => d.site_id === s.id)
        const online = own.filter((d) => d.connection_state === 'online').length
        const attention = own.some((d) => (d.attention_reasons?.length ?? 0) > 0 || ['noncompliant', 'non_compliant', 'failed'].includes(d.compliance_state))
        const worst: MapSite['worst'] = attention ? 'warning' : own.length > 0 && online === 0 ? 'offline' : 'online'
        return { id: s.id, name: s.name, lat: s.latitude!, lng: s.longitude!, total: own.length, online, worst }
      })
  }, [sites, devices])

  const checklistSteps = useMemo(() => {
    if (!overview || !sites || !groups || !policies) return null
    const step1 = sites.length > 0 && groups.length > 0
    const step2 = policies.some((p) => p.published_version != null)
    const step3 = overview.devices_total > 0
    const step4 = overview.devices_online > 0
    return [
      { key: 'siteGroup' as const, done: step1, to: (sites.length === 0 ? '/organization' : '/groups') as '/organization' | '/groups' },
      { key: 'policy' as const, done: step2, to: '/policies' as const },
      { key: 'enroll' as const, done: step3, to: '/enrollment' as const },
      { key: 'online' as const, done: step4, to: '/devices' as const },
    ]
  }, [overview, sites, groups, policies])

  const completedSteps = checklistSteps ? checklistSteps.filter((s) => s.done).length : 0
  const showChecklist = !checklistDismissed && checklistSteps != null && overview != null && (overview.devices_online === 0 || completedSteps < checklistSteps.length)

  return (
    <div className="pb-8">
      <LiveOverviewStrip />
      <PageHeader
        title={t('overview.title')}
        subtitle={tenantName ? t('overview.subtitle', { tenant: tenantName }) : ''}
      />

      {showChecklist && checklistSteps && (
        <div className="px-4 sm:px-6" data-testid="live-onboarding-checklist">
          <Card className="p-4 sm:p-5">
            <div className="flex items-center gap-2">
              <MechLabel>{t('overview.liveBody.getStarted')}</MechLabel>
              <Badge tone={completedSteps === checklistSteps.length ? 'ok' : 'info'}>
                {t('overview.liveBody.checklist.progress', { done: completedSteps, total: checklistSteps.length })}
              </Badge>
              <button
                type="button"
                aria-label={t('common.close')}
                data-testid="onboarding-checklist-dismiss"
                onClick={() => setChecklistDismissed(true)}
                className="ml-auto flex size-7 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>
            <ol className="mt-3 grid gap-2.5 md:grid-cols-2">
              {checklistSteps.map((step, i) => (
                <li
                  key={step.key}
                  data-testid={`onboarding-step-${i + 1}`}
                  data-done={step.done ? 'true' : 'false'}
                  className="flex flex-wrap items-start gap-3 rounded-ctl border border-line bg-surface px-3.5 py-2.5 sm:flex-nowrap"
                >
                  {step.done
                    ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />
                    : <Circle className="mt-0.5 size-4 shrink-0 text-ink-3" aria-hidden />}
                  <div className="min-w-0 flex-1">
                    <div className="text-[13px] font-semibold text-ink">
                      {i + 1}. {t(`overview.liveBody.checklist.${step.key}.title`)}
                    </div>
                    <p className="mt-0.5 text-[13px] text-ink-3">
                      {t(`overview.liveBody.checklist.${step.key}.hint`)}
                    </p>
                  </div>
                  <Link to={step.to} className="shrink-0">
                    <Button size="sm" variant={step.done ? 'ghost' : 'secondary'}>
                      {t(`overview.liveBody.checklist.${step.key}.cta`)}
                      <ArrowRight className="size-3.5" />
                    </Button>
                  </Link>
                </li>
              ))}
            </ol>
          </Card>
        </div>
      )}

      <div className="mt-4 px-4 sm:px-6">
        <Card className="overflow-hidden">
          <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3 sm:px-5">
            <h2 className="text-[15px] font-semibold">{t('overview.map')}</h2>
            <span className="font-mono text-[12px] text-ink-3">{t('overview.sitesN', { n: mapSites.length })}</span>
            {sites != null && mapSites.length < sites.length &&
              <span className="text-[13px] text-ink-3">{t('overview.liveBody.noCoords', { n: sites.length - mapSites.length })}</span>}
          </div>
          <SiteMap sites={mapSites} selected={null} onSelect={() => { /* pins are informational on this screen */ }} className="h-[380px]" />
        </Card>
      </div>

      <div className="mt-4 grid gap-4 px-4 sm:px-6 lg:grid-cols-2">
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
                  {sites.map((s) => {
                    // Status is LED + words from the site's real devices, never a fixed colour.
                    const own = (devices ?? []).filter((d) => d.site_id === s.id)
                    const online = own.filter((d) => d.connection_state === 'online').length
                    return (
                      <li key={s.id} className="flex flex-wrap items-center gap-2 py-2 text-[14px]">
                        <span className="font-medium">{s.name}</span>
                        <span className="ml-auto flex items-center gap-2 text-[13px] text-ink-2">
                          {devices == null
                            ? t('live.loading')
                            : own.length === 0
                              ? t('overview.liveBody.siteEmpty')
                              : <><Led tone={online > 0 ? 'online' : 'offline'} size={7} />{t('overview.onlineOf', { on: online, total: own.length })}</>}
                        </span>
                        <span className="font-mono text-[12px] text-ink-3">{s.time_zone}</span>
                      </li>
                    )
                  })}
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
                        <span className="mt-1"><Led tone={a.severity === 'critical' ? 'danger' : a.severity === 'warning' ? 'warning' : 'info'} size={7} /></span>
                        <div className="min-w-0">
                          <div className="text-[13px] text-ink"><span className="mr-1.5 font-semibold">{t('severity.' + a.severity, { defaultValue: a.severity })}</span>{formatAlertSummary(a, t)}</div>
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