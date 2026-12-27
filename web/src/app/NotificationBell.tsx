import { useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { useNavigate, useRouterState, type NavigateOptions } from '@tanstack/react-router'
import { AnimatePresence, motion } from 'motion/react'
import {
  ArrowLeft, ArrowRight, BatteryLow, Bell, BellRing, CalendarClock, CheckCheck, ClipboardCheck, CloudOff, DatabaseBackup,
  HardDrive, KeyRound, MapPinOff, PackageX, Search, ShieldAlert, Smartphone, UserX, Users, WifiOff, X, type LucideIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, cx } from '../components/ui'
import { shortId, type ApiNotificationGroup } from '../lib/api'
import { fmtAgo, fmtDate, fmtDateTime, fmtNum, fmtTime } from '../lib/format'
import { dur, snap } from '../lib/motion'
import {
  TABS, categoryOf, destinationFor, groupByDay, inFilter, kindOf, tally, type Destination, type Filter, type Kind,
} from '../lib/notifications'
import { spotlight } from '../lib/spot'
import { useSession } from './AuthSession'
import { useNotifications } from './useNotifications'

const ICONS: Record<Kind, LucideIcon> = {
  wipeFailed: ShieldAlert, geofence: MapPinOff, offline: WifiOff, battery: BatteryLow, storage: HardDrive,
  operatorUnknown: UserX, notShared: Users,
  licenseUnreachable: CloudOff, licenseConflict: KeyRound, licenseForfeited: KeyRound,
  packageExpiring: CalendarClock, packageExpired: CalendarClock, packageVoided: PackageX,
  backupFailed: DatabaseBackup, updateFailed: PackageX, remoteTask: ClipboardCheck,
  enrollment: Smartphone, unknown: BellRing,
}

const severityTile = {
  critical: 'border-danger/30 bg-danger-soft text-danger',
  warning: 'border-safety/50 bg-safety-soft text-safety-ink',
  info: 'border-info/30 bg-info-soft text-info',
}
const categoryChip = {
  device: 'border-info/30 bg-info-soft text-info',
  people: 'border-info/30 bg-info-soft text-info',
  license: 'border-safety/50 bg-safety-soft text-safety-ink',
  server: 'border-line-strong bg-surface text-ink',
  other: 'border-line bg-sunken text-ink-2',
}
const chip = 'inline-flex h-[22px] items-center gap-1 rounded-[6px] border px-2 text-[11.5px] font-semibold whitespace-nowrap'
const iconButton = 'flex size-9 shrink-0 items-center justify-center rounded-[10px] border transition-colors duration-[120ms] disabled:cursor-not-allowed disabled:opacity-40'

export function NotificationBell() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const navigate = useNavigate()
  const path = useRouterState({ select: (s) => s.location.pathname })
  const viewer = mode === 'api' ? { role: admin?.role ?? '', instanceAdmin: admin?.instance_admin === true } : null

  const [open, setOpen] = useState(false)
  const [view, setView] = useState<'active' | 'resolved'>('active')
  const [filter, setFilter] = useState<Filter>('all')
  const [searching, setSearching] = useState(false)
  const [query, setQuery] = useState('')
  const { sample, active, failed, resolved, resolvedFailed, reload, loadResolved, markRead, markAllRead } = useNotifications(open && view === 'resolved')

  const rootRef = useRef<HTMLDivElement>(null)
  const bellRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const close = () => { setOpen(false); setView('active'); setSearching(false); setQuery(''); setFilter('all') }
  const closeToBell = () => { close(); bellRef.current?.focus() }

  useEffect(() => close(), [path])
  useEffect(() => {
    if (!open) return
    panelRef.current?.focus()
    const onDown = (e: MouseEvent) => { if (!rootRef.current?.contains(e.target as Node)) close() }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') { e.preventDefault(); closeToBell() } }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('mousedown', onDown); document.removeEventListener('keydown', onKey) }
  }, [open])

  // Only urgent groups that arrive while the page is open are read out.
  const known = useRef<Set<string> | null>(null)
  const [announce, setAnnounce] = useState('')
  useEffect(() => {
    if (!active) return
    const urgent = active.groups.filter((g) => g.unread && g.severity === 'critical')
    if (known.current) setAnnounce(urgent.filter((g) => !known.current!.has(g.key)).map(title).join('. '))
    known.current = new Set(urgent.map((g) => g.key))
  }, [active])

  const data = view === 'resolved' ? resolved : active
  const loadFailed = view === 'resolved' ? resolvedFailed : failed
  const unread = active?.unread ?? 0
  const unknown = failed && !active
  const groups = data?.groups ?? []
  const counts = tally(groups)
  // Nothing that is finished still needs action.
  const tabs = view === 'resolved' ? TABS.filter((tab) => tab !== 'action') : TABS

  function title(g: ApiNotificationGroup) {
    return t(`notifications.title.${kindOf(g.type)}.${g.count > 1 ? 'many' : 'one'}`, { n: fmtNum(g.count) })
  }
  function detail(g: ApiNotificationGroup) {
    if (g.subject?.retired) return t('notifications.retired')
    // A phone without a serial number is named by its id on the server: show the short form.
    const phone = g.subject?.name && g.subject.name === g.subject.device_id ? shortId(g.subject.name) : g.subject?.name
    const where = [g.count === 1 ? phone : null, g.site?.name].filter(Boolean).join(' · ')
    if (g.expires_at) return [where, t('notifications.answerBy', { time: fmtDateTime(Date.parse(g.expires_at)) })].filter(Boolean).join(' · ')
    return where || t(`notifications.detail.${kindOf(g.type)}`)
  }

  const q = query.trim().toLocaleLowerCase()
  const shown = useMemo(
    () => groups.filter((g) => inFilter(g, filter)
      && (!q || [title(g), detail(g), t('notifications.category.' + categoryOf(g.type))].some((s) => s.toLocaleLowerCase().includes(q)))),
    [groups, filter, q, t],
  )
  const sections = groupByDay(shown, Date.now())

  const go = async (g: ApiNotificationGroup, dest: Destination) => {
    markRead(g)
    close()
    await navigate(dest.link as NavigateOptions)
    spotlight(dest.spot)
  }

  const tabKeys = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    const at = tabs.indexOf(filter as (typeof TABS)[number])
    const next = e.key === 'ArrowRight' ? at + 1 : e.key === 'ArrowLeft' ? at - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? tabs.length - 1 : null
    if (next === null) return
    e.preventDefault()
    const tab = tabs[(next + tabs.length) % tabs.length]
    setFilter(tab)
    e.currentTarget.querySelector<HTMLElement>(`[data-tab="${tab}"]`)?.focus()
  }

  const bellLabel = unknown ? t('notifications.bellUnknown') : unread > 0 ? t('notifications.bellUnread', { n: fmtNum(unread) }) : t('notifications.title_')

  return (
    <div
      ref={rootRef}
      className="relative"
      // Tabbing out of the panel closes it; a click inside keeps focus within.
      onBlur={(e) => { if (open && e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) close() }}
    >
      <button
        ref={bellRef}
        type="button"
        aria-label={bellLabel}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => (open ? close() : setOpen(true))}
        className={cx('relative flex size-11 items-center justify-center rounded-[10px] border text-ink-2 transition-colors duration-[120ms] hover:text-ink sm:size-9',
          open ? 'border-safety/50 bg-safety-soft text-safety-ink' : 'border-line-strong bg-surface hover:bg-sunken')}
      >
        <Bell className="size-[18px]" aria-hidden />
        {(unread > 0 || unknown) && (
          <span
            aria-hidden
            data-testid="bell-badge"
            className={cx('absolute -top-1.5 -right-1.5 flex h-[18px] min-w-[18px] items-center justify-center rounded-full border-2 border-paper px-1 text-[10px] leading-none font-bold tnum',
              unknown ? 'bg-sunken text-ink' : 'bg-danger text-on-danger')}
          >
            {unknown ? '?' : unread > 99 ? '99+' : unread}
          </span>
        )}
      </button>
      <span className="sr-only" aria-live="polite">{announce}</span>

      <AnimatePresence>
        {open && (
          <motion.div
            ref={panelRef}
            role="dialog"
            aria-label={t('notifications.title_')}
            tabIndex={-1}
            initial={{ opacity: 0, y: -8, scale: 0.97 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0, y: -8, scale: 0.97 }}
            transition={{ duration: dur.base, ease: snap }}
            className="fixed inset-x-3 top-[62px] z-40 flex max-h-[min(680px,calc(100dvh-74px))] origin-top-right flex-col overflow-hidden rounded-[18px] border border-line bg-surface text-left shadow-[0_16px_40px_rgba(0,0,0,.16)] outline-none sm:absolute sm:inset-x-auto sm:top-full sm:right-0 sm:mt-2 sm:w-[440px]"
          >
            <div className="flex shrink-0 items-center gap-3 border-b border-line px-4 py-3.5">
              <span className="flex size-10 shrink-0 items-center justify-center rounded-[12px] border border-safety/50 bg-safety-soft text-safety-ink">
                <Bell className="size-[19px]" aria-hidden />
              </span>
              <div className="min-w-0 flex-1">
                <h2 className="text-[16px] leading-tight font-bold">{t('notifications.title_')}</h2>
                <p className="truncate text-[12.5px] text-ink-3 tnum" data-testid="notif-subtitle">
                  {view === 'resolved' ? t('notifications.resolvedSubtitle')
                    : unknown ? t('notifications.unchecked')
                    : !active ? t('notifications.loading')
                    : t('notifications.unread', { n: fmtNum(unread) })}
                  {sample && ' · ' + t('notifications.sample')}
                </p>
              </div>
              <button
                type="button"
                aria-label={t('notifications.search')}
                title={t('notifications.search')}
                aria-pressed={searching}
                onClick={() => { setSearching(!searching); setQuery('') }}
                className={cx(iconButton, searching ? 'border-safety/50 bg-safety-soft text-safety-ink' : 'border-line bg-surface text-ink-2 hover:bg-sunken')}
              >
                <Search className="size-4" aria-hidden />
              </button>
              <button
                type="button"
                aria-label={t('notifications.markAll')}
                title={t('notifications.markAll')}
                disabled={view !== 'active' || unread === 0 || !active}
                onClick={() => { markAllRead(); panelRef.current?.focus() }}
                className={cx(iconButton, 'border-line bg-surface text-ink-2 enabled:hover:bg-sunken')}
              >
                <CheckCheck className="size-4" aria-hidden />
              </button>
            </div>

            {searching && (
              <label className="mx-4 mt-3 flex h-9 shrink-0 items-center gap-2 rounded-[10px] border border-line bg-sunken/50 px-3 focus-within:border-ink">
                <Search className="size-4 shrink-0 text-ink-3" aria-hidden />
                <span className="sr-only">{t('notifications.search')}</span>
                <input autoFocus value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('notifications.searchHint')}
                  className="w-full min-w-0 bg-transparent text-[13px] outline-none placeholder:text-ink-3" />
                {query && <button type="button" aria-label={t('alerts.clearSearch')} onClick={() => setQuery('')}><X className="size-3.5 text-ink-3" /></button>}
              </label>
            )}

            {view === 'active' && (
              <div className="grid shrink-0 grid-cols-3 gap-2 px-4 pt-3">
                {([
                  ['action', 'action', 'text-safety-ink'],
                  ['device', 'device', 'text-info'],
                  ['ops', 'ops', 'text-ink'],
                ] as const).map(([key, label, tone]) => (
                  <button
                    key={key}
                    type="button"
                    data-testid={'notif-box-' + key}
                    aria-pressed={filter === key}
                    onClick={() => setFilter(filter === key ? 'all' : key)}
                    className={cx('flex min-h-[46px] items-center gap-2 rounded-[12px] border px-2.5 py-1.5 text-left transition-colors duration-[120ms]',
                      filter === key ? 'border-safety/60 bg-safety-soft' : 'border-line bg-sunken/40 hover:bg-sunken')}
                  >
                    <span className={cx('text-[20px] leading-none font-bold tnum', tone)}>{active ? fmtNum(counts[key]) : unknown ? '—' : '…'}</span>
                    <span className="text-[11.5px] leading-tight font-medium text-ink-2">{t('notifications.box.' + label)}</span>
                  </button>
                ))}
              </div>
            )}

            <div
              role="tablist"
              aria-label={t('notifications.tabsLabel')}
              onKeyDown={tabKeys}
              className="mx-4 mt-3 flex shrink-0 gap-1 overflow-x-auto rounded-[12px] bg-sunken p-1 [scrollbar-width:none]"
            >
              {tabs.map((tab) => {
                const on = filter === tab
                return (
                  <button
                    key={tab}
                    type="button"
                    role="tab"
                    data-tab={tab}
                    aria-selected={on}
                    tabIndex={on || (filter === 'ops' && tab === 'all') ? 0 : -1}
                    onClick={() => setFilter(tab)}
                    onFocus={(e) => e.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest' })}
                    className={cx('flex h-9 shrink-0 grow items-center justify-center gap-1.5 rounded-[9px] px-3 text-[13px] sm:px-2 whitespace-nowrap focus-visible:-outline-offset-2',
                      on ? 'bg-surface font-bold text-ink shadow-[0_1px_3px_rgba(0,0,0,.1)]' : 'font-semibold text-ink-3 hover:text-ink')}
                  >
                    {t('notifications.tab.' + tab)}
                    {data && <span className={cx('text-[12px] tnum', on ? 'text-safety-ink' : 'text-ink-3')}>{fmtNum(counts[tab])}</span>}
                  </button>
                )
              })}
            </div>

            <div className="min-h-[180px] flex-1 overflow-y-auto overscroll-contain px-3 pt-1 pb-3" role="tabpanel" aria-busy={!data && !loadFailed}>
              {loadFailed && data && (
                <p role="status" className="mt-2 rounded-[10px] border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink">
                  {t('notifications.stale', { time: fmtTime(Date.parse(data.generated_at)) })}
                </p>
              )}
              {!data && !loadFailed && (
                <div className="space-y-2 pt-3" data-testid="notif-loading">
                  <span className="sr-only">{t('notifications.loading')}</span>
                  {[0, 1, 2].map((i) => <div key={i} className="h-[86px] animate-pulse rounded-[14px] bg-sunken" />)}
                </div>
              )}
              {!data && loadFailed && (
                <div className="flex flex-col items-center px-6 py-10 text-center" role="alert">
                  <CloudOff className="size-7 text-ink-3" aria-hidden />
                  <p className="mt-2 text-[14px] font-semibold">{t('notifications.unchecked')}</p>
                  <p className="mt-0.5 text-[12.5px] text-ink-3">{t('notifications.uncheckedHint')}</p>
                  <Button size="sm" className="mt-3" onClick={() => (view === 'resolved' ? loadResolved() : reload())}>{t('notifications.retry')}</Button>
                </div>
              )}
              {data && shown.length === 0 && (
                <div className="flex flex-col items-center px-6 py-10 text-center text-ink-3">
                  <Bell className="size-7" aria-hidden />
                  <p className="mt-2 text-[13px] font-medium">
                    {t(q ? 'notifications.noMatch' : filter !== 'all' ? 'notifications.emptyTab' : view === 'resolved' ? 'notifications.emptyResolved' : 'notifications.empty')}
                  </p>
                </div>
              )}
              {sections.map((section) => (
                <section key={section.day} className="pt-3">
                  <h3 className="flex items-center gap-2 px-1 pb-2 text-[11px] font-bold tracking-[0.08em] text-ink-3 uppercase">
                    {section.rel === 'date' ? fmtDate(section.at) : t('notifications.day.' + section.rel)}
                    <span className="h-px flex-1 bg-line" aria-hidden />
                  </h3>
                  <ul className="space-y-2">
                    {section.items.map((g) => {
                      const Icon = ICONS[kindOf(g.type)]
                      const category = categoryOf(g.type)
                      const dest = destinationFor(g, viewer)
                      const gone = g.subject?.retired === true
                      const fresh = view === 'active' && g.unread
                      const Card = gone ? 'div' : 'button'
                      return (
                        <li key={g.key}>
                          <Card
                            {...(gone ? {} : {
                              type: 'button' as const,
                              // Without a destination the card can still be marked read.
                              onClick: () => (dest ? void go(g, dest) : markRead(g)),
                              'aria-disabled': (!dest && !fresh) || undefined,
                            })}
                            data-testid="notif-card"
                            data-type={g.type}
                            data-unread={fresh}
                            className={cx('flex w-full items-start gap-3 rounded-[14px] border py-3 pr-3 pl-3.5 text-left transition-colors duration-[120ms] focus-visible:-outline-offset-2',
                              fresh ? 'border-safety/60 bg-safety-soft/35' : 'border-line bg-surface',
                              !gone && (dest || fresh) ? (fresh ? 'hover:bg-safety-soft/70' : 'hover:bg-sunken/60') : 'cursor-default')}
                          >
                            <span className="relative mt-0.5 shrink-0">
                              {fresh && <span className="absolute top-1/2 -left-[9px] size-2 -translate-y-1/2 rounded-full bg-info"><span className="sr-only">{t('notifications.unreadDot')}</span></span>}
                              <span className={cx('flex size-9 items-center justify-center rounded-[11px] border', severityTile[g.severity] ?? severityTile.info)}>
                                <Icon className="size-[18px]" aria-hidden />
                              </span>
                            </span>
                            <span className="block min-w-0 flex-1">
                              <span className="flex items-start gap-2">
                                <span className={cx('min-w-0 flex-1 text-[14px] leading-snug break-words', fresh ? 'font-bold text-ink' : 'font-semibold text-ink-2')}>{title(g)}</span>
                                <time dateTime={g.latest_at} className="shrink-0 pt-px text-[12px] text-ink-3 tnum">
                                  {section.rel === 'today' ? fmtTime(Date.parse(g.latest_at)) : fmtAgo(Date.parse(g.latest_at))}
                                </time>
                              </span>
                              <span className="mt-0.5 line-clamp-2 text-[13px] leading-snug break-words text-ink-2">{detail(g)}</span>
                              <span className="mt-2 flex flex-wrap items-center gap-1.5">
                                {g.severity === 'critical' && (
                                  <span className={cx(chip, 'border-danger/30 bg-danger-soft text-danger')}>
                                    <span className="size-1.5 rounded-full bg-danger" aria-hidden />{t('severity.critical')}
                                  </span>
                                )}
                                <span className={cx(chip, categoryChip[category])}>{t('notifications.category.' + category)}</span>
                                {!gone && dest && (
                                  <span className={cx(chip, 'border-transparent bg-sunken font-medium text-ink-2')}>
                                    <ArrowRight className="size-3" aria-hidden />{t('notifications.go.' + dest.label, { n: fmtNum(g.count) })}
                                  </span>
                                )}
                              </span>
                            </span>
                          </Card>
                        </li>
                      )
                    })}
                  </ul>
                </section>
              ))}
              {data?.truncated && <p className="px-1 pt-3 text-center text-[12px] text-ink-3">{t('notifications.truncated', { n: fmtNum(groups.length) })}</p>}
            </div>

            <div className="flex shrink-0 justify-center border-t border-line bg-sunken/40 px-4 py-1.5">
              <button
                type="button"
                onClick={() => { setView(view === 'active' ? 'resolved' : 'active'); setFilter('all'); panelRef.current?.focus() }}
                className="inline-flex min-h-9 items-center gap-1.5 rounded-ctl px-2 text-[12.5px] font-semibold text-ink-2 hover:text-ink hover:underline"
              >
                {view === 'resolved' && <ArrowLeft className="size-3.5" aria-hidden />}
                {t(view === 'active' ? 'notifications.showResolved' : 'notifications.showActive')}
              </button>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  )
}
