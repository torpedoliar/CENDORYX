import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useVirtualizer } from '@tanstack/react-virtual'
import { AnimatePresence, motion } from 'motion/react'
import { ArrowRight, Clock, Download, History, Info, MapPin, Search, Smartphone, UserRound, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, BatteryGauge, Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { NOW, devices, groupById, groups, siteById, sites, type Device, type SiteId } from '../../mock/data'
import { fmtDateTime, fmtDay, fmtNum, fmtTime, locale } from '../../lib/format'
import { fetchCustodySessions, resolveApiBase, type ApiCustodySession } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { CUSTODY_READ_ROLES, PEOPLE_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { DevicesTabs } from '../../app/AppTabs'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { DAY, HOUR, dayStart, durationLabel, examples, opName, sessionsIn, whoHeld, type Answer, type Row } from './custodyData'
import { EmptyState } from '../../components/EmptyState'
import { EditionNotice, useReadLocked } from '../../components/EditionNotice'

const SHIFT_BG = { 1: 'bg-shift-1', 2: 'bg-shift-2', 3: 'bg-shift-3' } as const
const toLocalInput = (ts: number) => new Date(ts + 7 * HOUR).toISOString().slice(0, 16)
const fromLocalInput = (v: string) => Date.parse(v + ':00Z') - 7 * HOUR

/**
 * Custody is where the device lives, so the live panel renders session times in the site's
 * own IANA zone (the server sends it per row); without a zone it falls back to the viewer's
 * locale. A zone the runtime does not know degrades to the fallback instead of throwing.
 */
function fmtSiteTime(ts: number, timeZone?: string): string {
  if (!timeZone) return fmtDateTime(ts)
  try {
    return new Intl.DateTimeFormat(locale(), { dateStyle: 'medium', timeStyle: 'short', timeZone }).format(ts)
  } catch {
    return fmtDateTime(ts)
  }
}

/** Matches the server's ids.IsUUID: canonical RFC 4122 (8-4-4-4-12 hex). */
const UUID_RE = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/

export function CustodyPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const canReadCustody = mode === 'api' && admin != null && CUSTODY_READ_ROLES.has(admin.role)

  if (mode === 'api') {
    return (
      <div className="pb-8">
        <PageHeader title={t('custody.title')} subtitle={t('custody.subtitle')} />
        <div className="mb-4"><DevicesTabs /></div>
        <div className="space-y-4 px-6">
          {canReadCustody
            ? <LiveCustodyPanel />
            : <p className="text-[13px] text-ink-3">{t('errors.codes.forbidden')}</p>}
        </div>
      </div>
    )
  }

  return (
    <div className="pb-8">
      <PageHeader title={t('custody.title')} subtitle={t('custody.subtitle')} />
      <div className="mb-4"><DevicesTabs /></div>
      <div className="space-y-4 px-6">
        <LiveCustodyPanel />
        <p className="flex items-center gap-2 text-[12px] text-ink-3"><Info className="size-3.5" />{t('custody.sampleNote')}</p>
        <WhoHeld />
        <Explorer />
      </div>
    </div>
  )
}

/* ── 1. "Who held it?" ──────────────────────────────────────────────── */
function WhoHeld() {
  const { t } = useTranslation()
  const ex = useMemo(examples, [])
  const [q, setQ] = useState('')
  const [at, setAt] = useState(toLocalInput(NOW))
  const [answer, setAnswer] = useState<Answer | null>(null)
  const run = (query = q, when = at) => { if (query.trim()) setAnswer(whoHeld(query, fromLocalInput(when))) }
  const minInput = toLocalInput(NOW - 3 * DAY)
  return (
    <Card className="overflow-hidden">
      <div className="grid grid-cols-1 gap-0 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]">
        <div className="border-b border-line p-6 lg:border-r lg:border-b-0">
          <div className="flex items-center gap-2 text-safety-ink"><History className="size-4" /><MechLabel className="text-safety-ink">{t('custody.ask')}</MechLabel></div>
          <p className="mt-1.5 text-[14px] text-ink-2">{t('custody.askHint')}</p>
          <form className="mt-4 space-y-3" onSubmit={(e) => { e.preventDefault(); run() }}>
            <label className="flex h-11 items-center gap-2.5 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink">
              <Search className="size-4 text-ink-3" />
              <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t('custody.placeholder')} spellCheck={false} className="w-full bg-transparent text-[15px] outline-none placeholder:text-ink-3" />
              {q && <button type="button" aria-label={t('common.clear')} onClick={() => { setQ(''); setAnswer(null) }}><X className="size-4 text-ink-3" /></button>}
            </label>
            <div className="flex flex-wrap gap-2">
              <label className="flex h-11 min-w-[230px] flex-1 items-center gap-2.5 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink">
                <Clock className="size-4 text-ink-3" />
                <span className="label-mech">{t('custody.at')}</span>
                <input type="datetime-local" value={at} min={minInput} max={toLocalInput(NOW)} onChange={(e) => setAt(e.target.value)} className="w-full min-w-0 bg-transparent text-[14px] outline-none" />
              </label>
              <Button type="submit" variant="primary" size="lg" disabled={!q.trim()}>{t('custody.find')}<ArrowRight className="size-4" /></Button>
            </div>
          </form>
          <div className="mt-4 flex flex-wrap items-center gap-2 text-[12px] text-ink-3">
            <span>{t('custody.try')}:</span>
            {ex.map((e) => (
              <button key={e} onClick={() => { setQ(e); run(e) }} className="rounded-[4px] border border-line bg-sunken px-2 py-1 font-mono text-[12px] text-ink-2 hover:border-line-strong hover:text-ink">{e}</button>
            ))}
          </div>
          <p className="mt-3 flex items-center gap-1.5 text-[12px] text-ink-3"><Info className="size-3.5" />{t('custody.outOfRange')}</p>
        </div>
        <div className="blueprint relative min-h-[240px] bg-paper">
          <AnimatePresence mode="wait" initial={false}>
            <motion.div key={answer ? JSON.stringify([answer.kind, 'd' in answer ? answer.d.id : 'o' in answer ? answer.o.id : '', 'at' in answer ? answer.at : 0]) : 'empty'}
              initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }} className="h-full p-6">
              {!answer ? <EmptyAnswer /> : <AnswerCard a={answer} />}
            </motion.div>
          </AnimatePresence>
        </div>
      </div>
    </Card>
  )
}
function EmptyAnswer() {
  return (
    <div className="flex h-full items-center justify-center">
      <div className="flex items-center gap-4 text-ink-3">
        <span className="flex size-12 items-center justify-center rounded-full border-2 border-dashed border-line-strong"><Smartphone className="size-5" /></span>
        <ArrowRight className="size-4" />
        <span className="flex size-12 items-center justify-center rounded-full border-2 border-dashed border-line-strong"><UserRound className="size-5" /></span>
      </div>
    </div>
  )
}

