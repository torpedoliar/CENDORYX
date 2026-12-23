import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useVirtualizer } from '@tanstack/react-virtual'
import { Archive, Bot, ChevronRight, Copy, Download, Info, Link2, Lock, ScrollText, Search, ServerCog, ShieldCheck, User, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { AUDIT_ACTIONS, AUDIT_ACTORS, AUDIT_RANGE_START, AUDIT_RETENTION_YEARS, auditChainHead, auditEntries, auditFirstAt, auditLastAt, auditTotal, type ActorKind, type AuditAction, type AuditEntry, type AuditRange, type AuditResult, type RoleKey, type ServiceKey } from '../../mock/audit'
import { deviceById, groupById, operatorById, policyById, siteById, sites, type SiteId } from '../../mock/data'
import { fmtAgo, fmtDate, fmtDateTime, fmtNum, fmtTime } from '../../lib/format'
import { usePrefs } from '../../lib/prefs'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { ReportsTabs } from '../../app/AppTabs'
import { resolveApiBase } from '../../lib/api'
import { LiveAuditPanel } from './LiveAuditPanel'

const COLS = 'grid-cols-[106px_minmax(0,1.1fr)_minmax(120px,1.25fr)_minmax(0,1.05fr)_minmax(0,.8fr)_96px_112px]'
const LED_TONE: Record<AuditResult, 'online' | 'warning' | 'danger'> = { success: 'online', denied: 'warning', failed: 'danger' }
const RANGES: AuditRange[] = ['today', 'd7', 'd30']

const shortHash = (hash: string) => hash.slice(0, 8) + '…' + hash.slice(-6)
const pad = (n: number) => String(n).padStart(6, '0')

/* One source of truth for every label the log renders. */
function useAuditLabels() {
  const { t } = useTranslation()
  return useMemo(() => {
    const actorKind = (kind: ActorKind) => t('audit.actor.' + kind)
    const role = (key: RoleKey) => t('audit.role.' + key)
    const service = (key: ServiceKey) => t('audit.service.' + key)
    const action = (key: AuditAction) => t('audit.action.' + key)
    const result = (key: AuditResult) => t('audit.result.' + key)
    const siteName = (id: SiteId | null) => (id ? siteById[id].name : t('audit.allSites'))
    const actorName = (e: AuditEntry) =>
      e.actor.kind === 'admin' ? e.actor.name : e.actor.kind === 'agent' ? t('audit.actorName.agent') : service(e.actor.service)
    const actorSub = (e: AuditEntry) =>
      e.actor.kind === 'admin' ? role(e.actor.role) : e.actor.kind === 'agent' ? e.actor.agentId : t('audit.actorName.system')
    const target = (e: AuditEntry): { label: string; sub?: string; deviceId?: string; mono?: boolean } => {
      const tg = e.target
      if (!tg) return { label: t('audit.none') }
      if (tg.kind === 'device') {
        const device = deviceById[tg.deviceId]
        return { label: tg.deviceId, sub: device ? device.model : undefined, deviceId: tg.deviceId, mono: true }
      }
      if (tg.kind === 'policy') {
        const policy = policyById[tg.policyId]
        const group = groupById[tg.groupId]
        return { label: policy ? policy.name + ' v' + policy.version : tg.policyId, sub: group ? group.name : undefined }
      }
      if (tg.kind === 'token') return { label: tg.code, sub: groupById[tg.groupId] ? groupById[tg.groupId].name : undefined, mono: true }
      if (tg.kind === 'operator') {
        const operator = operatorById[tg.operatorId]
        return { label: operator ? operator.name : tg.operatorId, sub: operator ? operator.emp : undefined }
      }
      if (tg.kind === 'setting') return { label: t('audit.setting.' + tg.setting) }
      return { label: service(tg.service) }
    }
    return { actorKind, role, service, action, result, siteName, actorName, actorSub, target }
  }, [t])
}

export function AuditLogPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveAuditOnlyPage />
  return <SampleAuditLogPage />
}

