import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import {
  AlertTriangle, ArrowDownRight, ArrowUpRight, CalendarClock, CheckCircle2, Clock3, Download, Info, Mail, Minus, Pause, Play, Send, BarChart3, Clock, ListOrdered, ShieldCheck,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel, Segmented, cx, IconTile } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { NOW, devices, siteById, sites } from '../../mock/data'
import { fetchDevices, fetchPilotReport, fetchUsageReport, resolveApiBase, type ApiDevice, type ApiPilotReport, type ApiUsageDay } from '../../lib/api'
import { CUSTODY_READ_ROLES, PEOPLE_MANAGE_ROLES, ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { ReportsTabs } from '../../app/AppTabs'
import { PilotResetsPanel } from './PilotResetsPanel'
import { fmtDate, fmtDateTime, fmtNum, fmtTime, csvSeconds } from '../../lib/format'
import {
  COMPLIANCE_TARGET, RANGES, reportFor, scheduledReports,
  type DayPoint, type IssueRow, type RangeDays, type ScheduledReport, type SiteScope,
} from '../../mock/reports'
import { useToast } from '../../app/toast'
import { formatUserError } from '../../lib/errors'
import { EmptyState } from '../../components/EmptyState'
import { EditionNotice, useLocked, useReadLocked } from '../../components/EditionNotice'

const px = (n: number) => String(n) + '%'
const isoDay = (ts: number) => new Date(ts + 7 * 3_600_000).toISOString().slice(0, 10)
const sessionLabel = (min: number) => Math.floor(min / 60) + 'h ' + String(min % 60).padStart(2, '0') + 'm'
const axisDate = (ts: number, lng: string) =>
  new Intl.DateTimeFormat(lng === 'id' ? 'id-ID' : 'en-US', { timeZone: 'Asia/Jakarta', day: '2-digit', month: 'short' }).format(ts)

export function ReportsPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveReportsPage />
  return <SampleReportsPage />
}

function LiveReportsPage() {
  const { t } = useTranslation()
  return (
    <div className="pb-8">
      <PageHeader title={t('reports.title')} subtitle={t('reports.subtitle')} />
      <ReportsTabs />
      <LivePilotPanel />
      <LiveUsagePanel />
      <LiveFleetPanel />
    </div>
  )
}

function SampleReportsPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const [range, setRange] = useState<RangeDays>(30)
  const [site, setSite] = useState<SiteScope>('all')
  const [library, setLibrary] = useState<Record<string, boolean>>(() => Object.fromEntries(scheduledReports.map((r) => [r.id, r.active])))
  const report = useMemo(() => reportFor(site, range), [site, range])
  const first = report.series[0]
  const last = report.series[report.series.length - 1]

  const exportCsv = () => {
    const head = ['date', 'devices', 'online', 'attention', 'offline', 'availability_pct', 'compliance_pct', 'avg_session_min', 'offline_incidents']
    const lines = report.series.map((p) => [
      isoDay(p.day), p.total, p.online, p.attention, p.offline,
      Math.round(((p.total - p.offline) / p.total) * 1000) / 10, p.compliance, p.sessionMin, p.incidents,
    ].map((v) => '"' + String(v).replace(/"/g, '""') + '"').join(','))
    const blob = new Blob([head.join(',') + '\n' + lines.join('\n')], { type: 'text/csv;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = 'report-' + site + '-' + range + 'd-' + isoDay(NOW) + '.csv'
    a.click()
    URL.revokeObjectURL(a.href)
    toast({ tone: 'ok', title: t('reports.exported', { n: report.series.length }) })
  }

  const mockAction = (body: string) => toast({ tone: 'info', title: t('reports.mockAction'), body })

  const toggleReport = (r: ScheduledReport) => {
    setLibrary((prev) => ({ ...prev, [r.id]: !(prev[r.id] ?? r.active) }))
    mockAction(t('reports.lib.localOnly'))
  }

  return (
    <div className="pb-8">
      <LivePilotPanel />
      <LiveUsagePanel />
      <LiveFleetPanel />
      <PageHeader
        title={t('reports.title')}
        subtitle={t('reports.subtitle')}
        actions={<>
          <Button onClick={exportCsv}><Download aria-hidden className="size-4" />{t('reports.exportCsv')}</Button>
          <Button variant="primary" onClick={() => mockAction(t('reports.mockActionBody'))}><CalendarClock aria-hidden className="size-4" />{t('reports.schedule')}</Button>
        </>}
      />
      <div className="mb-4"><ReportsTabs /></div>

      <div className="mx-6 mb-4 flex items-start gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink" role="note">
        <Info aria-hidden className="mt-0.5 size-4 shrink-0" />
        <span><strong>{t('reports.mockLabel')}</strong> {t('reports.mockBanner')}</span>
      </div>

      <div className="flex flex-wrap items-center gap-2 px-6 pb-4">
        <Segmented label={t('reports.range')} value={String(range)} onChange={(v) => setRange(Number(v) as RangeDays)}
          options={RANGES.map((d) => ({ value: String(d), label: t('reports.rangeDays', { n: d }) }))} />
        <FilterSelect label={t('reports.site')} value={site} onChange={setSite} allLabel={t('reports.allSites')}
          options={sites.map((s) => ({ value: s.id, label: s.name, count: devices.filter((d) => d.siteId === s.id).length }))} />
        <span className="tnum text-[12px] text-ink-3">
          {fmtDate(first.day)} – {fmtDate(last.day)} · {t('reports.scope', { devices: fmtNum(report.total), days: range })}
        </span>
        <span className="ml-auto flex items-center gap-1.5 tnum text-[12px] text-ink-3">
          <Clock3 aria-hidden className="size-3.5" />{t('reports.asOf', { time: fmtTime(NOW) })}
        </span>
      </div>

      <div className="grid grid-cols-1 gap-4 px-4 pb-4 sm:px-6 sm:grid-cols-2 xl:grid-cols-4">
        <KpiCard label={t('reports.kpi.availability')} value={fmtNum(report.kpi.availability.value) + '%'} good="up"
          diff={report.kpi.availability.diff} unit={t('reports.unit.pp')} days={range}
          hint={t('reports.kpiHint.availability', { online: fmtNum(report.reachable), total: fmtNum(report.total) })} />
        <KpiCard label={t('reports.kpi.compliance')} value={fmtNum(report.kpi.compliance.value) + '%'} good="up"
          diff={report.kpi.compliance.diff} unit={t('reports.unit.pp')} days={range}
          hint={t('reports.kpiHint.compliance', { n: fmtNum(report.nonCompliant) })} />
        <KpiCard label={t('reports.kpi.session')} value={sessionLabel(report.kpi.session.value)} good="up"
          diff={report.kpi.session.diff} unit={t('reports.unit.min')} days={range}
          hint={t('reports.kpiHint.session')} />
        <KpiCard label={t('reports.kpi.offline')} value={fmtNum(report.kpi.incidents.value)} good="down"
          diff={report.kpi.incidents.diff} unit={t('reports.unit.devices')} days={range}
          hint={t('reports.kpiHint.offline')} />
      </div>

      <div className="grid grid-cols-1 gap-4 px-4 pb-4 sm:px-6 xl:grid-cols-12">
        <div className="xl:col-span-7"><AvailabilityChart series={report.series} total={report.total} /></div>
        <div className="xl:col-span-5"><ComplianceChart series={report.series} target={COMPLIANCE_TARGET} /></div>
      </div>

      <div className="space-y-4 px-6">
        <TopIssues rows={report.issues} total={report.total} />
        <ReportLibrary state={library} onToggle={toggleReport} />
      </div>
    </div>
  )
}

/* ── KPI tile ───────────────────────────────────────────────────────── */
function KpiCard({ label, value, hint, diff, unit, good, days }: {
  label: string; value: string; hint: string; diff: number; unit: string; good: 'up' | 'down'; days: number
}) {
  const { t } = useTranslation()
  const dir = Math.abs(diff) < 0.05 ? 'flat' : diff > 0 ? 'up' : 'down'
  const Icon = dir === 'up' ? ArrowUpRight : dir === 'down' ? ArrowDownRight : Minus
  const tone = dir === 'flat' ? 'text-ink-3' : (dir === 'up') === (good === 'up') ? 'text-ok' : 'text-danger'
  const sign = dir === 'up' ? '+' : dir === 'down' ? '−' : ''
  return (
    <Card className="flex flex-col p-5">
      <MechLabel>{label}</MechLabel>
      <div className="mt-2 font-display text-[36px] leading-none font-semibold tnum">{value}</div>
      <div className="mt-3 flex flex-wrap items-center gap-x-1.5 text-[12px]">
        <span className={cx('inline-flex items-center gap-0.5 tnum font-semibold tnum', tone)}>
          <Icon aria-hidden className="size-3.5" strokeWidth={3} />
          <span>{sign}{fmtNum(Math.abs(diff))}{unit ? ' ' + unit : ''}</span>
          <span className="sr-only">{t('reports.delta.' + dir)}</span>
        </span>
        <span className="text-ink-3">{t('reports.vsPrev', { days })}</span>
      </div>
      <p className="mt-auto border-t border-line pt-2 text-[12px] text-ink-3">{hint}</p>
    </Card>
  )
}

/* ── Daily availability: stacked div bars ───────────────────────────── */
const SWATCH = { online: 'bg-ok', attention: 'bg-safety', offline: 'bg-idle' } as const

function AvailabilityChart({ series, total }: { series: DayPoint[]; total: number }) {
  const { t, i18n } = useTranslation()
  const h = (n: number, all: number) => px((n / Math.max(1, all)) * 100)
  return (
    <Card className="flex h-full flex-col overflow-hidden">
      <div className="card-head">
        <IconTile size="sm"><BarChart3 className="size-4" /></IconTile>
        <h2 className="text-[15px] font-semibold">{t('reports.chart.availabilityTitle')}</h2>
        <span className="tnum text-[12px] text-ink-3">{t('reports.chart.availabilityHint')}</span>
        <span className="ml-auto tnum text-[12px] text-ink-2">{t('reports.chart.fleet', { n: fmtNum(total) })}</span>
      </div>
      <div className="px-5 pt-5">
        <div className="flex h-[190px] items-end gap-[2px]" role="img" aria-label={t('reports.chart.availabilityHint')}>
          {series.map((p) => (
            <div key={p.day} className="flex h-full flex-1 flex-col-reverse overflow-hidden rounded-[1px]"
              title={t('reports.chart.barTitle', {
                date: fmtDate(p.day), online: fmtNum(p.online), attention: fmtNum(p.attention), offline: fmtNum(p.offline),
              })}>
              <span aria-hidden className="w-full shrink-0 bg-ok" style={{ height: h(p.online, p.total) }} />
              <span aria-hidden className="w-full shrink-0 bg-safety" style={{ height: h(p.attention, p.total) }} />
              <span aria-hidden className="w-full shrink-0 bg-idle" style={{ height: h(p.offline, p.total) }} />
            </div>
          ))}
        </div>
        <div className="relative mt-1.5 h-4">
          {series.map((p, i) => i % 5 === 0 ? (
            <span key={p.day} className={cx('absolute tnum text-[10px] whitespace-nowrap text-ink-3', i === 0 ? '' : '-translate-x-1/2')}
              style={{ left: px(((i + 0.5) / series.length) * 100) }}>{axisDate(p.day, i18n.language)}</span>
          ) : null)}
        </div>
      </div>
      <div className="mt-auto flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-5 py-2.5 text-[12px] text-ink-2">
        {(['online', 'attention', 'offline'] as const).map((k) => (
          <span key={k} className="flex items-center gap-1.5">
            <span aria-hidden className={cx('h-2.5 w-4 rounded-[2px]', SWATCH[k])} />{t('reports.chart.legend.' + k)}
          </span>
        ))}
      </div>
    </Card>
  )
}

/* ── Compliance trend: SVG line + thin area + target ────────────────── */
function ComplianceChart({ series, target }: { series: DayPoint[]; target: number }) {
  const { t, i18n } = useTranslation()
  const W = 600
  const H = 160
  const values = series.map((p) => p.compliance)
  const lo = Math.min(...values, target)
  const hi = Math.max(...values, target)
  const yMax = Math.min(100, Math.max(10, Math.ceil((hi + 1) / 5) * 5))
  const yMin = Math.max(0, Math.min(Math.floor((lo - 2) / 5) * 5, yMax - 10))
  const span = Math.max(1, yMax - yMin)
  const cx0 = (i: number) => (values.length < 2 ? W / 2 : (i / (values.length - 1)) * W).toFixed(1)
  const cy = (v: number) => (H - ((v - yMin) / span) * H).toFixed(1)
  const pts = values.map((v, i) => cx0(i) + ',' + cy(v))
  const area = 'M0,' + H + ' L' + pts.join(' L') + ' L' + W + ',' + H + ' Z'
  const avg = Math.round((values.reduce((a, b) => a + b, 0) / values.length) * 10) / 10
  const targetTop = ((target - yMin) / span) * 100
  return (
    <Card className="flex h-full flex-col overflow-hidden">
      <div className="card-head">
        <IconTile size="sm"><ShieldCheck className="size-4" /></IconTile>
        <h2 className="text-[15px] font-semibold">{t('reports.chart.complianceTitle')}</h2>
        <span className="ml-auto flex items-center gap-1.5 text-[12px] text-ink-2">
          <Led tone={avg >= target ? 'online' : 'warning'} size={6} label={t('reports.chart.complianceLine')} />
          <span className="tnum tnum">{fmtNum(avg)}%</span>
        </span>
      </div>
      <div className="px-5 pt-5">
        <div className="flex gap-2">
          <div className="relative w-9 shrink-0" style={{ height: H }}>
            <span className="absolute top-0 right-0 tnum text-[10px] text-ink-3">{yMax}%</span>
            <span className="absolute right-0 -translate-y-1/2 tnum text-[10px] text-ink-3" style={{ top: px(targetTop) }}>{target}%</span>
            <span className="absolute right-0 bottom-0 tnum text-[10px] text-ink-3">{yMin}%</span>
          </div>
          <div className="relative h-[160px] flex-1">
            <svg viewBox={'0 0 ' + W + ' ' + H} preserveAspectRatio="none" className="h-full w-full" role="img" aria-label={t('reports.chart.complianceHint')}>
              <line x1={0} y1={cy(target)} x2={W} y2={cy(target)} className="text-ink-3" stroke="currentColor"
                strokeWidth={1} strokeDasharray="4 4" vectorEffect="non-scaling-stroke" />
              <path d={area} className="text-ok" fill="currentColor" fillOpacity={0.1} />
              <polyline points={pts.join(' ')} className="text-ok" fill="none" stroke="currentColor" strokeWidth={2}
                strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
            </svg>
          </div>
        </div>
        <div className="mt-2 flex justify-between pr-0 pl-11 tnum text-[10px] text-ink-3">
          <span>{axisDate(series[0].day, i18n.language)}</span>
          <span>{axisDate(series[Math.floor(series.length / 2)].day, i18n.language)}</span>
          <span>{axisDate(series[series.length - 1].day, i18n.language)}</span>
        </div>
      </div>
      <div className="mt-auto flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-5 py-2.5 text-[12px] text-ink-2">
        <span className="flex items-center gap-1.5"><span aria-hidden className="h-[2px] w-4 bg-ok" />{t('reports.chart.complianceLine')}</span>
        <span className="flex items-center gap-1.5"><span aria-hidden className="w-4 border-t border-dashed border-ink-3" />{t('reports.chart.target', { n: target })}</span>
      </div>
    </Card>
  )
}

/* ── Top issues ─────────────────────────────────────────────────────── */
const issueLabel = (key: IssueRow['key'], t: (k: string) => string) => (key === 'offline' ? t('status.offline') : t('issue.' + key))

function TopIssues({ rows, total }: { rows: IssueRow[]; total: number }) {
  const { t } = useTranslation()
  const max = Math.max(...rows.map((r) => r.share), 1)
  return (
    <Card className="flex flex-col overflow-hidden">
      <div className="card-head">
        <IconTile size="sm"><ListOrdered className="size-4" /></IconTile>
        <h2 className="text-[15px] font-semibold">{t('reports.top.title')}</h2>
        <span className="tnum text-[12px] text-ink-3">{t('reports.top.hint')}</span>
      </div>
      <div className="relative overflow-x-auto">
        <table className="w-full min-w-[520px] text-[13px]">
          <caption className="sr-only">{t('reports.top.title')}</caption>
          <thead>
            <tr className="border-b border-line bg-sunken">
              <th scope="col" className="label-mech px-5 py-2 text-left whitespace-nowrap">{t('reports.top.issue')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-right whitespace-nowrap">{t('reports.top.devices')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-left whitespace-nowrap">{t('reports.top.share')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-right whitespace-nowrap">{t('reports.top.sites')}</th>
              <th scope="col" className="label-mech px-5 py-2 text-right whitespace-nowrap">{t('reports.top.trend')}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {rows.map((row) => (
              <tr key={row.key} className="hover:bg-sunken/40">
                <td className="px-5 py-2.5">
                  <span className="flex items-center gap-2">
                    <Led size={7} label={issueLabel(row.key, t)} tone={row.key.startsWith('v_') ? 'danger' : row.key === 'offline' ? 'offline' : 'warning'} />
                    <span>{issueLabel(row.key, t)}</span>
                  </span>
                </td>
                <td className="px-3 py-2.5 text-right tnum tnum">{fmtNum(row.devices)}</td>
                <td className="px-3 py-2.5">
                  <span className="flex items-center gap-2">
                    <span aria-hidden className="h-1.5 w-24 overflow-hidden rounded-full bg-sunken">
                      <span className="block h-full rounded-full bg-ink-3" style={{ width: px((row.share / max) * 100) }} />
                    </span>
                    <span className="tnum text-[12px] tnum text-ink-2">{fmtNum(row.share)}%</span>
                  </span>
                </td>
                <td className="px-3 py-2.5 text-right tnum text-[12px] tnum text-ink-2">{fmtNum(row.sites)}</td>
                <td className="px-5 py-2.5 text-right">
                  <Trend pct={row.diffPct} prev={row.prev} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="mt-auto border-t border-line px-5 py-2.5 tnum text-[11px] text-ink-3">{t('reports.top.foot', { total: fmtNum(total) })}</div>
    </Card>
  )
}

function Trend({ pct, prev }: { pct: number; prev: number }) {
  const { t } = useTranslation()
  const dir = pct === 0 ? 'flat' : pct > 0 ? 'up' : 'down'
  const Icon = dir === 'up' ? ArrowUpRight : dir === 'down' ? ArrowDownRight : Minus
  const tone = dir === 'flat' ? 'text-ink-3' : dir === 'up' ? 'text-danger' : 'text-ok'
  return (
    <span className={cx('inline-flex items-center gap-1 tnum text-[12px] tnum', tone)} title={t('reports.top.prevCount', { n: fmtNum(prev) })}>
      <Icon aria-hidden className="size-3.5" strokeWidth={3} />
      <span>{dir === 'flat' ? t('reports.top.stable') : fmtNum(Math.abs(pct)) + '%'}</span>
      <span className="sr-only">{t('reports.delta.' + dir)}</span>
    </span>
  )
}

/* ── Scheduled report library ───────────────────────────────────────── */
function ReportLibrary({ state, onToggle }: { state: Record<string, boolean>; onToggle: (r: ScheduledReport) => void }) {
  const { t } = useTranslation()
  return (
    <Card className="flex flex-col overflow-hidden">
      <div className="card-head">
        <IconTile size="sm"><CalendarClock className="size-4" /></IconTile>
        <h2 className="text-[15px] font-semibold">{t('reports.lib.title')}</h2>
        <span className="tnum text-[12px] text-ink-3">{t('reports.lib.hint')}</span>
        <span className="ml-auto tnum text-[12px] text-ink-3">{t('reports.lib.count', { n: scheduledReports.length })}</span>
      </div>
      <div className="relative overflow-x-auto">
        <table className="w-full min-w-[820px] table-fixed text-[13px]">
          <caption className="sr-only">{t('reports.lib.title')}</caption>
          <colgroup>
            <col className="w-[232px]" />
            <col className="w-[112px]" />
            <col />
            <col className="w-[132px]" />
            <col className="w-[104px]" />
            <col className="w-[136px]" />
          </colgroup>
          <thead>
            <tr className="border-b border-line bg-sunken">
              <th scope="col" className="label-mech px-5 py-2 text-left whitespace-nowrap">{t('reports.lib.report')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-left whitespace-nowrap">{t('reports.lib.schedule')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-left whitespace-nowrap">{t('reports.lib.recipients')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-left whitespace-nowrap">{t('reports.lib.lastSent')}</th>
              <th scope="col" className="label-mech px-3 py-2 text-left whitespace-nowrap">{t('reports.lib.status')}</th>
              <th scope="col" className="label-mech px-5 py-2 text-right whitespace-nowrap"><span className="sr-only">{t('reports.lib.actions')}</span></th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {scheduledReports.map((r) => {
              const on = state[r.id] ?? r.active
              const name = t('reports.lib.names.' + r.nameKey)
              return (
                <tr key={r.id} className="hover:bg-sunken/40">
                  <td className="px-5 py-3">
                    <div className="font-semibold">{name}</div>
                    <div className="mt-0.5 tnum text-[11px] text-ink-3">{r.site === 'all' ? t('reports.allSites') : siteById[r.site].name}</div>
                  </td>
                  <td className="px-3 py-3">
                    <Badge tone="neutral">{r.cadence === 'weekly' ? t('reports.cadence.weekly') : t('reports.cadence.monthly')}</Badge>
                    <div className="mt-1 tnum text-[11px] whitespace-nowrap text-ink-3">{t('reports.cadence.time', { time: r.time })}</div>
                  </td>
                  <td className="px-3 py-3"><Recipients email={r.email} telegram={r.telegram} /></td>
                  <td className="px-3 py-3 tnum text-[12px] whitespace-nowrap text-ink-2">
                    {r.lastSent
                      ? <time dateTime={new Date(r.lastSent).toISOString()} title={fmtDateTime(r.lastSent)}>{fmtDate(r.lastSent)}</time>
                      : <span className="text-ink-3">{t('reports.lib.never')}</span>}
                  </td>
                  <td className="px-3 py-3">
                    <span className="flex items-center gap-2">
                      <Led size={7} tone={on ? 'online' : 'offline'} label={on ? t('reports.lib.active') : t('reports.lib.paused')} />
                      <span>{on ? t('reports.lib.active') : t('reports.lib.paused')}</span>
                    </span>
                  </td>
                  <td className="px-5 py-3 text-right">
                    <Button size="sm" variant={on ? 'ghost' : 'secondary'} onClick={() => onToggle(r)}
                      aria-label={t('reports.lib.toggle', { action: on ? t('reports.lib.pause') : t('reports.lib.activate'), name })}>
                      {on ? <><Pause aria-hidden className="size-3.5" />{t('reports.lib.pause')}</> : <><Play aria-hidden className="size-3.5" />{t('reports.lib.activate')}</>}
                    </Button>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <div className="mt-auto border-t border-line px-5 py-2.5 text-[11px] text-ink-3">{t('reports.lib.localOnly')}</div>
    </Card>
  )
}

function ChannelRow({ icon, label, list }: { icon: ReactNode; label: string; list: string[] }) {
  if (list.length === 0) return null
  return (
    <div className="flex min-w-0 items-center gap-1.5">
      {icon}
      <span className="sr-only">{label}</span>
      <span className="min-w-0 truncate tnum text-[11px] text-ink-2" title={list.join(', ')}>{list.slice(0, 2).join(', ')}</span>
      {list.length > 2 && <span className="shrink-0 tnum text-[11px] text-ink-3">{'+' + (list.length - 2)}</span>}
    </div>
  )
}

function Recipients({ email, telegram }: { email: string[]; telegram: string[] }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1">
      <ChannelRow list={email} label={t('reports.channel.email')} icon={<Mail aria-hidden className="size-3.5 shrink-0 text-ink-3" />} />
      <ChannelRow list={telegram} label={t('reports.channel.telegram')} icon={<Send aria-hidden className="size-3.5 shrink-0 text-ink-3" />} />
    </div>
  )
}

/* ── Live usage: real custody aggregates from /v1/reports/usage (wave task 16B) ─────── */

const isoDayOf = (ts: number) => new Date(ts).toISOString().slice(0, 10)

// A spreadsheet runs a cell that starts like a formula; an apostrophe keeps it text. Plain numbers stay numbers.
const csvText = (v: unknown) => String(v).replace(/^(?![+-]?\d+(\.\d+)?$)(?=[=+\-@\t\r])/, "'")
const csvLine = (cells: unknown[]) => cells.map((v) => '"' + csvText(v).replace(/"/g, '""') + '"').join(',')

function LiveUsagePanel() {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  // Custody aggregates are operator-derived data: the panel follows the custody gate
  // (ADR 0046) — hidden in demo mode and for roles without custody.read, and a hidden
  // panel fetches nothing.
  const canRead = mode === 'api' && admin != null && CUSTODY_READ_ROLES.has(admin.role)
  const [from, setFrom] = useState(() => isoDayOf(Date.now() - 6 * 86_400_000))
  const [to, setTo] = useState(() => isoDayOf(Date.now()))
  const [days, setDays] = useState<ApiUsageDay[] | null>(null)
  const [zone, setZone] = useState('UTC')
  const [failure, setFailure] = useState('')
  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      const r = await fetchUsageReport(base, { from, to, signal, credentials: 'include' })
      setDays(r.days)
      setZone(r.time_zone || 'UTC')
      setFailure('')
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'reports.usage.error'))
    }
  }, [base, from, to, t])
  const shiftLocked = useReadLocked('shift_mode')
  const exportLocked = useLocked('export')
  useEffect(() => {
    if (!base || !canRead || shiftLocked) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, base, canRead, shiftLocked])
  if (!base || !canRead) return null
  if (shiftLocked) return <div className="px-6 pt-5"><EditionNotice feature="shift_mode" /></div>
  const totalSessions = days?.reduce((a, d) => a + d.sessions, 0) ?? 0
  const exportCsv = () => {
    if (!days) return
    const head = ['date', 'sessions', 'totalSeconds', 'avgSeconds'].map((k) => t('reports.usage.csv.' + k))
    const lines = days.map((d) => csvLine([d.date, d.sessions, d.total_seconds, csvSeconds(d.avg_seconds)]))
    const blob = new Blob([csvLine(head) + '\n' + lines.join('\n')], { type: 'text/csv;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = 'custody-usage-' + from + '_' + to + '.csv'
    a.click()
    URL.revokeObjectURL(a.href)
    toast({ tone: 'ok', title: t('reports.usage.exported', { n: totalSessions }) })
  }
  return (
    <div className="px-6 pt-5">
      <Card className="overflow-hidden">
        <div className="card-head">
          <IconTile size="sm"><Clock className="size-4" /></IconTile>
          <h2 className="title-card">{t('reports.usage.title')}</h2>
          <label className="ml-2 flex items-center gap-1.5 text-[12px] text-ink-3">
            {t('reports.usage.from')}
            <input type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 tnum text-[12px] outline-none focus:border-ink" />
          </label>
          <label className="flex items-center gap-1.5 text-[12px] text-ink-3">
            {t('reports.usage.to')}
            <input type="date" value={to} min={from} onChange={(e) => setTo(e.target.value)} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 tnum text-[12px] outline-none focus:border-ink" />
          </label>
          <Button size="sm" onClick={() => void load()}>{t('live.reload')}</Button>
          <Button size="sm" className="ml-auto" onClick={exportCsv} disabled={exportLocked || !days || days.length === 0}><Download className="size-4" />{t('reports.usage.exportCsv')}</Button>
        </div>
        <p className="px-5 pt-3 text-[12px] text-ink-3">{t('reports.usage.hint', { zone })}</p>
        {failure && <p role="alert" className="px-5 py-3 text-[13px] text-danger">{failure}</p>}
        {days && days.length === 0 && <EmptyState kind="usage" to="/operators" allowed={admin != null && PEOPLE_MANAGE_ROLES.has(admin.role)} />}
        {days && days.length > 0 &&
          <table className="w-full max-w-[640px] text-left text-[13px]">
            <thead>
              <tr className="border-b border-line text-[12px] text-ink-3">
                <th className="px-5 py-2 font-medium">{t('reports.usage.day', { zone })}</th>
                <th className="px-5 py-2 font-medium">{t('reports.usage.sessions')}</th>
                <th className="px-5 py-2 font-medium">{t('reports.usage.total')}</th>
                <th className="px-5 py-2 font-medium">{t('reports.usage.avg')}</th>
              </tr>
            </thead>
            <tbody>
              {days.map((d) => (
                <tr key={d.date} className="border-b border-line last:border-0">
                  <td className="px-5 py-2 tnum text-[12px]">{d.date}</td>
                  <td className="px-5 py-2">{d.sessions}</td>
                  <td className="px-5 py-2 tnum text-[12px]">{Math.round(d.total_seconds / 60)} {t('reports.unit.min')}</td>
                  <td className="px-5 py-2 tnum text-[12px]">{Math.round(d.avg_seconds / 60)} {t('reports.unit.min')}</td>
                </tr>
              ))}
            </tbody>
          </table>}
      </Card>
    </div>
  )
}

/* ── Live fleet snapshot: the device API drives a real chart (T13.c) ────────────────── */

const MAX_FLEET_PAGES = 10

function LiveFleetPanel() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  // devices.read is granted to every role, so an authenticated API session is the gate;
  // demo mode keeps the labelled sample charts only.
  const canRead = mode === 'api' && admin != null
  const [devices, setDevices] = useState<ApiDevice[] | null>(null)
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    setBusy(true)
    setFailure('')
    try {
      const all: ApiDevice[] = []
      let token = ''
      for (let page = 0; page < MAX_FLEET_PAGES; page++) {
        const r = await fetchDevices(base, { pageSize: 100, pageToken: token || undefined, signal, credentials: 'include' })
        all.push(...r.devices)
        token = r.next_page_token
        if (!token) break
      }
      if (!signal?.aborted) setDevices(all)
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'reports.fleet.error'))
    } finally {
      if (!signal?.aborted) setBusy(false)
    }
  }, [base])

  useEffect(() => {
    if (!base || !canRead) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, base, canRead])

  if (!base || !canRead) return null

  const list = devices ?? []
  const total = list.length
  const online = list.filter((d) => d.connection_state === 'online').length
  const attention = list.filter((d) => (d.attention_reasons?.length ?? 0) > 0 || ['noncompliant', 'non_compliant', 'failed'].includes(d.compliance_state)).length
  const offline = total - online
  const buckets = [
    { key: 'b0', label: t('reports.fleet.b0'), max: 20, count: 0 },
    { key: 'b1', label: t('reports.fleet.b1'), max: 50, count: 0 },
    { key: 'b2', label: t('reports.fleet.b2'), max: 80, count: 0 },
    { key: 'b3', label: t('reports.fleet.b3'), max: 101, count: 0 },
  ]
  let withoutBattery = 0
  for (const d of list) {
    if (d.battery_percent == null) { withoutBattery++; continue }
    const b = buckets.find((x) => d.battery_percent! < x.max) ?? buckets[3]
    b.count++
  }
  const withBattery = total - withoutBattery
  const pct = (n: number, of: number) => (of === 0 ? 0 : Math.round((n / of) * 100))
  const Row = ({ label, count, of, tone }: { label: string; count: number; of: number; tone: string }) => (
    <div>
      <div className="flex items-baseline justify-between gap-2 text-[12px]">
        <span className="text-ink-2">{label}</span>
        <span className="tnum tnum text-ink-3">{fmtNum(count)} · {pct(count, of)}%</span>
      </div>
      <div className="mt-1 h-2 overflow-hidden rounded-full bg-sunken">
        <div className={'h-full ' + tone} style={{ width: Math.max(count > 0 ? 2 : 0, pct(count, of)) + '%' }} />
      </div>
    </div>
  )

  return (
    <div className="px-6 pt-5">
      <Card className="p-5">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="title-card">{t('reports.fleet.title')}</h2>
          <Button size="sm" className="ml-auto" onClick={() => void load()} disabled={busy}>{t('live.reload')}</Button>
        </div>
        <p className="mt-1 text-[12px] text-ink-3">{t('reports.fleet.hint')}</p>
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{failure}</p>}
        {!failure && devices == null && <p className="mt-3 text-[13px] text-ink-3">{t('reports.fleet.loading')}</p>}
        {!failure && devices != null && total === 0 && <EmptyState kind="fleet" to="/enrollment" allowed={admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)} />}
        {!failure && devices != null && total > 0 &&
          <div className="mt-4 grid grid-cols-1 gap-5 lg:grid-cols-2">
            <div className="space-y-2.5">
              <div className="flex items-baseline gap-2">
                <span className="font-display text-[28px] leading-none font-semibold tnum">{fmtNum(total)}</span>
                <span className="text-[12px] text-ink-3">{t('reports.fleet.total')}</span>
              </div>
              <Row label={t('reports.fleet.online')} count={online} of={total} tone="bg-ok/80" />
              <Row label={t('reports.fleet.offline')} count={offline} of={total} tone="bg-ink-3/50" />
              <Row label={t('reports.fleet.attention')} count={attention} of={total} tone="bg-danger/70" />
            </div>
            <div className="space-y-2.5">
              <div className="flex items-baseline gap-2">
                <span className="text-[12px] font-medium text-ink-2">{t('reports.fleet.battery')}</span>
                <span className="ml-auto tnum text-[11px] text-ink-3">{t('reports.fleet.reported', { n: fmtNum(withBattery) })}</span>
              </div>
              {buckets.map((b) => <Row key={b.key} label={b.label} count={b.count} of={withBattery} tone="bg-graphite/70" />)}
              {withoutBattery > 0 && <p className="text-[11px] text-ink-3">{t('reports.fleet.unknown', { n: fmtNum(withoutBattery) })}</p>}
            </div>
          </div>}
      </Card>
    </div>
  )
}

/* ── Live pilot report & rollout phase gate (Task 26) ─────────────────────────────── */

type GateStatus = 'pass' | 'warn' | 'pending'

function formatSeconds(s: number | null | undefined, empty: string): string {
  if (s == null || !Number.isFinite(s)) return empty
  return s < 10 ? s.toFixed(2) + 's' : s.toFixed(1) + 's'
}

function LivePilotPanel() {
  const exportLocked = useLocked('export')
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const canRead = mode === 'api' && admin != null
  const [from, setFrom] = useState(() => isoDayOf(Date.now() - 6 * 86_400_000))
  const [to, setTo] = useState(() => isoDayOf(Date.now()))
  const [reload, setReload] = useState(0)
  const period = JSON.stringify([admin?.tenant_id, admin?.id, from, to])
  const key = JSON.stringify([period, reload])
  const [report, setReport] = useState<{ key: string; data: ApiPilotReport | null; error?: unknown } | null>(null)
  const [verifiedPeriod, setVerifiedPeriod] = useState<string | null>(null)
  const restoreVerified = verifiedPeriod === period
  const setRestoreVerified = (checked: boolean) => setVerifiedPeriod(checked ? period : null)
  const current = report?.key === key ? report : null
  const data = current?.data ?? null
  const failure = current != null && data == null
  const busy = current == null
  const load = () => setReload((n) => n + 1)

  useEffect(() => setVerifiedPeriod(null), [period])
  useEffect(() => {
    if (!base || !canRead) return
    const c = new AbortController()
    void fetchPilotReport(base, { from, to, signal: c.signal, credentials: 'include' })
      .then((result) => {
        if (!c.signal.aborted) setReport({ key, data: result.from === from && result.to === to ? result : null })
      }, (error: unknown) => {
        if (!c.signal.aborted) setReport({ key, data: null, error })
      })
    return () => c.abort()
  }, [base, canRead, from, to, key])

  if (!base || !canRead) return null

  const empty = t('reports.pilot.noData')
  const onlineSt: GateStatus = data == null || data.active_devices === 0 || data.online_pct == null
    ? 'pending'
    : data.online_pct > 99 ? 'pass' : 'warn'
  const cmdSt: GateStatus = data == null || data.command_samples === 0 || data.command_p95_seconds == null
    ? 'pending'
    : data.command_p95_seconds < 10 ? 'pass' : 'warn'
  const checkinSt: GateStatus = data == null || data.checkin_samples === 0 || data.checkin_p95_seconds == null
    ? 'pending'
    : data.checkin_p95_seconds < 3 ? 'pass' : 'warn'
  const resetSt: GateStatus = data?.manual_reset_status ?? 'pending'
  const remoteSt: GateStatus = data == null || data.remote_total === 0 || data.remote_success_pct == null
    ? 'pending'
    : data.remote_success_pct >= 90 ? 'pass' : 'warn'

  const statusTone = (st: GateStatus) => (st === 'pass' ? 'ok' : st === 'warn' ? 'warn' : 'neutral')
  const statusLabel = (st: GateStatus) => t('reports.pilot.' + st)

  const cards = [
    {
      testId: 'pilot-online',
      title: t('reports.pilot.metrics.onlineTitle'),
      value: data?.online_pct == null ? empty : (Math.round(data.online_pct * 10) / 10) + '%',
      target: t('reports.pilot.metrics.onlineTarget'),
      hint: t('reports.pilot.metrics.onlineHint', { online: fmtNum(data?.online_devices ?? 0), total: fmtNum(data?.active_devices ?? 0) }),
      status: onlineSt,
    },
    {
      testId: 'pilot-command-p95',
      title: t('reports.pilot.metrics.commandTitle'),
      value: formatSeconds(data?.command_p95_seconds, empty),
      target: t('reports.pilot.metrics.commandTarget'),
      hint: t('reports.pilot.metrics.commandHint', { n: fmtNum(data?.command_samples ?? 0) }),
      status: cmdSt,
    },
    {
      testId: 'pilot-checkin',
      title: t('reports.pilot.metrics.checkinTitle'),
      value: formatSeconds(data?.checkin_p95_seconds, empty),
      target: t('reports.pilot.metrics.checkinTarget'),
      hint: t('reports.pilot.metrics.checkinHint', { avg: formatSeconds(data?.checkin_avg_seconds, empty), n: fmtNum(data?.checkin_samples ?? 0) }),
      status: checkinSt,
    },
    {
      testId: 'pilot-resets',
      title: t('reports.pilot.metrics.resetTitle'),
      value: data == null ? empty : fmtNum(data.manual_resets),
      target: t('reports.pilot.metrics.resetTarget'),
      hint: t('reports.pilot.metrics.resetHint', { n: data?.unclassified_resets ?? empty }),
      status: resetSt,
    },
    {
      testId: 'pilot-remote',
      title: t('reports.pilot.metrics.remoteTitle'),
      value: data?.remote_success_pct == null ? empty : Math.round(data.remote_success_pct) + '%',
      target: t('reports.pilot.metrics.remoteTarget'),
      hint: t('reports.pilot.metrics.remoteHint', { ok: fmtNum(data?.remote_connected ?? 0), total: fmtNum(data?.remote_total ?? 0) }),
      status: remoteSt,
    },
  ]

  const exportCsv = () => {
    if (!data) return
    const head = [
      'from', 'to', 'timeZone', 'activeDevices', 'onlineDevices', 'onlinePct',
      'commandSamples', 'commandSeconds', 'checkinSamples', 'checkinAvgSeconds',
      'checkinSeconds', 'manualResets', 'manualResetStatus', 'unclassifiedResets', 'remoteTotal', 'remoteConnected',
      'remotePct', 'restoreConfirmed',
    ].map((k) => t('reports.pilot.csv.' + k))
    const row = csvLine([
      data.from, data.to, data.time_zone ?? 'UTC', data.active_devices, data.online_devices,
      data.online_pct ?? '', data.command_samples, csvSeconds(data.command_p95_seconds),
      data.checkin_samples, csvSeconds(data.checkin_avg_seconds), csvSeconds(data.checkin_p95_seconds),
      data.manual_resets, statusLabel(resetSt), data.unclassified_resets ?? '', data.remote_total, data.remote_connected, data.remote_success_pct ?? '',
      t(restoreVerified ? 'reports.pilot.csv.yes' : 'reports.pilot.csv.no'),
    ])
    const blob = new Blob([csvLine(head) + '\n' + row + '\n'], { type: 'text/csv;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = 'pilot-report-' + data.from + '_' + data.to + '.csv'
    a.click()
    URL.revokeObjectURL(a.href)
    toast({ tone: 'ok', title: t('reports.pilot.exported') })
  }

  const allGatesGreen = onlineSt === 'pass' && cmdSt === 'pass' && checkinSt === 'pass' && resetSt === 'pass' && remoteSt === 'pass' && restoreVerified

  return (
    <div className="px-6 pt-5" data-testid="pilot-report-panel">
      <Card className="p-5">
        <div className="flex flex-wrap items-center gap-2 border-b border-line pb-3">
          <h2 className="title-card">{t('reports.pilot.title')}</h2>
          <label className="ml-2 flex items-center gap-1.5 text-[12px] text-ink-3">
            {t('reports.usage.from')}
            <input type="date" value={from} max={to} onChange={(e) => { setFrom(e.target.value); load() }} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 tnum text-[12px] outline-none focus:border-ink" />
          </label>
          <label className="flex items-center gap-1.5 text-[12px] text-ink-3">
            {t('reports.usage.to')}
            <input type="date" value={to} min={from} onChange={(e) => { setTo(e.target.value); load() }} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 tnum text-[12px] outline-none focus:border-ink" />
          </label>
          <Button size="sm" onClick={load} disabled={busy}>{t('live.reload')}</Button>
          <Button size="sm" className="ml-auto" onClick={exportCsv} disabled={exportLocked || !data}><Download className="size-4" />{t('reports.pilot.exportCsv')}</Button>
        </div>
        <EditionNotice feature="export" className="mt-2.5" />

        <p className="mt-2.5 text-[12px] text-ink-3">
          {t('reports.pilot.hint', { from, to, zone: data?.time_zone || 'UTC' })}
        </p>

        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{formatUserError(current?.error, t, 'reports.pilot.error')}</p>}
        {!failure && data == null && <p className="mt-3 text-[13px] text-ink-3">{t('reports.pilot.loading')}</p>}

        {!failure && data != null && (
          <>
            <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-5">
              {cards.map((c) => (
                <div key={c.testId} data-testid={c.testId} className="flex flex-col rounded-card border border-line bg-surface p-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12px] font-medium text-ink-2">{c.title}</span>
                    <Badge tone={statusTone(c.status)}>{statusLabel(c.status)}</Badge>
                  </div>
                  <div className="mt-2 font-display text-[28px] leading-none font-semibold tnum">{c.value}</div>
                  <div className="mt-1 tnum text-[11px] text-ink-3">{c.target}</div>
                  <div className="mt-auto border-t border-line pt-2 text-[11px] text-ink-3">{c.hint}</div>
                </div>
              ))}
            </div>

            <div className="mt-4 grid gap-4 border-t border-line pt-4 lg:grid-cols-2" data-testid="pilot-gate-checklist">
              <div>
                <div className="mb-2 flex items-center gap-2">
                  <h3 className="text-[13px] font-semibold">{t('reports.pilot.gate.title')}</h3>
                  <span data-testid="pilot-gate-status"><Badge tone={allGatesGreen ? 'ok' : 'neutral'}>{allGatesGreen ? t('reports.pilot.pass') : t('reports.pilot.pending')}</Badge></span>
                </div>
                <ul className="space-y-1.5 text-[12px] text-ink-2">
                  {cards.map((c) => (
                    <li key={c.testId} className="flex items-center justify-between gap-2 rounded border border-line/70 px-2.5 py-1.5">
                      <span className="flex items-center gap-2">
                        {c.status === 'pass'
                          ? <CheckCircle2 aria-hidden className="size-3.5 text-ok" />
                          : <AlertTriangle aria-hidden className={cx('size-3.5', c.status === 'warn' ? 'text-safety-ink' : 'text-ink-3')} />}
                        {c.title} ({c.target})
                      </span>
                      <span className="tnum font-semibold tnum">{c.value}</span>
                    </li>
                  ))}
                  <li className="flex items-center justify-between gap-2 rounded border border-line/70 px-2.5 py-1.5">
                    <label className="flex cursor-pointer items-center gap-2">
                      <input type="checkbox" checked={restoreVerified} onChange={(e) => setRestoreVerified(e.target.checked)} />
                      <span>{t('reports.pilot.gate.restoreConfirm')}</span>
                    </label>
                    <span className="tnum text-[11px] text-ink-3">
                      {t('reports.pilot.gate.restoreInstanceOnly')}
                    </span>
                  </li>
                </ul>
              </div>
              <div>
                <h3 className="mb-2 text-[13px] font-semibold">{t('reports.pilot.gate.stagesTitle')}</h3>
                <ol className="space-y-1.5 text-[12px] text-ink-2">
                  <li className="rounded border border-line/70 px-3 py-1.5">{t('reports.pilot.gate.stages.lab')}</li>
                  <li className="rounded border border-line/70 px-3 py-1.5">{t('reports.pilot.gate.stages.site1Pilot')}</li>
                  <li className="rounded border border-line/70 px-3 py-1.5">{t('reports.pilot.gate.stages.site1Full')}</li>
                  <li className="rounded border border-line/70 px-3 py-1.5">{t('reports.pilot.gate.stages.allSites')}</li>
                </ol>
              </div>
            </div>
            {(admin?.role === 'owner' || admin?.role === 'admin') && data.manual_reset_status && (
              <PilotResetsPanel key={period} base={base} from={from} to={to} reload={load} />
            )}
          </>
        )}
      </Card>
    </div>
  )
}
