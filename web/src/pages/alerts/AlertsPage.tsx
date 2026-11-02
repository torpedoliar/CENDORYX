import { useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { BellRing, Check, ChevronRight, Clock3, RotateCcw, Search, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { devices, siteById, sites, type Device, type Issue, type SiteId } from '../../mock/data'
import { fmtAgo, fmtDateTime, fmtNum } from '../../lib/format'
import { useToast } from '../../app/toast'
import { resolveApiBase } from '../../lib/api'
import { LiveAlertsPanel } from './LiveAlertsPanel'

type AlertType = Issue | 'offline'
type AlertStatus = 'open' | 'acknowledged' | 'snoozed'
type Alert = { id: string; device: Device; type: AlertType; at: number }
type LocalAction = { status: 'acknowledged' } | { status: 'snoozed'; until: number }

const TYPES: AlertType[] = ['offline', 'low_battery', 'storage_low', 'outdated_agent', 'v_devOptions', 'v_unapprovedApp', 'v_usbDebug']
const STATUSES: AlertStatus[] = ['open', 'acknowledged', 'snoozed']
const PAGE_SIZE = 25

// The device snapshot has no alert records. Derive one stable alert per device/issue;
// all action state belongs to this component and is discarded when it unmounts.
const ALERTS: Alert[] = devices.flatMap((device) => {
  const types: AlertType[] = [...(device.status === 'offline' ? ['offline' as const] : []), ...device.issues]
  return types.map((type) => ({
    id: device.id + ':' + type,
    device, type,
    at: device.lastSeen,
  }))
}).sort((a, b) => b.at - a.at || a.id.localeCompare(b.id))

function alertTone(type: AlertType): 'danger' | 'warning' | 'offline' {
  return type === 'offline' ? 'offline' : type.startsWith('v_') ? 'danger' : 'warning'
}

export function AlertsPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const [query, setQuery] = useState('')
  const [status, setStatus] = useState<AlertStatus | 'all'>('all')
  const [site, setSite] = useState<SiteId | 'all'>('all')
  const [type, setType] = useState<AlertType | 'all'>('all')
  const [actions, setActions] = useState<Record<string, LocalAction>>({})
  const [now, setNow] = useState(() => Date.now())
  const [page, setPage] = useState(1)
  const apiBase = useMemo(resolveApiBase, [])
  const [source, setSource] = useState<'sample' | 'live'>(apiBase ? 'live' : 'sample')
  const headerActions = <Segmented label={t('live.toggle')} value={source} onChange={setSource} options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />

  useEffect(() => {
    const interval = window.setInterval(() => setNow(Date.now()), 60_000)
    return () => window.clearInterval(interval)
  }, [])

  const stateOf = (alert: Alert): AlertStatus => {
    const action = actions[alert.id]
    return action?.status === 'snoozed' && action.until <= now ? 'open' : action?.status ?? 'open'
  }
  const counts = { open: 0, acknowledged: 0, snoozed: 0 }
  for (const alert of ALERTS) counts[stateOf(alert)]++

  const filtered = useMemo(() => {
    const q = query.trim().toLocaleLowerCase()
    return ALERTS.filter((alert) => {
      if (status !== 'all' && stateOf(alert) !== status) return false
      if (site !== 'all' && alert.device.siteId !== site) return false
      if (type !== 'all' && alert.type !== type) return false
      if (!q) return true
      const d = alert.device
      return [d.id, d.serial, d.model, siteById[d.siteId].name, t('alerts.type.' + alert.type)].some((value) => value.toLocaleLowerCase().includes(q))
    })
  }, [actions, now, query, site, status, type, t])

  const pages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE))
  const currentPage = Math.min(page, pages)
  const visible = filtered.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE)
  const update = (alert: Alert, action?: LocalAction) => {
    setActions((prev) => {
      const next = { ...prev }
      if (action) next[alert.id] = action
      else delete next[alert.id]
      return next
    })
    if (action) toast({ tone: 'info', title: t('alerts.action.' + action.status), body: t('alerts.localOnly') })
  }
  const clearFilters = () => { setQuery(''); setStatus('all'); setSite('all'); setType('all'); setPage(1) }
  const hasFilters = query !== '' || status !== 'all' || site !== 'all' || type !== 'all'

  if (source === 'live') {
    return (
      <div className="pb-8">
        <PageHeader title={t('alerts.title')} subtitle={t('alerts.subtitle')} actions={headerActions} />
        {apiBase
          ? <LiveAlertsPanel base={apiBase} />
          : <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">{t('live.unavailable')}</div>}
      </div>
    )
  }

  return (
    <div className="pb-8">
      <PageHeader title={t('alerts.title')} subtitle={t('alerts.subtitle')} actions={headerActions} />
      <div className="mx-6 mb-4 flex items-start gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink" role="note">
        <BellRing aria-hidden className="mt-0.5 size-4 shrink-0" />
        <span><strong>{t('alerts.mockLabel')}</strong> {t('alerts.localOnly')}</span>
      </div>

      <div className="grid gap-3 px-6 sm:grid-cols-3">
        {STATUSES.map((key) => (
          <button key={key} onClick={() => { setStatus(status === key ? 'all' : key); setPage(1) }} aria-pressed={status === key}
            className={cx('flex items-center gap-3 rounded-card border bg-surface px-4 py-3 text-left transition-colors', status === key ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
            <Led tone={key === 'open' ? 'danger' : key === 'snoozed' ? 'warning' : 'info'} size={8} label={t('alerts.status.' + key)} />
            <span className="text-[13px] text-ink-2">{t('alerts.status.' + key)}</span>
            <span className="ml-auto font-display text-[26px] leading-none font-semibold tnum">{fmtNum(counts[key])}</span>
          </button>
        ))}
      </div>

      <div className="flex flex-wrap items-center gap-2 px-6 py-4">
        <label className="flex h-9 w-full items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink sm:w-[310px]">
          <Search aria-hidden className="size-4 shrink-0 text-ink-3" />
          <span className="sr-only">{t('alerts.search')}</span>
          <input value={query} onChange={(e) => { setQuery(e.target.value); setPage(1) }} placeholder={t('alerts.search')}
            className="min-w-0 w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
          {query && <button type="button" onClick={() => { setQuery(''); setPage(1) }} aria-label={t('alerts.clearSearch')}><X className="size-3.5 text-ink-3" /></button>}
        </label>
        <FilterSelect label={t('alerts.filterStatus')} value={status} onChange={(v) => { setStatus(v); setPage(1) }} allLabel={t('common.all')}
          options={STATUSES.map((value) => ({ value, label: t('alerts.status.' + value), count: counts[value] }))} />
        <FilterSelect label={t('alerts.filterSite')} value={site} onChange={(v) => { setSite(v); setPage(1) }} allLabel={t('common.all')}
          options={sites.map((value) => ({ value: value.id, label: value.name, count: ALERTS.filter((a) => a.device.siteId === value.id).length }))} />
        <FilterSelect label={t('alerts.filterType')} value={type} onChange={(v) => { setType(v); setPage(1) }} allLabel={t('common.all')}
          options={TYPES.map((value) => ({ value, label: t('alerts.type.' + value), count: ALERTS.filter((a) => a.type === value).length }))} />
        {hasFilters && <Button variant="ghost" size="sm" onClick={clearFilters}><X className="size-3.5" />{t('alerts.clear')}</Button>}
        <span className="ml-auto font-mono text-[12px] text-ink-3">{t('alerts.showing', { shown: fmtNum(filtered.length), total: fmtNum(ALERTS.length) })}</span>
      </div>

      <Card className="mx-6 overflow-hidden">
        <div className="flex flex-wrap items-center gap-3 border-b border-line bg-sunken px-4 py-2.5">
          <MechLabel>{t('alerts.queue')}</MechLabel>
          <span className="font-mono text-[11px] text-ink-3">{t('alerts.snapshot')}</span>
        </div>
        {visible.length === 0 ? (
          <div className="px-6 py-14 text-center">
            <Search className="mx-auto size-7 text-ink-3" aria-hidden />
            <p className="mt-3 text-[15px] font-semibold">{t('alerts.empty')}</p>
            <p className="mt-1 text-[13px] text-ink-3">{t('alerts.emptyHint')}</p>
            {hasFilters && <Button className="mt-4" onClick={clearFilters}>{t('alerts.clear')}</Button>}
          </div>
        ) : <div className="divide-y divide-line">
          {visible.map((alert) => {
            const state = stateOf(alert)
            const d = alert.device
            const action = actions[alert.id]
            return (
              <div key={alert.id} className="grid gap-3 px-4 py-3.5 hover:bg-sunken/40 lg:grid-cols-[minmax(220px,1.25fr)_minmax(190px,1fr)_minmax(150px,.7fr)_minmax(170px,.9fr)] lg:items-center">
                <div className="flex min-w-0 items-start gap-3">
                  <Led tone={alertTone(alert.type)} size={9} label={t('alerts.type.' + alert.type)} />
                  <div className="min-w-0">
                    <div className="text-[14px] font-semibold text-ink">{t('alerts.type.' + alert.type)}</div>
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-ink-3">
                      <Badge tone={state === 'open' ? 'warn' : state === 'snoozed' ? 'info' : 'ok'}>{t('alerts.status.' + state)}</Badge>
                      <time dateTime={new Date(alert.at).toISOString()} title={fmtDateTime(alert.at)}>{fmtAgo(alert.at)}</time>
                    </div>
                    {state === 'snoozed' && action?.status === 'snoozed' && <div className="mt-1 text-[12px] text-ink-3">{t('alerts.until', { time: fmtDateTime(action.until) })}</div>}
                  </div>
                </div>
                <div className="min-w-0">
                  <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="inline-flex items-center gap-1.5 hover:underline focus-visible:underline" aria-label={t('alerts.openDevice', { id: d.id })}>
                    <AssetTag id={d.id} /><ChevronRight aria-hidden className="size-3.5 text-ink-3" />
                  </Link>
                  <div className="mt-1 truncate text-[12px] text-ink-3">{d.model} · {d.serial}</div>
                </div>
                <div className="text-[13px] text-ink-2">{siteById[d.siteId].name}</div>
                <div className="flex flex-wrap items-center gap-1.5 lg:justify-end">
                  {state === 'open' ? <>
                    <Button size="sm" onClick={() => update(alert, { status: 'acknowledged' })}><Check aria-hidden className="size-3.5" />{t('alerts.acknowledge')}</Button>
                    <select aria-label={t('alerts.snooze')} value="" onChange={(e) => { const minutes = Number(e.target.value); if (minutes) update(alert, { status: 'snoozed', until: Date.now() + minutes * 60_000 }) }}
                      className="h-8 max-w-[125px] rounded-ctl border border-line-strong bg-surface px-2 text-[13px] font-semibold text-ink">
                      <option value="">{t('alerts.snooze')}</option>
                      <option value="60">{t('alerts.hour')}</option>
                      <option value="480">{t('alerts.shift')}</option>
                      <option value="1440">{t('alerts.day')}</option>
                    </select>
                  </> : <Button size="sm" variant="ghost" onClick={() => update(alert)}><RotateCcw aria-hidden className="size-3.5" />{state === 'snoozed' ? t('alerts.unsnooze') : t('alerts.reopen')}</Button>}
                </div>
              </div>
            )
          })}
        </div>}
        {filtered.length > PAGE_SIZE && <div className="flex items-center justify-between border-t border-line px-4 py-3 text-[13px] text-ink-2">
          <span>{t('alerts.page', { current: currentPage, total: pages })}</span>
          <div className="flex gap-2">
            <Button size="sm" disabled={currentPage === 1} onClick={() => setPage(currentPage - 1)}>{t('alerts.previous')}</Button>
            <Button size="sm" disabled={currentPage === pages} onClick={() => setPage(currentPage + 1)}>{t('alerts.next')}</Button>
          </div>
        </div>}
      </Card>
      <p className="flex items-center gap-1.5 px-6 pt-3 text-[12px] text-ink-3"><Clock3 aria-hidden className="size-3.5" />{t('alerts.resetNote')}</p>
    </div>
  )
}