function LiveAuditOnlyPage() {
  const { t } = useTranslation()
  const apiBase = useMemo(resolveApiBase, [])
  return (
    <div className="flex h-full flex-col pb-8">
      <PageHeader title={t('audit.title')} subtitle={t('audit.subtitle')} />
      <div className="mb-3"><ReportsTabs /></div>
      {apiBase
        ? <LiveAuditPanel base={apiBase} />
        : <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">{t('live.unavailable')}</div>}
    </div>
  )
}

function SampleAuditLogPage() {
  const { t } = useTranslation()
  const { density } = usePrefs()
  const toast = useToast()
  const labels = useAuditLabels()
  const [query, setQuery] = useState('')
  const [actor, setActor] = useState<ActorKind | 'all'>('all')
  const [action, setAction] = useState<AuditAction | 'all'>('all')
  const [site, setSite] = useState<SiteId | 'all'>('all')
  const [range, setRange] = useState<AuditRange>('d30')
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const apiBase = useMemo(resolveApiBase, [])
  const [source, setSource] = useState<'sample' | 'live'>(apiBase ? 'live' : 'sample')

  const mock = () => toast({ tone: 'info', title: t('audit.mockAction') })
  const headerActions = <>
    <Segmented label={t('live.toggle')} value={source} onChange={setSource}
      options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />
    <Button onClick={mock}><ShieldCheck aria-hidden className="size-4" />{t('audit.integrity.verify')}</Button>
    <Button variant="primary" onClick={mock}><Download aria-hidden className="size-4" />{t('audit.export')}</Button>
  </>

  // Searchable text per record, rebuilt only when the language changes.
  const haystack = useMemo(() => {
    const map = new Map<string, string>()
    for (const e of auditEntries) {
      const tg = labels.target(e)
      map.set(e.id, [
        labels.actorName(e), labels.actorSub(e), labels.action(e.action),
        tg.label, tg.sub ?? '', labels.siteName(e.siteId), e.ip, e.requestId, e.id, e.idemKey,
      ].join(' ').toLocaleLowerCase())
    }
    return map
  }, [labels])

  const filtered = useMemo(() => {
    const needle = query.trim().toLocaleLowerCase()
    const from = AUDIT_RANGE_START[range]
    return auditEntries.filter((e) => {
      if (e.at < from) return false
      if (actor !== 'all' && e.actor.kind !== actor) return false
      if (action !== 'all' && e.action !== action) return false
      if (site !== 'all' && e.siteId !== site) return false
      if (!needle) return true
      return (haystack.get(e.id) ?? '').includes(needle)
    })
  }, [action, actor, haystack, query, range, site])

  const selected = useMemo(() => (selectedId ? auditEntries.find((e) => e.id === selectedId) ?? null : null), [selectedId])

  const compact = density === 'compact'
  const rowH = compact ? 38 : 48
  const scrollRef = useRef<HTMLDivElement>(null)
  const virt = useVirtualizer({ count: filtered.length, getScrollElement: () => scrollRef.current, estimateSize: () => rowH, overscan: 10 })

  useEffect(() => { virt.measure() }, [rowH, virt])
  useEffect(() => { virt.scrollToOffset(0) }, [action, actor, query, range, site, virt])

  const hasFilters = query !== '' || actor !== 'all' || action !== 'all' || site !== 'all' || range !== 'd30'
  const clearFilters = () => { setQuery(''); setActor('all'); setAction('all'); setSite('all'); setRange('d30') }

  const onGridKeyDown = (ev: KeyboardEvent<HTMLDivElement>) => {
    if (ev.key === 'Escape') { setSelectedId(null); return }
    if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp') return
    if (filtered.length === 0) return
    ev.preventDefault()
    const cur = filtered.findIndex((e) => e.id === selectedId)
    const next = ev.key === 'ArrowDown' ? Math.min(filtered.length - 1, cur + 1) : Math.max(0, cur < 0 ? 0 : cur - 1)
    setSelectedId(filtered[next].id)
    virt.scrollToIndex(next, { align: 'auto' })
  }

  if (source === 'live') {
    return (
      <div className="flex h-full flex-col">
        <PageHeader title={t('audit.title')} subtitle={t('audit.subtitle')} actions={headerActions} />
        <div className="mb-3"><ReportsTabs /></div>
        {apiBase
          ? <LiveAuditPanel base={apiBase} />
          : <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">{t('live.unavailable')}</div>}
      </div>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title={t('audit.title')}
        subtitle={t('audit.subtitle')}
        actions={headerActions}
      />
      <div className="mb-3"><ReportsTabs /></div>

      {/* 1 · integrity banner */}
      <Card className="mx-6 mb-3">
        <div className="grid divide-y divide-line sm:grid-cols-3 sm:divide-x sm:divide-y-0">
          <div className="flex items-start gap-2.5 px-4 py-2.5">
            <ShieldCheck aria-hidden className="mt-0.5 size-4 shrink-0 text-ink-3" />
            <div className="min-w-0">
              <MechLabel className="block">{t('audit.integrity.appendOnly')}</MechLabel>
              <div className="mt-0.5 flex items-center gap-1.5 text-[13px] font-medium">
                <Led tone="online" size={7} label={t('audit.integrity.appendOnlyValue')} />
                {t('audit.integrity.appendOnlyValue')}
              </div>
              <p className="mt-0.5 text-[11px] leading-4 text-ink-3">{t('audit.integrity.appendOnlyHint')}</p>
            </div>
          </div>
          <div className="flex items-start gap-2.5 px-4 py-2.5">
            <Archive aria-hidden className="mt-0.5 size-4 shrink-0 text-ink-3" />
            <div className="min-w-0">
              <MechLabel className="block">{t('audit.integrity.retention')}</MechLabel>
              <div className="mt-0.5 text-[13px] font-medium tnum">{t('audit.integrity.retentionValue', { years: AUDIT_RETENTION_YEARS })}</div>
              <p className="mt-0.5 text-[11px] leading-4 text-ink-3">{t('audit.integrity.retentionHint')}</p>
            </div>
          </div>
          <div className="flex items-start gap-2.5 px-4 py-2.5">
            <Link2 aria-hidden className="mt-0.5 size-4 shrink-0 text-ink-3" />
            <div className="min-w-0 flex-1">
              <MechLabel className="block">{t('audit.integrity.chain')}</MechLabel>
              <div className="mt-0.5 flex items-center gap-1.5 text-[13px] font-medium">
                <Led tone="info" size={7} label={t('audit.integrity.chainValue')} />
                {t('audit.integrity.chainValue')}
              </div>
              <ul className="mt-1 space-y-[1px]">
                {auditChainHead.map((e) => (
                  <li key={e.id} className="flex items-baseline gap-1.5 font-mono text-[11px] text-ink-3">
                    <span className="text-ink-2">#{pad(e.seq)}</span>
                    <span className="truncate">{shortHash(e.hash)}</span>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        </div>
      </Card>

      {/* thin sample-data banner */}
      <div className="mx-6 mb-3 flex flex-wrap items-center gap-x-2 gap-y-0.5 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-1.5 text-[12px] text-safety-ink" role="note">
        <Info aria-hidden className="size-3.5 shrink-0" />
        <strong>{t('audit.mockBanner')}</strong>
        <span>{t('audit.mockDetail')}</span>
        <span className="ml-auto font-mono text-[11px] tnum">{t('audit.integrity.events', { n: fmtNum(auditTotal) })}</span>
      </div>

      {/* 2 · filters */}
      <div className="flex flex-wrap items-center gap-2 px-6 pb-3">
        <label className="flex h-9 w-full items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink sm:w-[300px]">
          <Search aria-hidden className="size-4 shrink-0 text-ink-3" />
          <span className="sr-only">{t('audit.search')}</span>
          <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('audit.search')}
            className="w-full min-w-0 bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
          {query && <button type="button" onClick={() => setQuery('')} aria-label={t('audit.clearSearch')}><X className="size-3.5 text-ink-3" /></button>}
        </label>
        <FilterSelect label={t('audit.filterActor')} value={actor} onChange={setActor} allLabel={t('common.all')}
          options={AUDIT_ACTORS.map((value) => ({ value, label: labels.actorKind(value), count: auditEntries.filter((e) => e.actor.kind === value).length }))} />
        <FilterSelect label={t('audit.filterAction')} value={action} onChange={setAction} allLabel={t('common.all')}
          options={AUDIT_ACTIONS.map((value) => ({ value, label: labels.action(value), count: auditEntries.filter((e) => e.action === value).length }))} />
        <FilterSelect label={t('audit.filterSite')} value={site} onChange={setSite} allLabel={t('common.all')}
          options={sites.map((s) => ({ value: s.id, label: s.name, count: auditEntries.filter((e) => e.siteId === s.id).length }))} />
        <Segmented label={t('audit.range')} value={range} onChange={setRange}
          options={RANGES.map((value) => ({ value, label: t('audit.rangeOpt.' + value) }))} />
        {hasFilters && <Button variant="ghost" size="sm" onClick={clearFilters}><X aria-hidden className="size-3.5" />{t('audit.clear')}</Button>}
        <span className="ml-auto font-mono text-[12px] text-ink-3 tnum">{t('audit.showing', { shown: fmtNum(filtered.length), total: fmtNum(auditTotal) })}</span>
      </div>

      {/* 3 + 4 · virtualised log and detail panel */}
      <div className="flex min-h-0 flex-1 flex-col gap-3 px-6 pb-6 xl:flex-row">
        <Card className="flex min-h-[320px] min-w-0 flex-1 flex-col overflow-hidden xl:min-h-0">
          <div className="flex flex-wrap items-center gap-3 border-b border-line bg-sunken px-4 py-2">
            <MechLabel>{t('audit.table')}</MechLabel>
            <span className="font-mono text-[11px] text-ink-3">{t('audit.newestFirst')}</span>
            <span className="hidden font-mono text-[11px] text-ink-3 tnum md:inline">{fmtDate(auditFirstAt)} → {fmtDate(auditLastAt)}</span>
            <span className="ml-auto font-mono text-[11px] text-ink-3">{t('audit.kbd')}</span>
          </div>
          <div
            ref={scrollRef} role="grid" aria-label={t('audit.table')} aria-colcount={7} aria-rowcount={filtered.length + 1}
            onKeyDown={onGridKeyDown} className="min-h-0 flex-1 overflow-auto"
          >
            <div className="min-w-[860px]">
              <div role="rowgroup">
                <div role="row" className={cx('sticky top-0 z-10 grid h-9 items-center border-b border-line bg-sunken', COLS)}>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.time')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.actor')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.action')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.target')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.site')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.result')}</MechLabel></div>
                  <div role="columnheader" className="px-3"><MechLabel>{t('audit.col.ip')}</MechLabel></div>
                </div>
              </div>
              {filtered.length === 0 ? (
                <div className="flex flex-col items-center gap-3 px-6 py-20 text-center">
                  <Search aria-hidden className="size-7 text-ink-3" />
                  <p className="text-[15px] font-semibold">{t('audit.empty')}</p>
                  <p className="text-[13px] text-ink-3">{t('audit.emptyHint')}</p>
                  {hasFilters && <Button size="sm" onClick={clearFilters}>{t('audit.clear')}</Button>}
                </div>
              ) : (
                <div role="rowgroup" style={{ height: virt.getTotalSize(), position: 'relative' }}>
                  {virt.getVirtualItems().map((vi) => {
                    const entry = filtered[vi.index]
                    return (
                      <Row key={entry.id} entry={entry} top={vi.start} height={rowH} compact={compact}
                        selected={entry.id === selectedId} onSelect={() => setSelectedId(entry.id)} />
                    )
                  })}
                </div>
              )}
            </div>
          </div>
        </Card>

        <Card className={cx('min-h-[280px] flex-col overflow-hidden xl:w-[320px] xl:shrink-0 xl:min-h-0', selected ? 'flex' : 'hidden xl:flex')}>
          <DetailPanel entry={selected} onClose={() => setSelectedId(null)} onMock={mock} />
        </Card>
      </div>
    </div>
  )
}

/* ── Table row ──────────────────────────────────────────────────────── */
function ActorIcon({ kind }: { kind: ActorKind }) {
  const Icon = kind === 'admin' ? User : kind === 'agent' ? Bot : ServerCog
  return <Icon aria-hidden className="size-3.5" />
}

function Row({ entry, top, height, compact, selected, onSelect }: {
  entry: AuditEntry; top: number; height: number; compact: boolean; selected: boolean; onSelect: () => void
}) {
  const labels = useAuditLabels()
  const target = labels.target(entry)
  const select = (ev: KeyboardEvent<HTMLDivElement>) => {
    if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); onSelect() }
  }
  return (
    <div
      role="row" aria-selected={selected} tabIndex={0} onClick={onSelect} onKeyDown={select}
      className={cx(
        'absolute inset-x-0 grid cursor-pointer items-center border-b border-line text-[14px] transition-colors duration-[120ms]',
        COLS,
        selected ? 'bg-safety-soft' : 'hover:bg-sunken/60',
      )}
      style={{ height, transform: 'translateY(' + top + 'px)' }}
    >
      {selected && <span aria-hidden className="absolute inset-y-0 left-0 w-[3px] bg-safety" />}
      <div role="gridcell" className="min-w-0 px-3">
        <div className="truncate font-mono text-[12px] tnum text-ink-2">{fmtTime(entry.at, true)}</div>
        {!compact && <div className="truncate font-mono text-[10px] leading-4 text-ink-3">{fmtDate(entry.at)}</div>}
      </div>
      <div role="gridcell" className="flex min-w-0 items-center gap-2 px-3">
        <span aria-hidden className="flex size-6 shrink-0 items-center justify-center rounded-[4px] bg-sunken text-ink-3">
          <ActorIcon kind={entry.actor.kind} />
        </span>
        <div className="min-w-0">
          <div className="truncate text-[13px] font-medium">{labels.actorName(entry)}</div>
          {!compact && <div className="truncate font-mono text-[11px] text-ink-3">{labels.actorSub(entry)}</div>}
        </div>
      </div>
      <div role="gridcell" className="min-w-0 px-3">
        <div className="truncate text-[13px] font-medium">{labels.action(entry.action)}</div>
        {!compact && <div className="truncate font-mono text-[11px] text-ink-3">{entry.id}</div>}
      </div>
      <div role="gridcell" className="min-w-0 px-3">
        <div className={cx('truncate text-[13px]', target.mono && 'font-mono text-[12px]')}>{target.label}</div>
        {!compact && target.sub && <div className="truncate text-[11px] text-ink-3">{target.sub}</div>}
      </div>
      <div role="gridcell" className="min-w-0 truncate px-3 text-[13px] text-ink-2">{labels.siteName(entry.siteId)}</div>
      <div role="gridcell" className="flex min-w-0 items-center gap-2 px-3">
        <Led tone={LED_TONE[entry.result]} size={8} label={labels.result(entry.result)} />
        <span className={cx('truncate text-[13px]', entry.result === 'failed' ? 'font-medium text-danger' : entry.result === 'denied' ? 'font-medium text-safety-ink' : 'text-ink-2')}>
          {labels.result(entry.result)}
        </span>
      </div>
      <div role="gridcell" className="min-w-0 truncate px-3 font-mono text-[12px] text-ink-2">{entry.ip}</div>
    </div>
  )
}

