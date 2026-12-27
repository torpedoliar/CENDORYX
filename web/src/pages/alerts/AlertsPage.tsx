import { useEffect, useMemo, useState } from 'react'
import { Link, useSearch } from '@tanstack/react-router'
import { BellRing, ChevronRight, Search, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, Button, Card, Led, MechLabel, Segmented } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { devices, siteById, sites, type Device, type Issue, type SiteId } from '../../mock/data'
import { fmtAgo, fmtDateTime, fmtNum } from '../../lib/format'
import { resolveApiBase } from '../../lib/api'
import { useSession } from '../../app/AuthSession'
import { OverviewTabs } from '../../app/AppTabs'
import { LiveAlertsPanel } from './LiveAlertsPanel'

type AlertType = Issue | 'offline'
type Alert = { id: string; device: Device; type: AlertType; at: number }

const TYPES: AlertType[] = ['offline', 'low_battery', 'storage_low', 'outdated_agent', 'v_devOptions', 'v_unapprovedApp', 'v_usbDebug']
const PAGE_SIZE = 25
// The bell links with server alert types; the sample rows use their own names.
const SAMPLE_TYPE: Record<string, AlertType> = { 'device.offline': 'offline', 'device.battery_low': 'low_battery', 'device.storage_low': 'storage_low' }

// Read-only derived alert examples for offline demo/sample inspection; live writes go through LiveAlertsPanel.
const ALERTS: Alert[] = devices.flatMap((device) => {
  const types: AlertType[] = [...(device.status === 'offline' ? ['offline' as const] : []), ...device.issues]
  return types.map((type) => ({
    id: device.id + ':' + type,
    device,
    type,
    at: device.lastSeen,
  }))
}).sort((a, b) => b.at - a.at || a.id.localeCompare(b.id))

function alertTone(type: AlertType): 'danger' | 'warning' | 'offline' {
  return type === 'offline' ? 'offline' : type.startsWith('v_') ? 'danger' : 'warning'
}

export function AlertsPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveAlertsOnlyPage />
  return <SampleAlertsPage />
}

