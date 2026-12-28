import { useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useVirtualizer } from '@tanstack/react-virtual'
import { AnimatePresence, motion } from 'motion/react'
import { ArrowDown, ArrowUp, ChevronRight, Download, FolderInput, Lock, MessageSquare, PackagePlus, Plus, RotateCcw, Search, SearchX, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, BatteryGauge, Button, IconTile, Led, MechLabel, Segmented, cx, type Tone } from '../../components/ui'
import { Checkbox, FilterSelect, PageHeader } from '../../components/ui2'
import { devices, groupById, groups, operatorById, siteById, sites, vendors, countBy, type Device, type DeviceStatus, type SiteId, type Vendor } from '../../mock/data'
import { fmtAgo, fmtNum } from '../../lib/format'
import { usePrefs } from '../../lib/prefs'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { DevicesTabs } from '../../app/AppTabs'
import { resolveApiBase } from '../../lib/api'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { LiveDevicesPanel } from './LiveDevicesPanel'

type SortKey = 'device' | 'status' | 'battery' | 'seen'
const STATUS_ORDER: Record<DeviceStatus, number> = { danger: 0, warning: 1, offline: 2, online: 3 }
const STATUSES: DeviceStatus[] = ['online', 'warning', 'danger', 'offline']
const STATUS_TONE: Record<DeviceStatus, Tone> = { online: 'ok', warning: 'warn', danger: 'danger', offline: 'neutral' }
const COLS = 'grid-cols-[44px_minmax(230px,1.2fr)_minmax(140px,1fr)_minmax(170px,1.1fr)_minmax(170px,1.1fr)_140px_64px_96px_32px]'

export function DevicesPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveDevicesOnlyPage />
  return <SampleDevicesPage />
}

