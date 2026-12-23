import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { ChevronsUpDown, LogOut, Menu, Search, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, LogoMark, MechLabel, cx } from '../components/ui'
import { getFocusable } from '../components/Modal'
import { devices, shiftAt, shifts, tenant } from '../mock/data'
import { shortId } from '../lib/api'
import { fmtNum, fmtTime } from '../lib/format'
import { useMediaQuery } from '../lib/useMediaQuery'
import { isNavActive, visibleNavSections } from './nav'
import { CommandPalette } from './CommandPalette'
import { PrefsMenu } from './PrefsMenu'
import { useSession } from './AuthSession'
import { useTaxonomy } from './Taxonomy'

export function Shell() {
  const { t } = useTranslation()
  const [cmdk, setCmdk] = useState(false)
  const [drawerOpen, setDrawerOpen] = useState(false)
  const isDesktop = useMediaQuery('(min-width: 1024px)')
  const menuBtnRef = useRef<HTMLButtonElement>(null)
  const drawerRef = useRef<HTMLDivElement>(null)

  const closeDrawer = useCallback(() => {
    setDrawerOpen(false)
    requestAnimationFrame(() => menuBtnRef.current?.focus())
  }, [])

  useEffect(() => {
    if (isDesktop && drawerOpen) setDrawerOpen(false)
  }, [isDesktop, drawerOpen])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); setCmdk((v) => !v) }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  useEffect(() => {
    if (!drawerOpen) return
    const root = drawerRef.current
    if (root) {
      const first = getFocusable(root)[0]
      ;(first ?? root).focus()
    }
  }, [drawerOpen])

  useEffect(() => {
    if (!drawerOpen) return
    const onKey = (e: KeyboardEvent) => {
      if (cmdk) return
      const root = drawerRef.current
      if (!root) return
      const active = document.activeElement
      if (active && active !== document.body && !root.contains(active)) return
      if (e.key === 'Escape') {
        e.preventDefault()
        closeDrawer()
        return
      }
      if (e.key === 'Tab') {
        if (!root.contains(active)) return
        const list = getFocusable(root)
        if (!list.length) {
          e.preventDefault()
          root.focus()
          return
        }
        const first = list[0]!
        const last = list[list.length - 1]!
        if (e.shiftKey && active === first) {
          e.preventDefault()
          last.focus()
        } else if (!e.shiftKey && active === last) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [cmdk, drawerOpen, closeDrawer])

  return (
    <div className="flex h-full">
      <Sidebar className="hidden lg:flex" />
      {drawerOpen && (
        <div
          id="mobile-nav-drawer"
          role="dialog"
          aria-modal="true"
          aria-label={t('shell.navigation')}
          className="fixed inset-0 z-40 flex lg:hidden"
        >
          <div className="fixed inset-0 bg-ink/40" aria-hidden="true" onClick={closeDrawer} />
          <div ref={drawerRef} tabIndex={-1} className="relative z-10 flex h-full outline-none">
            <Sidebar mobile onClose={closeDrawer} onNavigate={() => setDrawerOpen(false)} />
          </div>
        </div>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        <Topbar
          onSearch={() => setCmdk(true)}
          drawerOpen={drawerOpen}
          onToggleDrawer={() => setDrawerOpen((v) => !v)}
          menuBtnRef={menuBtnRef}
        />
        <main className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto">
          <Outlet />
        </main>
      </div>
      <CommandPalette open={cmdk} onClose={() => setCmdk(false)} />
    </div>
  )
}

function Sidebar({ className, mobile, onClose, onNavigate }: { className?: string; mobile?: boolean; onClose?: () => void; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const { signOut, mode, admin } = useSession()
  const { tenant: liveTenant } = useTaxonomy()
  const liveSession = mode === 'api'
  const displayName = admin?.display_name ?? (liveSession ? '' : 'Rizky Yohanes')
  const roleLabel = admin ? t('shell.role.' + admin.role, { defaultValue: admin.role.replace(/_/g, ' ') }) : (liveSession ? '' : t('shell.role.owner'))
  const initials = displayName.split(/\s+/).filter(Boolean).map((p) => p[0]).slice(0, 2).join('').toUpperCase()
  // The real tenant name when the API answered, the short id while it loads, and the
  // sample tenant in demo mode.
  const tenantLabel = liveTenant?.name ?? (admin ? shortId(admin.tenant_id) : (liveSession ? '' : tenant.name))
  // The badge shows the real tenant's initials in API mode, never the sample tenant's.
  const tenantBadge = liveSession
    ? (tenantLabel.split(/\s+/).filter(Boolean).map((p) => p[0]).slice(0, 3).join('').toUpperCase() || '—')
    : tenant.short
  const path = useRouterState({ select: (s) => s.location.pathname })
  const used = liveSession ? 0 : devices.length
  const pct = liveSession ? 0 : used / tenant.seats
  const sections = visibleNavSections(mode)
  return (
    <aside className={cx('flex w-[244px] shrink-0 flex-col border-r border-line bg-surface', className)}>
      <div className="flex h-14 items-center gap-2.5 border-b border-line px-4">
        <LogoMark size={24} />
        <span className="font-display text-[19px] leading-none font-semibold tracking-[0.12em]">CENDORYX</span>
        {mobile && onClose && (
          <button
            type="button"
            onClick={onClose}
            aria-label={t('shell.closeMenu')}
            className="ml-auto flex size-11 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-ink"
          >
            <X className="size-5" />
          </button>
        )}
      </div>
      <button className="mx-3 mt-3 flex items-center gap-2.5 rounded-ctl border border-line px-2.5 py-2 text-left hover:bg-sunken">
        <span className="flex size-7 items-center justify-center rounded-[4px] bg-graphite font-display text-[13px] font-semibold text-on-graphite">{tenantBadge}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[13px] font-semibold">{tenantLabel}</span>
          <span className="block text-[11px] text-ink-3">{liveSession ? t('auth.tenantFromSession') : tenant.edition}</span>
        </span>
        <ChevronsUpDown className="size-4 text-ink-3" />
      </button>
      <nav className="mt-2 flex-1 overflow-y-auto px-3 pb-3">
        {sections.map((s) => (
          <div key={s.key} className="mt-3">
            {s.key !== 'menu' && <MechLabel className="block px-2.5 pb-1">{t('nav.' + s.key)}</MechLabel>}
            {s.items.map((it) => {
              const on = isNavActive(path, it)
              return (
                <Link
                  key={it.to}
                  to={it.to}
                  onClick={onNavigate}
                  className={cx(
                    'relative flex items-center gap-2.5 rounded-ctl px-2.5 text-[14px] transition-colors duration-[120ms]',
                    mobile ? 'min-h-11 py-2' : 'h-9',
                    on ? 'bg-sunken font-semibold text-ink' : 'text-ink-2 hover:bg-sunken/60 hover:text-ink',
                  )}
                >
                  {on && <span className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-safety" />}
                  <it.icon className={cx('size-[18px]', on ? 'text-ink' : 'text-ink-3')} />
                  <span className="flex-1 truncate">{t('nav.' + it.key, { defaultValue: it.key })}</span>
                  {!it.ready && <span className="size-1.5 rounded-full bg-line-strong" title={t('shell.notDesignedYet')} />}
                </Link>
              )
            })}
          </div>
        ))}
      </nav>
      <div className="border-t border-line p-4">
        {/* Seat counts come from the sample snapshot only; a live session has no license
            endpoint yet, and showing a fake quota next to a real sign-in would mislead. */}
        {!liveSession && <>
          <div className="flex items-baseline justify-between">
            <MechLabel>{t('shell.seats')}</MechLabel>
            <span className="font-mono text-[12px] text-ink-2">{fmtNum(used)} / {fmtNum(tenant.seats)}</span>
          </div>
          <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-sunken">
            <div className={cx('h-full', pct > 0.9 ? 'bg-safety' : 'bg-graphite')} style={{ width: pct * 100 + '%' }} />
          </div>
        </>}
        <div className={cx('flex items-center gap-2.5', !liveSession && 'mt-4')}>
          <span className="flex size-8 items-center justify-center rounded-full bg-sunken text-[12px] font-semibold">{initials}</span>
          <span className="min-w-0">
            <span className="block truncate text-[13px] font-semibold">{displayName}</span>
            <span className="block text-[11px] text-ink-3">{roleLabel}</span>
          </span>
        </div>
        <Button variant="ghost" size="sm" className="mt-3 w-full justify-start" onClick={signOut}><LogOut className="size-4" />{liveSession ? t('auth.logoutLive') : t('auth.logout')}</Button>
      </div>
    </aside>
  )
}

/** The browser's own zone abbreviation (WIB, WITA, GMT+7 …) instead of a hard-coded one. */
function zoneLabel(at: number): string {
  try {
    return new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(at).find((p) => p.type === 'timeZoneName')?.value ?? ''
  } catch {
    return ''
  }
}

function Topbar({
  onSearch,
  drawerOpen,
  onToggleDrawer,
  menuBtnRef,
}: {
  onSearch: () => void
  drawerOpen: boolean
  onToggleDrawer: () => void
  menuBtnRef: React.RefObject<HTMLButtonElement | null>
}) {
  const { t } = useTranslation()
  const { mode } = useSession()
  const [now, setNow] = useState(Date.now())
  useEffect(() => { const id = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(id) }, [])
  const sh = mode !== 'api' ? shifts.find((s) => s.no === shiftAt(now))! : null
  return (
    <header className="flex h-14 shrink-0 items-center gap-2 border-b border-line bg-paper px-3 sm:gap-4 sm:px-5">
      <button
        ref={menuBtnRef}
        type="button"
        onClick={onToggleDrawer}
        aria-label={drawerOpen ? t('shell.closeMenu') : t('shell.openMenu')}
        aria-expanded={drawerOpen}
        aria-controls="mobile-nav-drawer"
        className="flex size-11 shrink-0 items-center justify-center rounded-ctl border border-line bg-surface text-ink hover:bg-sunken lg:hidden"
      >
        <Menu className="size-5" />
      </button>
      <button onClick={onSearch} className="flex h-9 min-w-0 flex-1 max-w-[420px] items-center gap-2.5 rounded-ctl border border-line-strong bg-surface px-3 text-left text-[14px] text-ink-3 hover:border-ink-3">
        <Search className="size-4 shrink-0" />
        <span className="min-w-0 flex-1 truncate">{t('shell.search')}</span>
        <kbd className="hidden rounded-[3px] border border-line px-1.5 font-mono text-[11px] sm:inline-block">Ctrl K</kbd>
      </button>
      <div className="ml-auto flex shrink-0 items-center gap-2 sm:gap-4">
        {/* The shift schedule is sample data (no shift-schedule API yet): demo mode only, labelled. */}
        {mode !== 'api' && sh && <>
          <span className="hidden items-center gap-2 text-[13px] text-ink-2 md:flex">
            <MechLabel className="text-ink-2">{t('shell.shift', { n: sh.no })}</MechLabel>
            <span className="font-mono text-[12px] text-ink-3">{String(sh.start).padStart(2, '0')}:00–{String(sh.end).padStart(2, '0')}:00</span>
            <Badge tone="neutral">{t('shell.sample')}</Badge>
          </span>
          <span className="hidden h-5 w-px bg-line-strong md:block" />
        </>}
        <span className="font-mono text-[13px] whitespace-nowrap text-ink tnum">{fmtTime(now, true)} <span className="hidden text-ink-3 sm:inline">{zoneLabel(now)}</span></span>
        <PrefsMenu />
      </div>
    </header>
  )
}