function LiveAlertsOnlyPage() {
  const { t } = useTranslation()
  const apiBase = useMemo(resolveApiBase, [])
  return (
    <div className="pb-8">
      <PageHeader title={t('alerts.title')} subtitle={t('alerts.subtitle')} />
      <div className="mb-4"><OverviewTabs /></div>
      {apiBase
        ? <LiveAlertsPanel base={apiBase} />
        : <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
    </div>
  )
}

function SampleAlertsPage() {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const search = useSearch({ from: '/alerts' })
  const linkedSite = (search.site && search.site in siteById ? search.site : 'all') as SiteId | 'all'
  const linkedType = (search.type && SAMPLE_TYPE[search.type]) || 'all'
  const [site, setSite] = useState<SiteId | 'all'>(linkedSite)
  const [type, setType] = useState<AlertType | 'all'>(linkedType)
  const [page, setPage] = useState(1)
  const apiBase = useMemo(resolveApiBase, [])
  const [source, setSource] = useState<'sample' | 'live'>(apiBase ? 'live' : 'sample')
  const linked = search.type !== undefined || search.site !== undefined
  // A notification link means the sample rows it was counted from.
  useEffect(() => {
    if (!linked) return
    setSite(linkedSite); setType(linkedType); setSource('sample'); setPage(1)
  }, [linked, linkedSite, linkedType])
  const headerActions = <Segmented label={t('live.toggle')} value={source} onChange={setSource} options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />

  const filtered = useMemo(() => {
    const q = query.trim().toLocaleLowerCase()
    return ALERTS.filter((alert) => {
      if (site !== 'all' && alert.device.siteId !== site) return false
      if (type !== 'all' && alert.type !== type) return false
      if (!q) return true
      const d = alert.device
      return [d.id, d.serial, d.model, siteById[d.siteId].name, t('alerts.type.' + alert.type)].some((value) => value.toLocaleLowerCase().includes(q))
    })
  }, [query, site, type, t])

  const pages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE))
  const currentPage = Math.min(page, pages)
  const visible = filtered.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE)
  const clearFilters = () => { setQuery(''); setSite('all'); setType('all'); setPage(1) }
  const hasFilters = query !== '' || site !== 'all' || type !== 'all'

  if (source === 'live') {
    return (
      <div className="pb-8">
        <PageHeader title={t('alerts.title')} subtitle={t('alerts.subtitle')} actions={headerActions} />
        <div className="mb-4"><OverviewTabs /></div>
        {apiBase
          ? <LiveAlertsPanel base={apiBase} />
          : <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
      </div>
    )
  }

  return (
    <div className="pb-8">
      <PageHeader title={t('alerts.title')} subtitle={t('alerts.subtitle')} actions={headerActions} />
      <div className="mb-4"><OverviewTabs /></div>
      <div className="mx-4 mb-4 flex items-start gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6" role="note">
        <BellRing aria-hidden className="mt-0.5 size-4 shrink-0" />
        <span><strong>{t('alerts.mockLabel')}</strong> {t('alerts.sampleReadOnly')}</span>
      </div>

      <div className="flex flex-wrap items-center gap-2 px-4 py-4 sm:px-6">
        <label className="flex h-9 w-full items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink sm:w-[310px]">
          <Search aria-hidden className="size-4 shrink-0 text-ink-3" />
          <span className="sr-only">{t('alerts.search')}</span>
          <input value={query} onChange={(e) => { setQuery(e.target.value); setPage(1) }} placeholder={t('alerts.search')}
            className="min-w-0 w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
          {query && <button type="button" onClick={() => { setQuery(''); setPage(1) }} aria-label={t('alerts.clearSearch')}><X className="size-3.5 text-ink-3" /></button>}
        </label>
        <FilterSelect label={t('alerts.filterSite')} value={site} onChange={(v) => { setSite(v); setPage(1) }} allLabel={t('common.all')}
          options={sites.map((value) => ({ value: value.id, label: value.name, count: ALERTS.filter((a) => a.device.siteId === value.id).length }))} />
        <FilterSelect label={t('alerts.filterType')} value={type} onChange={(v) => { setType(v); setPage(1) }} allLabel={t('common.all')}
          options={TYPES.map((value) => ({ value, label: t('alerts.type.' + value), count: ALERTS.filter((a) => a.type === value).length }))} />
        {hasFilters && <Button variant="ghost" size="sm" onClick={clearFilters}><X className="size-3.5" />{t('alerts.clear')}</Button>}
        <span className="ml-auto font-mono text-[12px] text-ink-3">{t('alerts.showing', { shown: fmtNum(filtered.length), total: fmtNum(ALERTS.length) })}</span>
      </div>

      <Card className="mx-4 overflow-hidden sm:mx-6" data-spot="alerts">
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
            const d = alert.device
            return (
              <div key={alert.id} className="grid gap-3 px-4 py-3.5 hover:bg-sunken/40 lg:grid-cols-[minmax(220px,1.25fr)_minmax(190px,1fr)_minmax(150px,.7fr)_auto] lg:items-center">
                <div className="flex min-w-0 items-start gap-3">
                  <Led tone={alertTone(alert.type)} size={9} label={t('alerts.type.' + alert.type)} />
                  <div className="min-w-0">
                    <div className="text-[14px] font-semibold text-ink">{t('alerts.type.' + alert.type)}</div>
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-ink-3">
                      <Badge tone="warn">{t('alerts.status.open')}</Badge>
                      <time dateTime={new Date(alert.at).toISOString()} title={fmtDateTime(alert.at)}>{fmtAgo(alert.at)}</time>
                    </div>
                  </div>
                </div>
                <div className="min-w-0">
                  <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="inline-flex items-center gap-1.5 hover:underline focus-visible:underline" aria-label={t('alerts.openDevice', { id: d.id })}>
                    <AssetTag id={d.id} /><ChevronRight aria-hidden className="size-3.5 text-ink-3" />
                  </Link>
                  <div className="mt-1 truncate text-[12px] text-ink-3">{d.model} · {d.serial}</div>
                </div>
                <div className="text-[13px] text-ink-2">{siteById[d.siteId].name}</div>
                <div className="flex justify-end"><Badge tone="neutral">{t('live.sample')}</Badge></div>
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
    </div>
  )
}
