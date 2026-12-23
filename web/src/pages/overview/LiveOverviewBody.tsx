import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, ArrowRight, Building2, CheckCircle2, Circle, CircleHelp, MapPin, ShieldAlert, X } from 'lucide-react'
import { Badge, Button, Card, Led, MechLabel, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { useSession } from '../../app/AuthSession'
import {
  fetchAlerts, fetchDevices, fetchGroups, fetchLicense, fetchOverview, fetchPolicies, fetchSites, fetchTenant,
  resolveApiBase, type ApiAlert, type ApiDevice, type ApiGroup, type ApiLicense, type ApiOverview, type ApiPolicy, type ApiSite,
} from '../../lib/api'
import { formatAlertSummary } from '../../lib/errors'
import { fmtAgo } from '../../lib/format'
import { ENROLLMENT_ISSUE_ROLES, POLICY_WRITE_ROLES } from '../../lib/roles'
import { licenseBlocksEnrollment, licenseWriteState, KNOWN_LICENSE_STATES } from '../../lib/licenseReadiness'
import { SiteMap, type MapSite } from '../../components/SiteMap'
import { hasValidSiteCoords } from '../../lib/siteMapCamera'
import { LicenseReminderBanners } from '../../components/LicenseReminderBanners'
import { LiveOverviewStrip } from './LiveOverviewStrip'
import { OverviewTabs } from '../../app/AppTabs'

/** Where a checklist step sends the admin; the typed router rejects a union target. */
type StepLink =
  | { to: '/organization' | '/groups' | '/enrollment' | '/devices' }
  | { to: '/groups/$groupId'; groupId: string }

function StepCta({ step, labelKey, link, done, action, t }: {
  step: number
  labelKey: string
  link: StepLink
  done: boolean
  action: boolean
  t: TFunction
}) {
  // When the permission is not proven the CTA becomes labelled navigation, not a dead primary
  // button: the destination stays reachable and the label says what it actually opens.
  const inner = (
    <Button size="sm" variant={done || !action ? 'ghost' : 'secondary'}>
      {t(`overview.liveBody.checklist.${labelKey}`)}
      <ArrowRight className="size-3.5" />
    </Button>
  )
  return link.to === '/groups/$groupId'
    ? <Link to={link.to} params={{ groupId: link.groupId }} search={{ tab: 'kiosk' }} className="shrink-0" data-testid={action ? `onboarding-step-${step}-action` : undefined}>{inner}</Link>
    : <Link to={link.to} className="shrink-0" data-testid={action ? `onboarding-step-${step}-action` : undefined}>{inner}</Link>
}

/**
 * The landing page (ADR 0051 same-origin / API mode). It deliberately holds NO sample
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
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [licenseUnread, setLicenseUnread] = useState(false)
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
    // The checklist never guesses permissions from the state name: unreadable stays unknown.
    fetchLicense(base, { signal: c.signal, credentials: 'include' })
      .then((v) => { if (!c.signal.aborted) setLicense(v) })
      .catch(() => { if (!c.signal.aborted) setLicenseUnread(true) })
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
      .filter((s) => hasValidSiteCoords(s.latitude, s.longitude))
      .map((s) => {
        const own = fleet.filter((d) => d.site_id === s.id)
        const online = own.filter((d) => d.connection_state === 'online').length
        const attention = own.some((d) => (d.attention_reasons?.length ?? 0) > 0 || ['noncompliant', 'non_compliant', 'failed'].includes(d.compliance_state))
        const worst: MapSite['worst'] = attention ? 'warning' : own.length > 0 && online === 0 ? 'offline' : 'online'
        return { id: s.id, name: s.name, lat: s.latitude!, lng: s.longitude!, total: own.length, online, worst }
      })
  }, [sites, devices])

  /** The license step: what the server says, and what the admin may do about it. */
  const licenseStep = useMemo(() => {
    // Unknown covers every case where the answer is not authoritative: the read failed, or
    // the server itself could not evaluate the license (unavailable) / sent a state this
    // build does not know. None of those is "ready" and none is an activation warning.
    const known = license != null && KNOWN_LICENSE_STATES.has(license.state)
    if (licenseUnread || (license != null && !known)) return { k: 'unknown' as const, done: false }
    if (!license) return null
    if (license.writes_blocked) return { k: 'readonly' as const, done: false }
    if (license.strict_unlicensed && license.state === 'unlicensed') return { k: 'required' as const, done: false }
    // Warning states never block the next step; they only keep the badge showing.
    const warn = license.state === 'grace' || license.state === 'unlicensed' || license.legacy_v1 === true
    if (warn) return { k: 'warn' as const, done: true }
    return { k: 'ready' as const, done: license.state === 'valid' || license.state === 'none' }
  }, [license, licenseUnread])

  // Unknown never grants a write permission: the dashboard must not assume the server will
  // accept a mutation it could not vouch for.
  const licenseKnown = licenseStep != null && licenseStep.k !== 'unknown'
  // Enrollment needs enrollment.issue (owner/admin) and a license that permits new devices;
  // without both the step stays a read-only link, never an action CTA.
  const isViewerEnrollment = admin == null || !ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const canWritePolicy = licenseKnown && admin != null && POLICY_WRITE_ROLES.has(admin.role) && licenseWriteState(license, licenseUnread) === 'ok'
  const canEnroll = licenseKnown && !isViewerEnrollment && licenseWriteState(license, licenseUnread) === 'ok' && !licenseBlocksEnrollment(license)
  const canOpenSettings = licenseKnown && Boolean(admin?.instance_admin)

  const checklistSteps = useMemo(() => {
    if (!overview || !sites || !groups || !policies || !licenseStep) return null
    const step2 = policies.some((p) => p.published_version != null)
    const step3 = overview.devices_total > 0
    const step4 = overview.devices_online > 0
    // Kiosk lives on the group: one group is a direct link, none starts at the Groups list
    // (a site is created there); Organization is only for a tenant that has no site at all.
    const kiosk: StepLink = sites.length === 0
      ? { to: '/organization' }
      : groups.length === 1 ? { to: '/groups/$groupId', groupId: groups[0].id } : { to: '/groups' }
    return [
      { key: 'license' as const, done: licenseStep.done, action: false, link: null, label: 'license' },
      // The label names the destination, never a deeper screen the click does not open.
      { key: 'kioskPolicy' as const, done: step2, action: canWritePolicy, link: kiosk, label: kiosk.to === '/organization' ? 'kioskPolicyNoSite' : kiosk.to === '/groups' ? (groups.length === 0 ? 'kioskPolicyNoGroup' : 'kioskPolicyManyGroups') : 'kioskPolicy' },
      { key: 'enroll' as const, done: step3, action: canEnroll, link: { to: '/enrollment' } as const, label: 'enroll' },
      { key: 'online' as const, done: step4, action: true, link: { to: '/devices' } as const, label: 'online' },
    ]
  }, [overview, sites, groups, policies, licenseStep, canWritePolicy, canEnroll])

  const completedSteps = checklistSteps ? checklistSteps.filter((s) => s.done).length : 0
  const nextStep = checklistSteps?.find((s) => !s.done)?.key
  const showChecklist = !checklistDismissed && checklistSteps != null && overview != null && (overview.devices_online === 0 || completedSteps < checklistSteps.length)

  const licenseSignal = licenseStep && licenseStep.k !== 'ready'
    ? {
        warn: { testid: 'onboarding-license-warning', tone: 'warn' as const, icon: <AlertTriangle className="size-3.5" aria-hidden />, key: 'warn' },
        readonly: { testid: 'onboarding-license-readonly', tone: 'danger' as const, icon: <ShieldAlert className="size-3.5" aria-hidden />, key: 'readonly' },
        required: { testid: 'onboarding-license-required', tone: 'warn' as const, icon: <ShieldAlert className="size-3.5" aria-hidden />, key: 'required' },
        unknown: { testid: 'onboarding-license-unknown', tone: 'neutral' as const, icon: <CircleHelp className="size-3.5" aria-hidden />, key: 'unknown' },
      }[licenseStep.k]
    : null

  return (
    <div className="pb-8">
      <LicenseReminderBanners license={license} />
      <PageHeader
        title={t('overview.title')}
        subtitle={tenantName ? t('overview.subtitle', { tenant: tenantName }) : ''}
      />
      <div className="mb-4"><OverviewTabs /></div>
      <div className="mb-4"><LiveOverviewStrip /></div>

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
              {licenseSignal && (
                <li
                  data-testid={licenseSignal.testid}
                  className="flex flex-wrap items-start gap-3 rounded-ctl border border-line bg-surface px-3.5 py-2.5 sm:flex-nowrap md:col-span-2"
                >
                  <span className="mt-0.5 shrink-0">{licenseSignal.icon}</span>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2 text-[13px] font-semibold text-ink">
                      {t('overview.liveBody.license.title')}
                      <Badge tone={licenseSignal.tone}>{t(`overview.liveBody.license.${licenseSignal.key}`)}</Badge>
                    </div>
                    <p className="mt-0.5 text-[13px] text-ink-3">{t(`overview.liveBody.license.hint.${licenseSignal.key}`)}</p>
                  </div>
                  {canOpenSettings && (
                    <Link to="/settings" className="shrink-0" data-testid="onboarding-license-settings">
                      <Button size="sm" variant="secondary">
                        {t('overview.liveBody.license.cta')}
                        <ArrowRight className="size-3.5" />
                      </Button>
                    </Link>
                  )}
                </li>
              )}
              {checklistSteps.map((step, i) => (
                <li
                  key={step.key}
                  data-testid={`onboarding-step-${i + 1}`}
                  data-done={step.done ? 'true' : 'false'}
                  data-active={step.key === nextStep ? 'true' : 'false'}
                  aria-current={step.key === nextStep ? 'step' : undefined}
                  className={cx(
                    'flex flex-wrap items-start gap-3 rounded-ctl border bg-surface px-3.5 py-2.5 sm:flex-nowrap',
                    step.key === nextStep ? 'border-line-strong' : 'border-line',
                  )}
                >
                  {step.done
                    ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />
                    : <Circle className={cx('mt-0.5 size-4 shrink-0', step.key === nextStep ? 'text-ink' : 'text-ink-3')} aria-hidden />}
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2 text-[13px] font-semibold text-ink">
                      {i + 1}. {t(`overview.liveBody.checklist.${step.key}.title`)}
                      {step.key === nextStep && <Badge tone="info">{t('overview.liveBody.nextStep')}</Badge>}
                    </div>
                    <p className="mt-0.5 text-[13px] text-ink-3">
                      {t(`overview.liveBody.checklist.${step.label}.hint`, {
                        defaultValue: t(`overview.liveBody.checklist.${step.key}.hint`),
                      })}
                    </p>
                  </div>
                  {step.link && (
                    <StepCta step={i + 1} labelKey={`${step.label}.${step.action ? 'cta' : 'viewCta'}`} link={step.link} done={step.done} action={step.action} t={t} />
                  )}
                </li>
              ))}
            </ol>
          </Card>
        </div>
      )}

      <div className="mt-4 px-4 sm:px-6">        <Card className="overflow-hidden">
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