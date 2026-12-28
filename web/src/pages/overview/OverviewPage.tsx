import { useCallback, useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { ArrowUpCircle, KeyRound, RefreshCw } from 'lucide-react'
import { ArrowRight, BatteryWarning, ShieldAlert, WifiOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, Button, Card, IconTile, Led, MechLabel, RollingCounter, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { SiteMap, type MapSite } from '../../components/SiteMap'
import { LATEST_AGENT, NOW, activity, deviceCustody, devices, groupById, operatorById, policyById, shiftAt, shiftStart, shifts, siteById, sites, tenant, type Device, type DeviceStatus } from '../../mock/data'
import { fmtAgo, fmtDate, fmtNum, fmtTime } from '../../lib/format'
import { useToast } from '../../app/toast'
import { LiveOverviewStrip } from './LiveOverviewStrip'
import { LiveOverviewBody } from './LiveOverviewBody'
import { useSession } from '../../app/AuthSession'
import { OverviewTabs } from '../../app/AppTabs'

const RANK: Record<DeviceStatus, number> = { danger: 3, warning: 2, offline: 1, online: 0 }

/**
 * The landing page has two faces: an API-connected session gets the live body (server
 * counts, real sites, open alerts — no sample numbers at all), while the standalone demo
 * keeps the labelled sample cards. Mixing the two was how sample data leaked into live
 * screens as if it were production.
 */
export function OverviewPage() {
  const { mode, admin } = useSession()
  if (mode === 'api') return admin != null ? <LiveOverviewBody /> : null
  return <SampleOverviewPage />
}

function SampleOverviewPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [site, setSite] = useState<string | null>(null)
  const scope = useMemo(() => (site ? devices.filter((d) => d.siteId === site) : devices), [site])

  // Sample data stays still: a counter that drifts on its own would pretend to be live.
  const online = scope.filter((d) => d.status !== 'offline').length

  const c = useMemo(() => {
    const by = (s: DeviceStatus) => scope.filter((d) => d.status === s).length
    return { warning: by('warning'), danger: by('danger'), offline: by('offline'), offlineLong: scope.filter((d) => d.status === 'offline' && NOW - d.lastSeen > 86400_000).length }
  }, [scope])
  const compliant = scope.length - c.danger
  const compliancePct = Math.round((compliant / scope.length) * 1000) / 10

  const mapSites: MapSite[] = useMemo(() => sites.map((s) => {
    const ds = devices.filter((d) => d.siteId === s.id)
    const worst = ds.reduce<DeviceStatus>((w, d) => (RANK[d.status] > RANK[w] ? d.status : w), 'online')
    return { id: s.id, name: s.name, lat: s.lat, lng: s.lng, total: ds.length, online: ds.filter((d) => d.status !== 'offline').length, worst }
  }), [])
  const onSelect = useCallback((id: string) => setSite((cur) => (cur === id ? null : id)), [])

  return (
    <div className="pb-8">
      <PageHeader
        title={t('overview.title')}
        subtitle={<span className="flex flex-wrap items-center gap-2">{t('overview.subtitleSample', { tenant: tenant.name })}<Badge tone="neutral">{t('shell.sample')}</Badge></span>}
        actions={
          <div className="flex max-w-full overflow-x-auto rounded-ctl border border-line bg-sunken p-[2px]">
            {[null, ...sites.map((s) => s.id)].map((id) => (
              <button key={id ?? 'all'} onClick={() => setSite(id)} aria-pressed={site === id}
                className={cx('h-8 shrink-0 rounded-[4px] px-3 text-[13px] font-medium transition-colors', site === id ? 'border border-line-strong bg-surface text-ink' : 'text-ink-3 hover:text-ink')}>
                {id ? siteById[id as keyof typeof siteById].name : t('shell.allSites')}
              </button>
            ))}
          </div>
        }
      />
      <div className="mb-4"><OverviewTabs /></div>
      <div className="mb-4"><LiveOverviewStrip /></div>

      <div className="grid gap-4 px-4 sm:px-6 xl:grid-cols-[1.25fr_1fr]">
        {/* KPI + map column */}
        <div className="space-y-4">
          <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
            <Card className="col-span-2 p-5">
              <div className="flex items-center gap-2"><Led tone="online" /><MechLabel>{t('overview.online')}</MechLabel></div>
              <RollingCounter value={online} className="mt-2 font-display text-[58px] font-semibold" />
              <div className="mt-1 font-mono text-[12px] text-ink-3">{t('overview.ofEnrolled', { n: fmtNum(scope.length) })}</div>
              <div className="mt-4 flex h-2 gap-[2px] overflow-hidden rounded-full">
                <span className="bg-ok" style={{ flex: online - c.warning - c.danger }} />
                <span className="bg-safety" style={{ flex: c.warning }} />
                <span className="bg-danger" style={{ flex: c.danger }} />
                <span className="bg-line-strong" style={{ flex: c.offline }} />
              </div>
            </Card>
            <Kpi tone="danger" icon={<ShieldAlert className="size-4" />} label={t('overview.violations')} value={c.danger} to="danger" />
            <Kpi tone="warning" icon={<BatteryWarning className="size-4" />} label={t('overview.attention')} value={c.warning} to="warning" />
          </div>

          <Card className="overflow-hidden">
            <div className="flex items-center gap-3 border-b border-line px-5 py-3">
              <h2 className="text-[15px] font-semibold">{t('overview.map')}</h2>
              <span className="font-mono text-[12px] text-ink-3">{t('overview.sitesN', { n: sites.length })}</span>
              {site && <button onClick={() => setSite(null)} className="ml-auto text-[13px] text-ink-3 hover:text-ink">{t('shell.allSites')} ×</button>}
            </div>
            <SiteMap sites={mapSites} selected={site} onSelect={onSelect} className="h-[380px]" />
            <div className="grid grid-cols-1 divide-y divide-line border-t border-line sm:grid-cols-3 sm:divide-x sm:divide-y-0">
              {mapSites.map((s) => (
                <button key={s.id} onClick={() => onSelect(s.id)} className={cx('px-5 py-3 text-left transition-colors hover:bg-sunken/60', site === s.id && 'bg-safety-soft')}>
                  <div className="flex items-center gap-2"><Led tone={s.worst} size={7} /><span className="text-[14px] font-semibold">{s.name}</span></div>
                  <div className="mt-0.5 font-mono text-[12px] text-ink-3">{t('overview.onlineOf', { on: fmtNum(s.online), total: fmtNum(s.total) })}</div>
                </button>
              ))}
            </div>
          </Card>

          <div className="grid gap-4 lg:grid-cols-3">
            <LicenseCard />
            <SyncCard scope={scope} />
            <AgentCard scope={scope} />
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <BatteryCard scope={scope} />
            <AndroidCard scope={scope} />
          </div>
        </div>

        {/* right column */}
        <div className="space-y-4">
          <div className="grid grid-cols-2 gap-4">
            <Card className="p-5">
              <MechLabel>{t('overview.compliance')}</MechLabel>
              <div className="mt-2 font-display text-[40px] leading-none font-semibold tnum">{compliancePct}<span className="text-[22px] text-ink-3">%</span></div>
              <div className="mt-1.5 text-[12px] text-ink-3">{t('overview.compliantShare', { n: fmtNum(compliant) })}</div>
            </Card>
            <Kpi tone="offline" icon={<WifiOff className="size-4" />} label={t('overview.offline')} value={c.offline} sub={t('overview.offlineLong', { n: c.offlineLong })} to="offline" />
          </div>
          <ShiftCard scope={scope} />
          <AlertsCard scope={scope} onOpen={(id) => navigate({ to: '/devices/$deviceId', params: { deviceId: id } })} />
          <ActivityCard />
        </div>
      </div>
    </div>
  )
}

function Kpi({ tone, icon, label, value, sub, to }: { tone: 'danger' | 'warning' | 'offline'; icon: ReactNode; label: string; value: number; sub?: string; to: DeviceStatus }) {
  const color = tone === 'danger' ? 'text-danger' : tone === 'warning' ? 'text-safety-ink' : 'text-ink-2'
  return (
    <Link to="/devices" search={{ status: to }} className="group block">
      <Card className="h-full p-5 transition-colors group-hover:border-line-strong">
        <IconTile size="sm" tone={tone === 'danger' ? 'danger' : tone === 'warning' ? 'warn' : 'neutral'}>{icon}</IconTile>
        <MechLabel className={cx('mt-3 block', color)}>{label}</MechLabel>
        <div className="mt-2 font-display text-[40px] leading-none font-semibold tnum">{fmtNum(value)}</div>
        <div className="mt-1.5 flex items-center gap-1 text-[12px] text-ink-3">{sub ?? ''}<ArrowRight className="ml-auto size-3.5 opacity-0 transition-opacity group-hover:opacity-100" /></div>
      </Card>
    </Link>
  )
}

function ShiftCard({ scope }: { scope: Device[] }) {
  const { t } = useTranslation()
  const sh = shifts.find((s) => s.no === shiftAt(NOW))!
  const start = shiftStart(NOW)
  const pct = Math.min(1, (NOW - start) / (8 * 3600_000))
  const remainMs = start + 8 * 3600_000 - NOW
  const remain = Math.floor(remainMs / 3600_000) + 'h ' + String(Math.floor((remainMs % 3600_000) / 60_000)).padStart(2, '0') + 'm'
  const sharedLogin = scope.filter((d) => d.mode === 'shared_login')
  const inUse = sharedLogin.filter((d) => d.holderId).length
  const notLoggedOut = useMemo(() => scope.filter((d) => d.mode === 'shared_login').slice(0, 400).reduce((n, d) => n + (deviceCustody(d).some((s) => s.notLoggedOut && s.end && NOW - s.end < 9 * 3600_000) ? 1 : 0), 0), [scope])
  return (
    <Card className="p-5">
      <div className="flex items-baseline gap-3">
        <MechLabel>{t('overview.shiftNow')}</MechLabel>
        <span className="ml-auto font-mono text-[12px] text-ink-3">{t('overview.remaining', { t: remain })}</span>
      </div>
      <div className="mt-1.5 flex items-baseline gap-3">
        <span className="font-display text-[30px] leading-none font-semibold uppercase">{t('shell.shift', { n: sh.no })}</span>
        <span className="font-mono text-[13px] text-ink-2">{String(sh.start).padStart(2, '0')}:00 – {String(sh.end).padStart(2, '0')}:00 WIB</span>
      </div>
      <div className="mt-3 flex gap-[3px]">
        {Array.from({ length: 16 }, (_, i) => <span key={i} className={cx('h-2 flex-1 rounded-[1px]', i / 16 < pct ? 'bg-graphite' : 'bg-sunken')} />)}
      </div>
      <div className="mt-4 grid grid-cols-3 gap-3 border-t border-line pt-4">
        <Stat label={t('overview.operatorsIn')} value={fmtNum(inUse)} />
        <Stat label={t('overview.inUse')} value={Math.round((inUse / Math.max(1, sharedLogin.length)) * 100) + '%'} />
        <Stat label={t('overview.notLoggedOut')} value={fmtNum(notLoggedOut)} warn={notLoggedOut > 0} />
      </div>
    </Card>
  )
}
function Stat({ label, value, warn }: { label: string; value: string; warn?: boolean }) {
  return (
    <div>
      <div className="text-[12px] leading-tight text-ink-3">{label}</div>
      <div className={cx('mt-1 font-display text-[26px] leading-none font-semibold tnum', warn && 'text-safety-ink')}>{value}</div>
    </div>
  )
}

function AlertsCard({ scope, onOpen }: { scope: Device[]; onOpen: (id: string) => void }) {
  const { t } = useTranslation()
  const list = useMemo(() => [...scope.filter((d) => d.status === 'danger'), ...scope.filter((d) => d.issues.includes('low_battery')), ...scope.filter((d) => d.status === 'offline' && NOW - d.lastSeen > 86400_000)].slice(0, 7), [scope])
  return (
    <Card className="overflow-hidden">
      <div className="flex items-center border-b border-line px-5 py-3">
        <h2 className="text-[15px] font-semibold">{t('overview.alerts')}</h2>
        <Link to="/devices" className="ml-auto text-[13px] text-ink-3 hover:text-ink">{t('overview.viewAll')} →</Link>
      </div>
      {list.length === 0 ? <div className="p-6 text-center text-[14px] text-ok">{t('overview.allClear')}</div> : (
        <ul>
          {list.map((d) => {
            const holder = d.holderId ? operatorById[d.holderId] : null
            const text = d.status === 'offline' ? t('status.offline') + ' · ' + fmtAgo(d.lastSeen) : t('issue.' + d.issues[0])
            return (
              <li key={d.id}>
                <button onClick={() => onOpen(d.id)} className="flex w-full items-center gap-3 border-b border-line px-5 py-2.5 text-left last:border-0 hover:bg-sunken/60">
                  <span className={cx('h-8 w-[3px] rounded-full', d.status === 'danger' ? 'bg-danger' : d.status === 'warning' ? 'bg-safety' : 'bg-idle')} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2"><AssetTag id={d.id} /><span className={cx('truncate text-[13px] font-medium', d.status === 'danger' && 'text-danger')}>{text}</span></div>
                    <div className="mt-0.5 truncate text-[12px] text-ink-3">{siteById[d.siteId].name} · {groupById[d.groupId].name}{holder && <> · {holder.name}</>}</div>
                  </div>
                  <ArrowRight className="size-4 text-ink-3" />
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </Card>
  )
}

function ActivityCard() {
  const { t } = useTranslation()
  return (
    <Card className="overflow-hidden">
      <div className="border-b border-line px-5 py-3"><h2 className="text-[15px] font-semibold">{t('overview.activity')}</h2></div>
      <ol className="max-h-[300px] overflow-y-auto px-5 py-2">
        {activity.map((a, i) => {
          const tone = a.kind === 'violation' ? 'danger' : a.kind === 'login' ? 'online' : a.kind === 'logout' ? 'offline' : 'info'
          return (
            <li key={i} className="flex gap-3 py-2">
              <span className="mt-1.5"><Led tone={tone} size={7} /></span>
              <div className="min-w-0 flex-1 text-[13px]">
                <div className="text-ink">{t('overview.act.' + a.kind, { ...a, issue: a.issue ? t('issue.' + a.issue) : '' })}</div>
                <div className="font-mono text-[11px] text-ink-3">{fmtTime(a.ts)} WIB · {fmtAgo(a.ts)}</div>
              </div>
            </li>
          )
        })}
      </ol>
    </Card>
  )
}

function BatteryCard({ scope }: { scope: Device[] }) {
  const { t } = useTranslation()
  const on = scope.filter((d) => d.status !== 'offline')
  const b = [
    { k: 'critical', n: on.filter((d) => d.battery <= 15).length, c: 'bg-danger' },
    { k: 'low', n: on.filter((d) => d.battery > 15 && d.battery <= 35).length, c: 'bg-safety' },
    { k: 'ok', n: on.filter((d) => d.battery > 35 && d.battery <= 70).length, c: 'bg-ok/60' },
    { k: 'full', n: on.filter((d) => d.battery > 70).length, c: 'bg-ok' },
  ]
  const max = Math.max(...b.map((x) => x.n))
  return (
    <Card className="p-5">
      <div className="flex items-baseline"><h2 className="text-[15px] font-semibold">{t('overview.battery')}</h2><span className="ml-auto text-[12px] text-ink-3">{t('overview.batteryNote')}</span></div>
      <div className="mt-4 flex h-28 items-end gap-3">
        {b.map((x) => (
          <div key={x.k} className="flex flex-1 flex-col items-center gap-1.5">
            <span className="font-mono text-[12px] tnum">{fmtNum(x.n)}</span>
            <div className={cx('w-full rounded-t-[3px]', x.c)} style={{ height: Math.max(3, (x.n / max) * 80) }} />
          </div>
        ))}
      </div>
      <div className="mt-2 flex gap-3 border-t border-line pt-2">
        {b.map((x) => <span key={x.k} className="flex-1 text-center text-[12px] text-ink-3">{t('overview.' + x.k)}</span>)}
      </div>
    </Card>
  )
}

function AndroidCard({ scope }: { scope: Device[] }) {
  const { t } = useTranslation()
  const order = ['14', '13', '12', '11', '10', '9', '8.1']
  const counts = order.map((v) => ({ v, n: scope.filter((d) => d.android === v).length })).filter((x) => x.n > 0)
  const total = scope.length
  const legacy = scope.filter((d) => d.api <= 28).length
  return (
    <Card className="p-5">
      <div className="flex items-baseline"><h2 className="text-[15px] font-semibold">{t('overview.android')}</h2><span className="ml-auto font-mono text-[12px] text-safety-ink">{t('overview.legacy')}: {fmtNum(legacy)}</span></div>
      <div className="mt-4 space-y-2">
        {counts.map((x) => {
          const old = ['9', '8.1'].includes(x.v)
          return (
            <div key={x.v} className="grid grid-cols-[44px_1fr_48px] items-center gap-3">
              <span className="font-mono text-[12px] text-ink-2">{x.v}</span>
              <div className="h-2.5 overflow-hidden rounded-[2px] bg-sunken"><div className={cx('h-full', old ? 'bg-safety' : 'bg-graphite')} style={{ width: (x.n / total) * 100 + '%' }} /></div>
              <span className="text-right font-mono text-[12px] tnum text-ink-2">{fmtNum(x.n)}</span>
            </div>
          )
        })}
      </div>
    </Card>
  )
}


/* ── License · policy sync · agent version ──────────────────────────── */
function LicenseCard() {
  const { t } = useTranslation()
  const used = devices.length
  const pct = Math.round((used / tenant.seats) * 100)
  const segs = 20
  return (
    <Card className="flex flex-col p-5">
      <div className="flex items-center gap-2"><KeyRound className="size-4 text-ink-3" /><MechLabel>{t('overview.license')}</MechLabel><span className="ml-auto rounded-[3px] bg-sunken px-1.5 py-0.5 text-[11px] font-semibold">{tenant.edition}</span></div>
      <div className="mt-2 font-display text-[32px] leading-none font-semibold tnum">{fmtNum(used)}<span className="text-[18px] text-ink-3"> / {fmtNum(tenant.seats)}</span></div>
      <div className="mt-3 flex gap-[2px]" aria-label={t('overview.seatsUsedPct', { p: pct })}>
        {Array.from({ length: segs }, (_, i) => <span key={i} className={cx('h-2 flex-1 rounded-[1px]', i < Math.round((used / tenant.seats) * segs) ? (pct >= 90 ? 'bg-safety' : 'bg-graphite') : 'bg-sunken')} />)}
      </div>
      <div className="mt-2 text-[12px] text-ink-2">{t('overview.seatsFree', { n: fmtNum(tenant.seats - used) })} · {t('overview.seatsUsedPct', { p: pct })}</div>
      <div className="mt-auto flex items-center border-t border-line pt-3 text-[12px] text-ink-3">
        <span>{t('overview.planYearly')} · {t('overview.renews', { date: fmtDate(tenant.renews) })}</span>
        <a href="#/settings" className="ml-auto font-medium text-ink-2 hover:text-ink">{t('overview.manage')} →</a>
      </div>
    </Card>
  )
}

function SyncCard({ scope }: { scope: Device[] }) {
  const { t } = useTranslation()
  const pending = scope.filter((d) => d.policyApplied < policyById[d.policyId].version)
  const off = pending.filter((d) => d.status === 'offline').length
  const applying = pending.length - off
  const pct = Math.round(((scope.length - pending.length) / scope.length) * 1000) / 10
  return (
    <Card className="flex flex-col p-5">
      <div className="flex items-center gap-2"><RefreshCw className="size-4 text-ink-3" /><MechLabel>{t('overview.sync')}</MechLabel></div>
      <div className="mt-2 flex items-baseline gap-2">
        <span className={cx('font-display text-[32px] leading-none font-semibold tnum', pending.length > 0 && 'text-safety-ink')}>{fmtNum(pending.length)}</span>
        <span className="text-[13px] text-ink-2">{t('overview.syncPending')}</span>
      </div>
      <div className="mt-3 flex h-2 overflow-hidden rounded-full bg-sunken">
        <span className="bg-ok" style={{ width: pct + '%' }} />
        <span className="bg-safety" style={{ width: (applying / scope.length) * 100 + '%', animation: applying ? 'led-busy 1.4s linear infinite' : undefined }} />
      </div>
      <ul className="mt-2 space-y-0.5 text-[12px] text-ink-2">
        {pending.length === 0 ? <li className="text-ok">{t('overview.syncAll')}</li> : <>
          <li className="flex items-center gap-1.5"><Led tone="offline" size={6} />{t('overview.syncOffline', { n: fmtNum(off) })}</li>
          {applying > 0 && <li className="flex items-center gap-1.5"><Led tone="busy" size={6} />{t('overview.syncApplying', { n: fmtNum(applying) })}</li>}
        </>}
      </ul>
      <div className="mt-auto border-t border-line pt-3 font-mono text-[12px] text-ink-3">{t('overview.synced', { p: pct })}</div>
    </Card>
  )
}

function AgentCard({ scope }: { scope: Device[] }) {
  const { t } = useTranslation()
  const toast = useToast()
  const versions = ['1.4.2', '1.4.1', '1.3.9'].map((v) => ({ v, n: scope.filter((d) => d.agent === v).length })).filter((x) => x.n > 0)
  const outdated = scope.filter((d) => d.agent !== LATEST_AGENT).length
  return (
    <Card className="flex flex-col p-5">
      <div className="flex items-center gap-2"><ArrowUpCircle className="size-4 text-ink-3" /><MechLabel>{t('overview.agent')}</MechLabel><span className="ml-auto font-mono text-[11px] text-ink-3">{t('overview.latest')} {LATEST_AGENT}</span></div>
      <div className="mt-3 space-y-1.5">
        {versions.map((x) => (
          <div key={x.v} className="grid grid-cols-[44px_1fr_40px] items-center gap-2">
            <span className="font-mono text-[12px] text-ink-2">{x.v}</span>
            <div className="h-2 overflow-hidden rounded-[2px] bg-sunken"><div className={cx('h-full', x.v === LATEST_AGENT ? 'bg-ok' : x.v === '1.3.9' ? 'bg-danger' : 'bg-safety')} style={{ width: Math.max(1.5, (x.n / scope.length) * 100) + '%' }} /></div>
            <span className="text-right font-mono text-[12px] tnum">{fmtNum(x.n)}</span>
          </div>
        ))}
      </div>
      <div className="mt-auto flex items-center gap-2 border-t border-line pt-3">
        <span className="text-[12px] text-ink-2">{outdated ? t('overview.outdatedN', { n: fmtNum(outdated) }) : t('overview.agentAll')}</span>
        {outdated > 0 && <Button size="sm" className="ml-auto" onClick={() => toast({ tone: 'ok', title: t('overview.agentQueued', { n: fmtNum(outdated) }), body: t('devices.willApply') })}>{t('overview.updateAgent')}</Button>}
      </div>
    </Card>
  )
}