function LiveDevicesOnlyPage() {
  const { t } = useTranslation()
  const { admin } = useSession()
  const canEnroll = admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const apiBase = useMemo(resolveApiBase, [])
  return (
    <div className="flex h-full flex-col pb-8">
      <PageHeader
        title={t('devices.title')}
        subtitle={t('live.subtitle')}
        actions={canEnroll && <Link to="/enrollment"><Button variant="primary"><Plus className="size-4" />{t('devices.enroll')}</Button></Link>}
      />
      <div className="mb-3"><DevicesTabs /></div>
      {apiBase
        ? <LiveDevicesPanel base={apiBase} />
        : <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
    </div>
  )
}

function SampleDevicesPage() {
  const { t } = useTranslation()
  const { density } = usePrefs()
  const navigate = useNavigate()
  const toast = useToast()
  const [q, setQ] = useState('')
  const search = useSearch({ from: '/devices' })
  const [status, setStatus] = useState<DeviceStatus | 'all'>(search.status ?? 'all')
  const [site, setSite] = useState<SiteId | 'all'>('all')
  const [group, setGroup] = useState<string | 'all'>('all')
  const [vendor, setVendor] = useState<Vendor | 'all'>('all')
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 }>({ key: 'status', dir: 1 })
  const [sel, setSel] = useState<Set<string>>(new Set())
  const apiBase = useMemo(resolveApiBase, [])
  const [source, setSourceState] = useState<'sample' | 'live'>(apiBase ? 'live' : 'sample')
  const setSource = (next: 'sample' | 'live') => setSourceState(next)

  const filtered = useMemo(() => {
    const s = q.trim().toLowerCase()
    const list = devices.filter((d) => {
      if (status !== 'all' && d.status !== status) return false
      if (site !== 'all' && d.siteId !== site) return false
      if (group !== 'all' && d.groupId !== group) return false
      if (vendor !== 'all' && d.vendor !== vendor) return false
      if (s) {
        const h = d.holderId ? operatorById[d.holderId] : null
        const hay = d.id + ' ' + d.serial + ' ' + (d.imei ?? '') + ' ' + d.model + ' ' + (h ? h.name + ' ' + h.emp : '')
        if (!hay.toLowerCase().includes(s)) return false
      }
      return true
    })
    const cmp: Record<SortKey, (a: Device, b: Device) => number> = {
      device: (a, b) => a.id.localeCompare(b.id),
      status: (a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || a.battery - b.battery,
      battery: (a, b) => a.battery - b.battery,
      seen: (a, b) => b.lastSeen - a.lastSeen,
    }
    return [...list].sort((a, b) => cmp[sort.key](a, b) * sort.dir)
  }, [q, status, site, group, vendor, sort])

  const statusCounts = useMemo(() => countBy(devices, (d) => d.status), [])
  const rowH = density === 'compact' ? 40 : 56
  const scrollRef = useRef<HTMLDivElement>(null)
  const virt = useVirtualizer({ count: filtered.length, getScrollElement: () => scrollRef.current, estimateSize: () => rowH, overscan: 12 })

  const allSel = filtered.length > 0 && filtered.every((d) => sel.has(d.id))
  const someSel = !allSel && filtered.some((d) => sel.has(d.id))
  const toggle = (id: string) => setSel((s) => { const n = new Set(s); n.has(id) ? n.delete(id) : n.add(id); return n })
  const toggleAll = () => setSel(allSel ? new Set() : new Set(filtered.map((d) => d.id)))
  const anyFilter = q || status !== 'all' || site !== 'all' || group !== 'all' || vendor !== 'all'
  const clear = () => { setQ(''); setStatus('all'); setSite('all'); setGroup('all'); setVendor('all') }
  const sortBy = (key: SortKey) => setSort((s) => ({ key, dir: s.key === key ? (s.dir === 1 ? -1 : 1) : 1 }))

  const bulk = (action: string) => {
    toast({ tone: 'ok', title: t('devices.queued', { action: t('devices.bulk.' + action), count: sel.size }), body: t('devices.willApply') })
    setSel(new Set())
  }

  const groupOptions = groups.filter((g) => site === 'all' || g.siteId === site)

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title={t('devices.title')}
        subtitle={source === 'live' ? t('live.subtitle') : t('devices.subtitle', { count: fmtNum(devices.length) as unknown as number, sites: sites.length })}
        actions={<>
          <Segmented label={t('live.toggle')} value={source} onChange={setSource}
            options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />
          <Button><Download className="size-4" />{t('devices.export')}</Button>
          <Link to="/enrollment"><Button variant="primary"><Plus className="size-4" />{t('devices.enroll')}</Button></Link>
        </>}
      />
      <div className="mb-3"><DevicesTabs /></div>

      {source === 'live' && apiBase && <LiveDevicesPanel base={apiBase} />}
      {source === 'live' && !apiBase && <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
      {/* status summary strip */}
      <div className={cx('grid grid-cols-2 gap-3 px-4 sm:px-6 lg:grid-cols-4', source === 'live' && 'hidden')}>
        {STATUSES.map((s) => {
          const on = status === s
          return (
            <button
              key={s} onClick={() => setStatus(on ? 'all' : s)} aria-pressed={on}
              className={cx('flex items-center gap-3 rounded-card border bg-surface p-3 text-left transition-colors duration-[120ms] sm:px-4', on ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}
            >
              <IconTile size="sm" tone={STATUS_TONE[s]} className="max-sm:hidden"><Led tone={s} live={s === 'online'} size={10} /></IconTile>
              <span className="flex items-center gap-2 text-[13px] font-medium text-ink-2"><span className="sm:hidden"><Led tone={s} /></span>{t('status.' + s)}</span>
              <span className="ml-auto font-display text-[26px] leading-none font-semibold tnum">{fmtNum(statusCounts[s] ?? 0)}</span>
            </button>
          )
        })}
      </div>

      {/* filters */}
      <div className={cx('flex flex-wrap items-center gap-2 px-4 pt-4 pb-3 sm:px-6', source === 'live' && 'hidden')}>
        <label className="flex h-10 w-full items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink sm:w-[320px]">
          <Search className="size-4 text-ink-3" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t('devices.filterSearch')} className="w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
          {q && <button onClick={() => setQ('')} aria-label={t('devices.clearInput')}><X className="size-3.5 text-ink-3" /></button>}
        </label>
        <FilterSelect label={t('devices.status')} value={status} onChange={setStatus} allLabel={t('devices.all')}
          options={STATUSES.map((s) => ({ value: s, label: <><Led tone={s} size={7} />{t('status.' + s)}</>, count: statusCounts[s] }))} />
        <FilterSelect label={t('devices.site')} value={site} onChange={(v) => { setSite(v); setGroup('all') }} allLabel={t('devices.all')}
          options={sites.map((s) => ({ value: s.id, label: s.name, count: devices.filter((d) => d.siteId === s.id).length }))} />
        <FilterSelect label={t('devices.group')} value={group} onChange={setGroup} allLabel={t('devices.all')}
          options={groupOptions.map((g) => ({ value: g.id, label: <>{g.name}{site === 'all' && <span className="text-ink-3">· {siteById[g.siteId].name.split(' ')[0]}</span>}</>, count: g.size }))} />
        <FilterSelect label={t('devices.vendor')} value={vendor} onChange={setVendor} allLabel={t('devices.all')}
          options={vendors.map((v) => ({ value: v, label: v, count: devices.filter((d) => d.vendor === v).length }))} />
        {anyFilter && <Button variant="ghost" size="sm" onClick={clear}><X className="size-3.5" />{t('devices.clear')}</Button>}
        <span className="ml-auto font-mono text-[12px] text-ink-3">{t('devices.showing', { shown: fmtNum(filtered.length), total: fmtNum(devices.length) })}</span>
      </div>

      {/* table */}
      <div className={cx('relative mx-4 mb-6 flex min-h-0 flex-1 flex-col overflow-hidden rounded-card border border-line bg-surface sm:mx-6', source === 'live' && 'hidden')}>
        <div ref={scrollRef} className="min-h-0 flex-1 overflow-auto">
          <div className="min-w-[1106px]">
            <div className={cx('sticky top-0 z-10 grid h-11 items-center border-b border-line bg-paper', COLS)} role="row">
              <div className="pl-4"><Checkbox on={allSel} mixed={someSel} onClick={toggleAll} label="Select all" /></div>
              <SortHead label={t('devices.col.device')} k="device" sort={sort} onSort={sortBy} />
              <SortHead label={t('devices.col.status')} k="status" sort={sort} onSort={sortBy} />
              <div className="px-3"><MechLabel>{t('devices.col.holder')}</MechLabel></div>
              <div className="px-3"><MechLabel>{t('devices.col.location')}</MechLabel></div>
              <SortHead label={t('devices.col.battery')} k="battery" sort={sort} onSort={sortBy} />
              <div className="px-3"><MechLabel>{t('devices.col.os')}</MechLabel></div>
              <SortHead label={t('devices.col.seen')} k="seen" sort={sort} onSort={sortBy} />
              <div />
            </div>
            {filtered.length === 0 ? (
              <div className="flex flex-col items-center gap-3 py-20 text-center">
                <SearchX className="size-8 text-ink-3" />
                <p className="text-[14px] text-ink-2">{t('devices.empty')}</p>
                <Button size="sm" onClick={clear}>{t('devices.clear')}</Button>
              </div>
            ) : (
              <div style={{ height: virt.getTotalSize(), position: 'relative' }}>
                {virt.getVirtualItems().map((vi) => {
                  const d = filtered[vi.index]
                  return <Row key={d.id} d={d} h={rowH} top={vi.start} on={sel.has(d.id)} onToggle={() => toggle(d.id)} onOpen={() => navigate({ to: '/devices/$deviceId', params: { deviceId: d.id } })} compact={density === 'compact'} />
                })}
              </div>
            )}
            <div className="h-16" />
          </div>
        </div>

        <AnimatePresence>
          {sel.size > 0 && (
            <motion.div
              initial={{ y: 64, opacity: 0 }} animate={{ y: 0, opacity: 1 }} exit={{ y: 64, opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
              className="absolute inset-x-4 bottom-3 z-20 flex items-center gap-3 rounded-card bg-graphite px-4 py-2 text-on-graphite shadow-[0_10px_30px_rgba(0,0,0,.22)]"
            >
              <span className="font-display text-[24px] leading-none font-semibold text-accent-on-graphite tnum">{fmtNum(sel.size)}</span>
              <span className="text-[14px] opacity-80">{t('devices.selected')}</span>
              <div className="ml-auto flex gap-1">
                {([[Lock, 'lock'], [RotateCcw, 'reboot'], [MessageSquare, 'message'], [PackagePlus, 'install'], [FolderInput, 'move']] as const).map(([Icon, k]) => (
                  <button key={k} onClick={() => bulk(k)} className="inline-flex h-8 items-center gap-1.5 rounded-ctl px-3 text-[13px] font-semibold hover:bg-white/10 dark:hover:bg-black/10">
                    <Icon className="size-4" />{t('devices.bulk.' + k)}
                  </button>
                ))}
                <button onClick={() => setSel(new Set())} aria-label="Clear selection" className="inline-flex size-8 items-center justify-center rounded-ctl hover:bg-white/10 dark:hover:bg-black/10"><X className="size-4" /></button>
              </div>
            </motion.div>
          )}
        </AnimatePresence>
      </div>
    </div>
  )
}

function SortHead({ label, k, sort, onSort }: { label: string; k: SortKey; sort: { key: SortKey; dir: 1 | -1 }; onSort: (k: SortKey) => void }) {
  const on = sort.key === k
  return (
    <button onClick={() => onSort(k)} className="flex items-center gap-1 px-3 text-left">
      <MechLabel className={on ? 'text-ink' : undefined}>{label}</MechLabel>
      {on && (sort.dir === 1 ? <ArrowUp className="size-3 text-ink" /> : <ArrowDown className="size-3 text-ink" />)}
    </button>
  )
}

function Row({ d, h, top, on, onToggle, onOpen, compact }: { d: Device; h: number; top: number; on: boolean; onToggle: () => void; onOpen: () => void; compact: boolean }) {
  const { t } = useTranslation()
  const holder = d.holderId ? operatorById[d.holderId] : null
  const g = groupById[d.groupId]
  const note = d.status === 'online' ? t('status.compliant') : d.status === 'offline' ? t('status.offline') : t('issue.' + d.issues[0])
  return (
    <div
      role="row" onClick={onOpen}
      className={cx('group absolute inset-x-0 grid cursor-pointer items-center border-b border-line text-[14px] transition-colors duration-[120ms]', COLS, on ? 'bg-safety-soft' : 'hover:bg-sunken/60')}
      style={{ height: h, transform: `translateY(${top}px)` }}
    >
      <div className="relative flex h-full items-center pl-4" onClick={(e) => e.stopPropagation()}>
        {on && <span className="absolute inset-y-0 left-0 w-[3px] bg-safety" />}
        <Checkbox on={on} onClick={onToggle} label={'Select ' + d.id} />
      </div>
      <div className={cx('flex min-w-0 px-3', compact ? 'items-center gap-3' : 'flex-col items-start justify-center gap-1')}>
        <AssetTag id={d.id} />
        <span className="max-w-full truncate text-[13px] text-ink-2">{d.model}</span>
      </div>
      <div className="flex min-w-0 items-center gap-2 px-3">
        <Led tone={d.status} live={d.status === 'online'} />
        <span className={cx('truncate', d.status === 'danger' && 'font-medium text-danger')}>{note}</span>
      </div>
      <div className="flex min-w-0 items-center gap-2 px-3">
        {holder ? (<><span className="truncate">{holder.name}</span>{!compact && <span className="font-mono text-[12px] whitespace-nowrap text-ink-3">{holder.emp}</span>}</>)
          : d.mode === 'shared_anonymous' ? <span className="truncate text-ink-3">{t('devices.anonymous')}</span>
          : <span className="text-ink-3">{t('devices.unassigned')}</span>}
      </div>
      <div className="min-w-0 truncate px-3 text-ink-2">
        {siteById[d.siteId].name}<span className="text-ink-3"> · {g.name}</span>
      </div>
      <div className="px-3"><BatteryGauge level={d.battery} charging={d.charging} /></div>
      <div className="px-3 font-mono text-[12px] text-ink-2">{d.android}</div>
      <div className={cx('px-3 font-mono text-[12px]', d.status === 'offline' ? 'text-ink-3' : 'text-ink-2')}>{fmtAgo(d.lastSeen)}</div>
      <div><ChevronRight className="size-4 text-ink-3 opacity-0 transition-opacity group-hover:opacity-100" /></div>
    </div>
  )
}