function AnswerCard({ a }: { a: Answer }) {
  const { t } = useTranslation()
  if (a.kind === 'none') return <div className="flex h-full items-center justify-center text-[14px] text-ink-2">{t('custody.notFound', { q: a.q })}</div>
  if (a.kind === 'operator') {
    const { o, held, recent } = a
    return (
      <div className="rounded-card border border-line bg-surface p-5 shadow-[0_8px_24px_rgba(0,0,0,.06)]">
        <div className="flex items-center gap-3.5">
          <Avatar name={o.name} />
          <div>
            <div className="text-[18px] font-semibold">{o.name}</div>
            <div className="font-mono text-[13px] text-ink-2">{o.emp} · {o.dept} · {siteById[o.siteId].name}</div>
          </div>
        </div>
        <div className="mt-4 border-t border-line pt-4">
          <MechLabel>{t('custody.wasHolding')} · {fmtDateTime(a.at)}</MechLabel>
          {held ? (
            <Link to="/devices/$deviceId" params={{ deviceId: held.d.id }} className="mt-2 flex items-center gap-3 rounded-ctl border border-line bg-sunken px-3 py-2.5 hover:border-line-strong">
              <AssetTag id={held.d.id} /><span className="text-[14px] text-ink-2">{held.d.model}</span>
              <span className="ml-auto tnum text-[12px] text-ink-3">{fmtTime(held.s.start)}–{held.s.end ? fmtTime(held.s.end) : '…'}</span>
            </Link>
          ) : <p className="mt-2 text-[14px] text-ink-3">{t('custody.notHolding')}</p>}
        </div>
        {recent.length > 0 && (
          <div className="mt-4">
            <MechLabel>{t('custody.recent')}</MechLabel>
            <ul className="mt-1.5 divide-y divide-line">
              {recent.map((r, i) => (
                <li key={i} className="flex items-center gap-3 py-2 text-[13px]">
                  <span className={cx('h-2.5 w-2.5 rounded-[2px]', SHIFT_BG[r.s.shift])} />
                  <span className="font-mono text-ink-2">{r.d.id}</span>
                  <span className="ml-auto tnum text-[12px] text-ink-3">{fmtDay(r.s.start)} {fmtTime(r.s.start)}–{r.s.end ? fmtTime(r.s.end) : '…'}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    )
  }
  const { d, session, previous } = a
  const holder = session ? opName(session) : null
  const prevHolder = previous ? opName(previous) : null
  return (
    <div className="rounded-card border border-line bg-surface p-5 shadow-[0_8px_24px_rgba(0,0,0,.06)]">
      <div className="flex flex-wrap items-center gap-3">
        <AssetTag id={d.id} className="text-[14px]" />
        <span className="text-[14px] text-ink-2">{d.model}</span>
        <span className="ml-auto flex items-center gap-1.5 text-[12px] text-ink-3"><MapPin className="size-3.5" />{siteById[d.siteId].name} · {groupById[d.groupId].name}</span>
      </div>
      <div className="mt-4 border-t border-line pt-4">
        <MechLabel>{t('custody.heldBy')} · {fmtDateTime(a.at)}</MechLabel>
        {d.mode === 'dedicated' && session && holder ? (
          <HolderBlock name={holder.name} sub={holder.emp + ' · ' + t('custody.dedicated')} />
        ) : d.mode === 'shared_anonymous' ? (
          <p className="mt-2 flex items-center gap-2 text-[15px]">{session ? <><Led tone="online" />{t('custody.anonInUse')}</> : <><Led tone="offline" />{t('custody.anonIdle')}</>}</p>
        ) : session && holder ? (
          <>
            <HolderBlock name={holder.name} sub={holder.emp + ' · ' + holder.dept} />
            <div className="mt-4 grid grid-cols-3 gap-3">
              <Fact k={t('custody.loggedIn')} v={fmtTime(session.start)} sub={t('shell.shift', { n: session.shift })} />
              <Fact k={session.end ? t('custody.loggedOut') : t('custody.stillIn')} v={session.end ? fmtTime(session.end) : '—'} warn={session.notLoggedOut} sub={session.notLoggedOut ? t('custody.notLoggedOut') : undefined} />
              <Fact k={t('custody.duration')} v={durationLabel(session)} />
            </div>
          </>
        ) : (
          <div className="mt-2">
            <p className="text-[15px] text-ink-2">{t('custody.noOne')}</p>
            {previous && (
              <div className="mt-3 rounded-ctl border border-line bg-sunken px-3 py-2.5 text-[13px]">
                <span className="label-mech">{t('custody.lastBefore')}</span>
                <div className="mt-1">{prevHolder ? <><b className="font-semibold">{prevHolder.name}</b> <span className="tnum text-ink-3">{prevHolder.emp}</span></> : t('custody.anonymous')} · <span className="tnum">{t('custody.until', { time: fmtDay(previous.end!) + ' ' + fmtTime(previous.end!) })}</span></div>
              </div>
            )}
          </div>
        )}
      </div>
      <div className="mt-4 flex items-center gap-3 border-t border-line pt-3 text-[12px] text-ink-3">
        <Led tone={d.status} size={7} /><span>{t('status.' + d.status)}</span>
        <span className="flex items-center gap-1.5">{t('custody.battery')} <BatteryGauge level={d.battery} /></span>
        <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="ml-auto font-medium text-ink-2 hover:text-ink">{t('custody.openDevice')} →</Link>
      </div>
    </div>
  )
}
function Avatar({ name }: { name: string }) {
  return <span className="flex size-12 shrink-0 items-center justify-center rounded-full bg-graphite font-display text-[18px] font-semibold text-on-graphite">{name.split(' ').map((p) => p[0]).join('').slice(0, 2)}</span>
}
function HolderBlock({ name, sub }: { name: string; sub: string }) {
  return (
    <div className="mt-2 flex items-center gap-3.5">
      <Avatar name={name} />
      <div>
        <div className="text-[20px] leading-tight font-semibold">{name}</div>
        <div className="font-mono text-[13px] text-ink-2">{sub}</div>
      </div>
    </div>
  )
}
function Fact({ k, v, sub, warn }: { k: string; v: string; sub?: string; warn?: boolean }) {
  return (
    <div className={cx('rounded-ctl border px-3 py-2', warn ? 'border-danger/30 bg-danger-soft' : 'border-line bg-sunken')}>
      <div className="label-mech">{k}</div>
      <div className="mt-0.5 font-display text-[22px] leading-none font-semibold tnum">{v}</div>
      {sub && <div className={cx('mt-0.5 text-[11px]', warn ? 'text-danger' : 'text-ink-3')}>{sub}</div>}
    </div>
  )
}

/* ── 2. Timeline / table explorer ───────────────────────────────────── */
const LABEL_W = 236
function Explorer() {
  const { t } = useTranslation()
  const toast = useToast()
  const [view, setView] = useState<'timeline' | 'table'>('timeline')
  const today = dayStart(NOW)
  const days = [today, today - DAY, today - 2 * DAY]
  const [day, setDay] = useState(today)
  const [site, setSite] = useState<SiteId | 'all'>('ckr')
  const [group, setGroup] = useState<string | 'all'>('g-wh-ckr')
  const list = useMemo(() => devices.filter((d) => (site === 'all' || d.siteId === site) && (group === 'all' || d.groupId === group)), [site, group])
  const from = day, to = day + DAY
  const rows = useMemo(() => sessionsIn(list, from, to), [list, from, to])
  const byDevice = useMemo(() => { const m = new Map<string, Row[]>(); rows.forEach((r) => { const a = m.get(r.d.id) ?? []; a.push(r); m.set(r.d.id, a) }); return m }, [rows])
  const anon = group !== 'all' && groupById[group].mode === 'shared_anonymous'

  const stats = useMemo(() => {
    const ops = new Set(rows.map((r) => r.s.operatorId).filter(Boolean))
    const avg = rows.length ? rows.reduce((a, r) => a + (Math.min(r.s.end ?? NOW, to) - Math.max(r.s.start, from)), 0) / rows.length : 0
    return { sessions: rows.length, operators: ops.size, avg: Math.floor(avg / HOUR) + 'h ' + String(Math.round((avg % HOUR) / 60000)).padStart(2, '0') + 'm', notLoggedOut: rows.filter((r) => r.s.notLoggedOut).length, idle: list.filter((d) => !byDevice.has(d.id)).length }
  }, [rows, list, byDevice, from, to])

  const exportCsv = () => {
    const head = ['device', 'model', 'site', 'group', 'employee_id', 'operator', 'shift', 'start', 'end', 'not_logged_out']
    const lines = rows.map(({ d, s }) => { const o = opName(s); return [d.id, d.model, siteById[d.siteId].name, groupById[d.groupId].name, o?.emp ?? '', o?.name ?? '', s.shift, new Date(s.start).toISOString(), s.end ? new Date(s.end).toISOString() : '', s.notLoggedOut ? 'yes' : ''].map((v) => '"' + String(v).replace(/"/g, '""') + '"').join(',') })
    const blob = new Blob([head.join(',') + '\n' + lines.join('\n')], { type: 'text/csv' })
    const a = document.createElement('a'); a.href = URL.createObjectURL(blob); a.download = 'custody-' + new Date(day + 7 * HOUR).toISOString().slice(0, 10) + '.csv'; a.click()
    toast({ tone: 'ok', title: t('custody.exported', { n: rows.length }) })
  }

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
        <Segmented label="View" value={view} onChange={setView} options={[{ value: 'timeline', label: t('custody.timeline') }, { value: 'table', label: t('custody.table') }]} />
        <span className="mx-1 h-5 w-px bg-line-strong" />
        <Segmented label="Day" value={String(day)} onChange={(v) => setDay(Number(v))} options={days.map((d, i) => ({ value: String(d), label: i === 0 ? t('custody.today') : i === 1 ? t('custody.yesterday') : fmtDay(d) }))} />
        <FilterSelect label={t('devices.site')} value={site} onChange={(v) => { setSite(v); setGroup('all') }} allLabel={t('devices.all')} options={sites.map((s) => ({ value: s.id, label: s.name }))} />
        <FilterSelect label={t('devices.group')} value={group} onChange={setGroup} allLabel={t('devices.all')}
          options={groups.filter((g) => site === 'all' || g.siteId === site).map((g) => ({ value: g.id, label: <>{g.name}<span className="text-ink-3">· {t('mode.' + g.mode)}</span></>, count: g.size }))} />
        <Button className="ml-auto" onClick={exportCsv}><Download className="size-4" />{t('custody.exportCsv')}</Button>
      </div>

      <div className="grid grid-cols-2 divide-x divide-line border-b border-line sm:grid-cols-5">
        {([['sessions', fmtNum(stats.sessions)], ['operators', fmtNum(stats.operators)], ['avg', stats.avg], ['notLoggedOut', fmtNum(stats.notLoggedOut)], ['idle', fmtNum(stats.idle)]] as const).map(([k, v]) => (
          <div key={k} className="px-5 py-3">
            <div className="label-mech">{t('custody.stats.' + k)}</div>
            <div className={cx('mt-1 font-display text-[26px] leading-none font-semibold tnum', k === 'notLoggedOut' && stats.notLoggedOut > 0 && 'text-danger')}>{v}</div>
          </div>
        ))}
      </div>

      {anon && <div className="flex items-center gap-2 border-b border-line bg-info-soft px-5 py-2 text-[13px] text-info"><Info className="size-4" />{t('custody.anonBanner')}</div>}

      {view === 'timeline' ? <Timeline list={list} byDevice={byDevice} from={from} to={to} /> : <SessionTable rows={rows} />}
    </Card>
  )
}

function Timeline({ list, byDevice, from, to }: { list: Device[]; byDevice: Map<string, Row[]>; from: number; to: number }) {
  const { t } = useTranslation()
  const ref = useRef<HTMLDivElement>(null)
  const span = to - from
  const pct = (ts: number) => Math.max(0, Math.min(100, ((ts - from) / span) * 100))
  const virt = useVirtualizer({ count: list.length, getScrollElement: () => ref.current, estimateSize: () => 34, overscan: 10 })
  const nowIn = NOW >= from && NOW < to
  const shiftBands: [number, number, 1 | 2 | 3][] = [[0, 7, 3], [7, 15, 1], [15, 23, 2], [23, 24, 3]]
  return (
    <div>
      {/* axis */}
      <div className="sticky top-0 z-10 flex border-b border-line bg-sunken">
        <div style={{ width: LABEL_W }} className="shrink-0 border-r border-line px-5 py-2"><span className="label-mech">{t('custody.rows', { n: fmtNum(list.length) })}</span></div>
        <div className="relative h-12 flex-1">
          {shiftBands.map(([a, b, n], i) => (
            <div key={i} className="absolute top-0 h-5 border-l border-line-strong" style={{ left: (a / 24) * 100 + '%', width: ((b - a) / 24) * 100 + '%' }}>
              {b - a > 2 && <span className="flex h-full items-center gap-1.5 pl-2 text-[11px] font-semibold tracking-[0.06em] text-ink-2 uppercase"><span className={cx('size-2 rounded-[2px]', SHIFT_BG[n])} />{t('shell.shift', { n })}</span>}
            </div>
          ))}
          {Array.from({ length: 13 }, (_, i) => i * 2).map((h) => (
            <span key={h} className="absolute bottom-1.5 -translate-x-1/2 font-mono text-[10px] text-ink-3" style={{ left: (h / 24) * 100 + '%' }}>{h === 24 ? '' : String(h).padStart(2, '0')}</span>
          ))}
        </div>
      </div>
      <div ref={ref} className="relative max-h-[520px] overflow-y-auto">
        <div style={{ height: virt.getTotalSize(), position: 'relative' }}>
          {/* grid + now line, drawn once across the full height */}
          <div className="pointer-events-none absolute inset-y-0 right-0" style={{ left: LABEL_W }}>
            {[7, 15, 23].map((h) => <div key={h} className="absolute inset-y-0 border-l border-dashed border-line-strong" style={{ left: (h / 24) * 100 + '%' }} />)}
            {nowIn && <div className="absolute inset-y-0 w-[2px] bg-danger" style={{ left: pct(NOW) + '%' }} />}
          </div>
          {virt.getVirtualItems().map((vi) => {
            const d = list[vi.index]
            const rs = byDevice.get(d.id) ?? []
            return (
              <div key={d.id} className="absolute inset-x-0 flex border-b border-line hover:bg-sunken/50" style={{ height: 34, transform: `translateY(${vi.start}px)` }}>
                <Link to="/devices/$deviceId" params={{ deviceId: d.id }} style={{ width: LABEL_W }} className="flex shrink-0 items-center gap-2 border-r border-line px-5 font-mono text-[12px] text-ink-2 hover:text-ink">
                  <Led tone={d.status} size={6} />{d.id}
                </Link>
                <div className="relative flex-1">
                  {rs.map(({ s }, i) => {
                    const o = opName(s)
                    const left = pct(s.start), right = pct(s.end ?? NOW)
                    return (
                      <div key={i}
                        title={(o ? o.name + ' · ' + o.emp : t('custody.anonymous')) + '\n' + fmtTime(s.start) + ' – ' + (s.end ? fmtTime(s.end) : t('custody.inUse')) + ' · ' + durationLabel(s)}
                        className={cx('absolute top-[7px] bottom-[7px] flex items-center overflow-hidden rounded-[3px] px-1.5 text-[11px] font-medium whitespace-nowrap', SHIFT_BG[s.shift], s.shift === 2 ? 'text-on-safety' : 'text-white', !s.end && 'ring-2 ring-safety ring-offset-1 ring-offset-surface', s.notLoggedOut && 'outline-2 outline-offset-1 outline-danger outline-dashed')}
                        style={{ left: left + '%', width: Math.max(0.3, right - left) + '%' }}>
                        {o ? o.name.split(' ')[0] + ' ' + o.emp.slice(4) : ''}
                      </div>
                    )
                  })}
                </div>
              </div>
            )
          })}
        </div>
      </div>
      <div className="flex items-center gap-5 border-t border-line px-5 py-2.5 text-[12px] text-ink-3">
        {([1, 2, 3] as const).map((n) => <span key={n} className="flex items-center gap-1.5"><span className={cx('h-2.5 w-4 rounded-[2px]', SHIFT_BG[n])} />{t('shell.shift', { n })}</span>)}
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-4 rounded-[2px] bg-shift-1 ring-2 ring-safety ring-offset-1 ring-offset-surface" />{t('custody.legend.inUse')}</span>
        <span className="flex items-center gap-1.5"><span className="h-2.5 w-4 rounded-[2px] bg-shift-1 outline-2 outline-offset-1 outline-danger outline-dashed" />{t('custody.legend.notLoggedOut')}</span>
        <span className="flex items-center gap-1.5"><span className="h-3 w-[2px] bg-danger" />{t('custody.legend.now')}</span>
      </div>
    </div>
  )
}

function SessionTable({ rows }: { rows: Row[] }) {
  const { t } = useTranslation()
  const ref = useRef<HTMLDivElement>(null)
  const sorted = useMemo(() => [...rows].sort((a, b) => b.s.start - a.s.start), [rows])
  const virt = useVirtualizer({ count: sorted.length, getScrollElement: () => ref.current, estimateSize: () => 40, overscan: 12 })
  const COLS = 'grid-cols-[minmax(200px,1.2fr)_minmax(220px,1.4fr)_100px_150px_150px_100px_minmax(140px,1fr)]'
  if (!rows.length) return <div className="px-5 py-16 text-center text-[14px] text-ink-3">{t('custody.emptyDay')}</div>
  return (
    <div ref={ref} className="max-h-[560px] overflow-auto">
      <div className="min-w-[1060px]">
        <div className={cx('sticky top-0 z-10 grid h-9 items-center border-b border-line bg-sunken px-5', COLS)}>
          {(['device', 'operator', 'shift', 'start', 'end', 'duration', 'flags'] as const).map((k) => <span key={k} className="label-mech">{t('custody.col.' + k)}</span>)}
        </div>
        <div style={{ height: virt.getTotalSize(), position: 'relative' }}>
          {virt.getVirtualItems().map((vi) => {
            const { d, s } = sorted[vi.index]
            const o = opName(s)
            return (
              <div key={vi.key} className={cx('absolute inset-x-0 grid items-center border-b border-line px-5 text-[13px]', COLS)} style={{ height: 40, transform: `translateY(${vi.start}px)` }}>
                <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="font-mono text-[12px] text-ink-2 hover:text-ink">{d.id}</Link>
                <span className="truncate">{o ? <>{o.name} <span className="font-mono text-[12px] text-ink-3">{o.emp}</span></> : <span className="text-ink-3">{t('custody.anonymous')}</span>}</span>
                <span className="flex items-center gap-1.5"><span className={cx('size-2.5 rounded-[2px]', SHIFT_BG[s.shift])} />{s.shift}</span>
                <span className="tnum text-[12px]">{fmtDay(s.start)} {fmtTime(s.start)}</span>
                <span className="tnum text-[12px]">{s.end ? fmtDay(s.end) + ' ' + fmtTime(s.end) : <Badge tone="ok">{t('custody.inUse')}</Badge>}</span>
                <span className="font-mono text-[12px] text-ink-2">{durationLabel(s)}</span>
                <span>{s.notLoggedOut && <Badge tone="danger">{t('device.notLoggedOut')}</Badge>}</span>
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}

/* ── 0. Live custody: real shift sessions from /v1/custody/sessions ──── */

function LiveCustodyPanel() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  // Operator identity is PII (ADR 0046): the live panel is hidden outside an authenticated
  // API session whose role holds custody.read, and in demo mode there is no session to
  // prove anything — the sample tools below stay clearly labelled as sample data.
  const canReadCustody = mode === 'api' && admin != null && CUSTODY_READ_ROLES.has(admin.role)
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'
  const [deviceId, setDeviceId] = useState('')
  const [employeeId, setEmployeeId] = useState('')
  const [activeOnly, setActiveOnly] = useState(false)
  const [sessions, setSessions] = useState<ApiCustodySession[]>([])
  const [nextToken, setNextToken] = useState('')
  const [loading, setLoading] = useState(false)
  // failure === 'fetch' shows the generic load error plus a technical detail; 'uuid' is a
  // client-side validation message (translated at render, so t is not a dependency of run).
  const [failure, setFailure] = useState<'none' | 'fetch' | 'uuid'>('none')
  const [detail, setDetail] = useState('')
  const [applied, setApplied] = useState({ deviceId: '', employeeId: '', activeOnly: false })
  const abortRef = useRef<AbortController | null>(null)
  const seqRef = useRef(0)
  // Live duration: re-render every 30 s so a held session's "in use" minutes tick while
  // the page is open instead of freezing at the time it was rendered.
  const [, setTick] = useState(0)
  useEffect(() => {
    const i = setInterval(() => setTick((n) => n + 1), 30_000)
    return () => clearInterval(i)
  }, [])

  /** One request wins at a time: a newer call aborts the previous one and outranks it. */
  const run = useCallback(async (token: string, reset: boolean) => {
    if (!base) return
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const seq = ++seqRef.current
    if (reset) { setSessions([]); setNextToken('') }
    setLoading(true)
    setFailure('none')
    setDetail('')
    try {
      const page = await fetchCustodySessions(base, {
        pageSize: 25,
        pageToken: token || undefined,
        deviceId: applied.deviceId || undefined,
        employeeId: applied.employeeId || undefined,
        activeOnly: applied.activeOnly,
        credentials,
        signal: controller.signal,
      })
      if (controller.signal.aborted || seq !== seqRef.current) return
      setSessions((prev) => (token ? [...prev, ...page.sessions] : page.sessions))
      setNextToken(page.next_page_token)
    } catch (e) {
      if (controller.signal.aborted || seq !== seqRef.current) return
      setFailure('fetch')
      setDetail(formatUserError(e, t))
    } finally {
      if (seq === seqRef.current) setLoading(false)
    }
  }, [base, credentials, applied])

  // Mount and every applied-filter change run a fresh full fetch (dropping stale rows from
  // the previous filter). The cleanup aborts whatever is still in flight. A hidden panel
  // (demo, or a role without custody.read) must not fetch operator PII at all.
  const locked = useReadLocked('shift_mode')
  useEffect(() => {
    if (!base || !canReadCustody || locked) return
    void run('', true)
    return () => abortRef.current?.abort()
  }, [run, base, canReadCustody, locked])
  if (!base || !canReadCustody) return null
  if (locked) return <EditionNotice feature="shift_mode" />
  return (
    <Card className="overflow-hidden">
      <div className="p-5">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="title-card">{t('custody.liveTitle')}</h2>
          <Button size="sm" className="ml-auto" onClick={() => void run('', false)}>{t('live.reload')}</Button>
        </div>
        <p className="mt-1.5 text-[13px] text-ink-2">{t('custody.liveHint')}</p>
        <form
          className="mt-4 flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            const dev = deviceId.trim()
            const emp = employeeId.trim()
            if (dev && !UUID_RE.test(dev)) { setFailure('uuid'); setDetail(''); return }
            setApplied({ deviceId: dev, employeeId: emp, activeOnly })
          }}
        >
          <label className="flex min-w-[220px] flex-1 flex-col gap-1 text-[12px] text-ink-3">
            {t('custody.deviceId')}
            <input value={deviceId} onChange={(e) => setDeviceId(e.target.value)} placeholder="00000000-0000-0000-0000-000000000000" spellCheck={false} className="h-10 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
          </label>
          <label className="flex min-w-[160px] flex-col gap-1 text-[12px] text-ink-3">
            {t('custody.employeeId')}
            <input value={employeeId} onChange={(e) => setEmployeeId(e.target.value)} placeholder="EMP-001" spellCheck={false} className="h-10 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
          </label>
          <label className="flex h-9 items-center gap-2 text-[12px] text-ink-2">
            <input type="checkbox" checked={activeOnly} onChange={(e) => setActiveOnly(e.target.checked)} />
            {t('custody.activeOnly')}
          </label>
          <Button type="submit" variant="primary" size="sm">{t('custody.find')}</Button>
        </form>
      </div>
      {loading && sessions.length === 0 && <p className="px-5 pb-5 text-[13px] text-ink-3">{t('custody.liveLoading')}</p>}
      {failure === 'uuid' && <p role="alert" className="px-5 pb-3 text-[13px] text-danger">{t('custody.deviceIdInvalid')}</p>}
      {failure === 'fetch' && (
        <div role="alert" className="px-5 pb-3 text-[13px] text-danger">
          <p>{t('custody.liveError')}</p>
          {detail && <p>{detail}</p>}
        </div>
      )}
      {!loading && failure === 'none' && sessions.length === 0 && (applied.deviceId || applied.employeeId || applied.activeOnly
        ? <p className="px-5 pb-5 text-[13px] text-ink-3">{t('custody.liveEmpty')}</p>
        : <EmptyState kind="custody" to="/operators" allowed={admin != null && PEOPLE_MANAGE_ROLES.has(admin.role)} />)}
      {sessions.length > 0 && (
        <div className="overflow-x-auto border-t border-line">
          <table className="w-full min-w-[760px] text-left text-[13px]">
            <thead>
              <tr className="border-b border-line text-[12px] text-ink-3">
                <th className="px-5 py-2 font-medium">{t('custody.col.device')}</th>
                <th className="px-5 py-2 font-medium">{t('custody.col.operator')}</th>
                <th className="px-5 py-2 font-medium">{t('custody.col.start')}</th>
                <th className="px-5 py-2 font-medium">{t('custody.col.end')}</th>
                <th className="px-5 py-2 font-medium">{t('custody.col.duration')}</th>
                <th className="px-5 py-2 font-medium">{t('custody.col.flags')}</th>
              </tr>
            </thead>
            <tbody>
              {sessions.map((s) => {
                const start = Date.parse(s.started_at)
                const end = s.ended_at ? Date.parse(s.ended_at) : null
                const mins = Math.max(0, Math.round(((end ?? Date.now()) - start) / 60000))
                const durLabel = t('custody.durationValue', { h: Math.floor(mins / 60), m: String(mins % 60).padStart(2, '0') })
                return (
                  <tr key={s.id} className="border-b border-line last:border-0">
                    <td className="px-5 py-2.5">
                      <Link to="/devices/$deviceId" params={{ deviceId: s.device_id }} className="font-mono text-[12px] text-ink-2 hover:text-ink">{s.device_name}</Link>
                    </td>
                    <td className="px-5 py-2.5">{s.operator_name} <span className="font-mono text-[12px] text-ink-3">{s.employee_id}</span></td>
                    <td className="px-5 py-2.5 font-mono text-[12px]">{fmtSiteTime(start, s.site_time_zone)}</td>
                    <td className="px-5 py-2.5 font-mono text-[12px]">{end ? fmtSiteTime(end, s.site_time_zone) : <Badge tone="ok">{t('custody.inUse')}</Badge>}</td>
                    <td className="px-5 py-2.5 font-mono text-[12px] text-ink-2">{durLabel}</td>
                    <td className="px-5 py-2.5">
                      {s.close_reason && <span className="text-[12px] text-ink-3">{t('custody.closeReason.' + s.close_reason, { defaultValue: s.close_reason })}</span>}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {sessions.length > 0 && nextToken && (
        <div className="flex items-center gap-3 px-5 py-3">
          <Button size="sm" onClick={() => void run(nextToken, false)} disabled={loading}>{t('custody.loadMore')}</Button>
          {loading && <span className="text-[12px] text-ink-3">{t('custody.loadingMore')}</span>}
        </div>
      )}
    </Card>
  )
}