/* ── Detail panel ───────────────────────────────────────────────────── */
function Field({ label, mono, children }: { label: string; mono?: boolean; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[92px_minmax(0,1fr)] gap-2 border-b border-line py-1.5 last:border-b-0">
      <dt className="pt-[3px]"><MechLabel>{label}</MechLabel></dt>
      <dd className={cx('min-w-0 text-[13px] text-ink-2 break-words', mono && 'font-mono text-[11px]')}>{children}</dd>
    </div>
  )
}

function DetailPanel({ entry, onClose, onMock }: { entry: AuditEntry | null; onClose: () => void; onMock: () => void }) {
  const { t } = useTranslation()
  const labels = useAuditLabels()
  const toast = useToast()

  if (!entry) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-2 px-6 py-10 text-center">
        <ScrollText aria-hidden className="size-7 text-ink-3" />
        <p className="text-[14px] font-semibold">{t('audit.detail.empty')}</p>
        <p className="max-w-[260px] text-[12px] text-ink-3">{t('audit.detail.emptyHint')}</p>
        <p className="mt-2 rounded-ctl bg-sunken px-2 py-1 font-mono text-[11px] text-ink-3">{t('audit.kbd')}</p>
      </div>
    )
  }

  const target = labels.target(entry)
  const copy = (value: string) => {
    const pending = navigator.clipboard?.writeText(value)
    if (pending) void pending.catch(() => {})
    toast({ tone: 'info', title: t('audit.detail.copied'), body: value })
  }
  const copyButton = (value: string) => (
    <button type="button" onClick={() => copy(value)} aria-label={t('audit.detail.copy')}
      className="ml-1 inline-flex size-5 shrink-0 items-center justify-center rounded-[3px] align-middle text-ink-3 hover:bg-sunken hover:text-ink">
      <Copy aria-hidden className="size-3" />
    </button>
  )

  return (
    <>
      <div className="flex items-center gap-2 border-b border-line bg-sunken px-4 py-2">
        <Led tone={LED_TONE[entry.result]} size={8} label={labels.result(entry.result)} />
        <span className="text-[13px] font-semibold">{labels.result(entry.result)}</span>
        <span className="font-mono text-[11px] text-ink-3 tnum">#{pad(entry.seq)}</span>
        <button type="button" onClick={onClose} aria-label={t('audit.detail.close')}
          className="ml-auto inline-flex size-7 items-center justify-center rounded-ctl text-ink-3 hover:bg-surface hover:text-ink">
          <X aria-hidden className="size-4" />
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        <h2 className="text-[16px] leading-tight font-semibold">{labels.action(entry.action)}</h2>
        <p className="mt-0.5 font-mono text-[12px] text-ink-3">{fmtAgo(entry.at)}</p>

        {entry.diff && entry.diff.length > 0 && (
          <section className="mt-3" aria-label={t('audit.detail.diff')}>
            <div className="flex flex-wrap items-baseline gap-2">
              <MechLabel>{t('audit.detail.diff')}</MechLabel>
              <span className="text-[11px] text-ink-3">{t('audit.detail.diffHint')}</span>
            </div>
            <div className="mt-2 grid grid-cols-2 gap-2">
              <div className="min-w-0 rounded-ctl border border-line bg-sunken/60 p-2">
                <div className="label-mech whitespace-nowrap">{t('audit.detail.before')}</div>
                <ul className="mt-1 space-y-1">
                  {entry.diff.map((d) => (
                    <li key={d.field}>
                      <div className="truncate font-mono text-[10px] text-ink-3">{d.field}</div>
                      <div className="flex gap-1 font-mono text-[11px] leading-4">
                        <span aria-hidden className="shrink-0 text-danger">−</span>
                        <span className="min-w-0 break-words text-ink-2">{d.before}</span>
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="min-w-0 rounded-ctl border border-line bg-ok-soft p-2">
                <div className="label-mech whitespace-nowrap">{t('audit.detail.after')}</div>
                <ul className="mt-1 space-y-1">
                  {entry.diff.map((d) => (
                    <li key={d.field}>
                      <div className="truncate font-mono text-[10px] text-ink-3">{d.field}</div>
                      <div className="flex gap-1 font-mono text-[11px] leading-4">
                        <span aria-hidden className="shrink-0 text-ok">+</span>
                        <span className="min-w-0 break-words text-ink-2">{d.after}</span>
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          </section>
        )}

        <dl className="mt-3">
          <Field label={t('audit.detail.record')} mono>{entry.id}</Field>
          <Field label={t('audit.detail.time')} mono>{fmtDateTime(entry.at)}</Field>
          <Field label={t('audit.detail.actor')}>
            {labels.actorName(entry)}
            <span className="text-ink-3"> · {labels.actorKind(entry.actor.kind)}</span>
          </Field>
          {entry.actor.kind === 'admin' && <Field label={t('audit.detail.role')}>{labels.role(entry.actor.role)}</Field>}
          {entry.actor.kind === 'agent' && <Field label={t('audit.detail.agent')} mono>{entry.actor.agentId}</Field>}
          {entry.actor.kind === 'agent' && <Field label={t('audit.detail.device')} mono>{entry.actor.deviceId}</Field>}
          <Field label={t('audit.detail.target')}>
            <span className={target.mono ? 'font-mono text-[12px]' : undefined}>{target.label}</span>
            {target.sub && <span className="text-ink-3"> · {target.sub}</span>}
          </Field>
          <Field label={t('audit.detail.site')}>{labels.siteName(entry.siteId)}</Field>
          <Field label={t('audit.detail.ip')} mono>{entry.ip}</Field>
          <Field label={t('audit.detail.endpoint')} mono>{entry.meta.endpoint}</Field>
          <Field label={t('audit.detail.duration')} mono>{t('audit.detail.durationValue', { ms: fmtNum(entry.meta.durationMs) })}</Field>
          <Field label={t('audit.detail.client')} mono>{entry.meta.client}</Field>
          <Field label={t('audit.detail.requestId')} mono>{entry.requestId}{copyButton(entry.requestId)}</Field>
          <Field label={t('audit.detail.idempotency')} mono>{entry.idemKey}{copyButton(entry.idemKey)}</Field>
          <Field label={t('audit.detail.hash')} mono>{entry.hash}{copyButton(entry.hash)}</Field>
          <Field label={t('audit.detail.prevHash')} mono>{entry.prevHash}</Field>
        </dl>

        <p className="mt-4 flex items-start gap-1.5 rounded-ctl bg-sunken px-2.5 py-2 text-[11px] leading-4 text-ink-3">
          <Lock aria-hidden className="mt-px size-3 shrink-0" />
          {t('audit.detail.retentionNote', { years: AUDIT_RETENTION_YEARS })}
        </p>
      </div>

      <div className="flex flex-wrap items-center gap-2 border-t border-line px-4 py-2">
        <Button size="sm" onClick={() => copy(entry.requestId)}><Copy aria-hidden className="size-3.5" />{t('audit.detail.copyRequest')}</Button>
        {target.deviceId && (
          <Link to="/devices/$deviceId" params={{ deviceId: target.deviceId }}
            className="inline-flex h-8 items-center gap-1 rounded-ctl border border-line-strong bg-surface px-3 text-[13px] font-semibold hover:bg-sunken">
            {t('audit.detail.openDevice', { id: target.deviceId })}<ChevronRight aria-hidden className="size-3.5 text-ink-3" />
          </Link>
        )}
        <Button size="sm" variant="ghost" onClick={onMock}><ShieldCheck aria-hidden className="size-3.5" />{t('audit.detail.verifyRecord')}</Button>
      </div>
    </>
  )
}
