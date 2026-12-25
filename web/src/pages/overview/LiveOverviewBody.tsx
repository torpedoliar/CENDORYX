import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Link } from '@tanstack/react-router'
import { ArrowRight, Building2, CheckCircle2, Circle, MapPin, X } from 'lucide-react'
import { Badge, Button, Card, Led, MechLabel, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { useSession } from '../../app/AuthSession'
import {
  fetchAlerts, fetchDevices, fetchGroups, fetchInstanceHealth, fetchLicense, fetchOverview, fetchPolicies, fetchSites, fetchTenant,
  resolveApiBase, type ApiDevice, type ApiGroup, type ApiLicense, type ApiOverview, type ApiPolicy, type ApiSite,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { ENROLLMENT_ISSUE_ROLES, POLICY_WRITE_ROLES } from '../../lib/roles'
import { licenseBlocksEnrollment, licenseWriteState, KNOWN_LICENSE_STATES } from '../../lib/licenseReadiness'
import { SiteMap, type MapSite } from '../../components/SiteMap'
import { hasValidSiteCoords } from '../../lib/siteMapCamera'
import { actionsPending, buildActionItems, type ActionSources, type Source } from './actionItems'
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
 * data: what needs action (actionItems), the server's counts (LiveOverviewStrip) and the
 * tenant's real sites. When onboarding is incomplete or no devices are online yet, it shows a live
 * API-driven checklist instead of fake numbers.
 * Demo mode renders the labelled sample page separately in OverviewPage.
 */
export function LiveOverviewBody() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && admin != null && base != null
  const instanceAdmin = Boolean(admin?.instance_admin)

  const [tenantName, setTenantName] = useState<string | null>(null)
  const [sites, setSites] = useState<ApiSite[] | null>(null)
  const [groups, setGroups] = useState<ApiGroup[] | null>(null)
  const [policies, setPolicies] = useState<ApiPolicy[] | null>(null)
  const [overview, setOverview] = useState<ApiOverview | null>(null)
  const [devices, setDevices] = useState<ApiDevice[] | null>(null)
  const [license, setLicense] = useState<ApiLicense | null>(null)
  // Kept with its reason so the "could not check" row can say why.
  const [licenseFailure, setLicenseFailure] = useState<{ failed: unknown } | null>(null)
  const licenseUnread = licenseFailure !== null
  const [sources, setSources] = useState<Pick<ActionSources, 'devices' | 'alerts' | 'policies' | 'health'>>({ devices: null, alerts: null, policies: null, health: null })
  const [attempt, setAttempt] = useState(0)
  const [checklistDismissed, setChecklistDismissed] = useState(false)

  useEffect(() => {
    if (!live || !base) return
    const c = new AbortController()
    const set = <K extends keyof typeof sources>(key: K, value: (typeof sources)[K]) => {
      if (!c.signal.aborted) setSources((old) => ({ ...old, [key]: value }))
    }
    const fail = (key: keyof typeof sources) => (error: unknown) => set(key, { failed: error })
    setSources({ devices: null, alerts: null, policies: null, health: null })
    setLicense(null)
    setLicenseFailure(null)
    fetchTenant(base, c.signal).then((v) => { if (!c.signal.aborted) setTenantName(v.name) }).catch(() => {})
    fetchAlerts(base, { status: 'open', signal: c.signal }).then((v) => set('alerts', v), fail('alerts'))
    fetchSites(base, c.signal).then((v) => { if (!c.signal.aborted) setSites(v.sites) }).catch(() => { if (!c.signal.aborted) setSites([]) })
    fetchGroups(base, c.signal, 'include').then((v) => { if (!c.signal.aborted) setGroups(v.groups) }).catch(() => { if (!c.signal.aborted) setGroups([]) })
    fetchPolicies(base, { signal: c.signal, credentials: 'include' })
      .then((v) => { set('policies', v.policies); if (!c.signal.aborted) setPolicies(v.policies) })
      .catch((error: unknown) => { set('policies', { failed: error }); if (!c.signal.aborted) setPolicies([]) })
    fetchOverview(base, { signal: c.signal, credentials: 'include' }).then((v) => { if (!c.signal.aborted) setOverview(v) }).catch(() => {})
    if (instanceAdmin) fetchInstanceHealth(base, { signal: c.signal, credentials: 'include' }).then((v) => set('health', v), fail('health'))
    // The checklist never guesses permissions from the state name: unreadable stays unknown.
    fetchLicense(base, { signal: c.signal, credentials: 'include' })
      .then((v) => { if (!c.signal.aborted) setLicense(v) })
      .catch((error: unknown) => { if (!c.signal.aborted) setLicenseFailure({ failed: error }) })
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
        set('devices', { list: all, partial: token !== '' })
      } catch (error) { set('devices', { failed: error }) }
    })()
    return () => c.abort()
  }, [live, base, instanceAdmin, attempt])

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
  // Enrollment needs enrollment.issue (owner/admin): without the role there is no step at all.
  // With the role but no license for new devices the step stays a read-only link.
  const isViewerEnrollment = admin == null || !ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const canWritePolicy = licenseKnown && admin != null && POLICY_WRITE_ROLES.has(admin.role) && licenseWriteState(license, licenseUnread) === 'ok'
  const canEnroll = licenseKnown && !isViewerEnrollment && licenseWriteState(license, licenseUnread) === 'ok' && !licenseBlocksEnrollment(license)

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
      ...(isViewerEnrollment ? [] : [{ key: 'enroll' as const, done: step3, action: canEnroll, link: { to: '/enrollment' } as const, label: 'enroll' }]),
      { key: 'online' as const, done: step4, action: true, link: { to: '/devices' } as const, label: 'online' },
    ]
  }, [overview, sites, groups, policies, licenseStep, canWritePolicy, canEnroll, isViewerEnrollment])

  const completedSteps = checklistSteps ? checklistSteps.filter((s) => s.done).length : 0
  const nextStep = checklistSteps?.find((s) => !s.done)?.key
  const showChecklist = !checklistDismissed && checklistSteps != null && overview != null && (overview.devices_online === 0 || completedSteps < checklistSteps.length)

  const licenseSource: Source<ApiLicense> = licenseFailure ?? license
  const actionSources: ActionSources = {
    ...sources,
    license: licenseSource,
    groups: groups ?? [],
    health: instanceAdmin ? sources.health : undefined,
    instanceAdmin,
  }
  const actions = buildActionItems(actionSources)
  const checking = actionsPending(actionSources)

  return (
    <div className="pb-8">
      <PageHeader
        title={t('overview.title')}
        subtitle={tenantName ? t('overview.subtitle', { tenant: tenantName }) : ''}
      />
      <div className="mb-4"><OverviewTabs /></div>

      <div className="mb-4 px-4 sm:px-6">
        <Card className="overflow-hidden" data-testid="todo-card">
          <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-3 sm:px-5">
            <h2 className="text-[15px] font-semibold">{t('todo.title')}</h2>
            {actions.length > 0 && <Badge tone={actions.some((a) => a.tone === 'danger') ? 'danger' : 'warn'}>{String(actions.length)}</Badge>}
            <Link to="/alerts" className="ml-auto text-[13px] text-ink-2 underline underline-offset-2 hover:text-ink">{t('todo.allAlerts')}</Link>
          </div>
          {actions.length > 0 && (
            <ul className="divide-y divide-line">
              {actions.map((a) => (
                <li key={a.id} data-testid={a.testId ?? `todo-${a.id}`} data-todo className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3 sm:flex-nowrap sm:px-5">
                  {/* Status is always a lamp plus a word, never colour alone. */}
                  <span className="flex w-full shrink-0 items-center gap-2 text-[12px] font-semibold sm:w-[96px]">
                    <Led tone={a.tone === 'danger' ? 'danger' : a.tone === 'warn' ? 'warning' : 'offline'} size={8} />
                    {t(`todo.tone.${a.tone}`)}
                  </span>
                  <div className="min-w-0 flex-1 basis-[200px]">
                    <p className="text-[14px] font-semibold text-ink">{t(`todo.${a.title}`, a.vars)}</p>
                    <p className="text-[13px] text-ink-2">{t(`todo.${a.effect}`, a.vars)}</p>
                    {a.error !== undefined && <p className="mt-1 text-[12px] whitespace-pre-line text-ink-3">{formatUserError(a.error, t)}</p>}
                  </div>
                  {a.target
                    ? (
                      <Link {...a.target} className="shrink-0" data-testid={a.button === 'manageLicense' && a.testId ? 'onboarding-license-settings' : undefined}>
                        <Button size="sm" tabIndex={-1}>{t(`todo.button.${a.button}`)}<ArrowRight className="size-3.5" /></Button>
                      </Link>
                    )
                    : <Button size="sm" className="shrink-0" onClick={() => setAttempt((n) => n + 1)}>{t('todo.button.retry')}</Button>}
                </li>
              ))}
            </ul>
          )}
          {checking
            ? <p role="status" className="px-4 py-3 text-[13px] text-ink-3 sm:px-5">{t('todo.checking')}</p>
            : actions.length === 0 && (
              <p data-testid="todo-clear" className="flex items-start gap-2 px-4 py-4 text-[14px] text-ink-2 sm:px-5">
                <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />{t('todo.clear')}
              </p>
            )}
        </Card>
      </div>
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

      <div className="mt-4 px-4 sm:px-6">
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
      </div>
    </div>
  )
}