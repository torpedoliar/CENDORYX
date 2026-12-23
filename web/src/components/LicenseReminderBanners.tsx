import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Clock, Info, ShieldAlert, X } from 'lucide-react'
import { Button, cx } from './ui'
import { useSession } from '../app/AuthSession'
import { fetchLicense, resolveApiBase, type ApiLicense, type ApiLicenseReminder } from '../lib/api'
import { dismissReminderToday, isReminderDismissedToday } from '../lib/licenseView'

function storageOrNull(): Storage | null {
  return typeof window !== 'undefined' && window.localStorage ? window.localStorage : null
}

/**
 * Top-of-page license reminders and capacity/expiry banners shown on Settings (the
 * home page lists the same facts under "Needs action"; ADR 0066 §6, §7). Needs devices.read; unauthorized
 * sessions silently show nothing.
 */
export function LicenseReminderBanners({ license: initialLicense }: { license?: ApiLicense | null }) {
  const { t, i18n } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const [loaded, setLoaded] = useState<ApiLicense | null>(null)
  const [dismissedIds, setDismissedIds] = useState<Record<string, boolean>>({})

  const license = initialLicense ?? loaded

  useEffect(() => {
    if (initialLicense !== undefined) return
    if (!base || mode !== 'api' || !admin) return
    const c = new AbortController()
    fetchLicense(base, { credentials: 'include', signal: c.signal })
      .then((v) => { if (!c.signal.aborted) setLoaded(v) })
      .catch(() => { /* role without devices.read or transient failure */ })
    return () => c.abort()
  }, [base, mode, admin, initialLicense])

  if (mode !== 'api' || !license) return null

  const storage = storageOrNull()
  const visibleReminders = (license.reminders ?? []).filter((r) => !dismissedIds[r.id] && !isReminderDismissedToday(r.id, storage))
  const showOverCapacity = Boolean(license.over_capacity && license.state === 'valid')
  const showExpired = license.state === 'expired' && !license.conversion_notice
  const showStale = typeof license.checkin_stale_days === 'number' && license.checkin_stale_days > 14
  const showNever = Boolean(license.checkin_never && license.configured && license.state !== 'none' && license.state !== 'unlicensed')

  if (!visibleReminders.length && !showOverCapacity && !showExpired && !showStale && !showNever) {
    return null
  }

  const fmtDate = (iso?: string) => iso ? new Date(iso).toLocaleDateString(i18n.language, { day: 'numeric', month: 'short', year: 'numeric' }) : ''

  const dismiss = (id: string) => {
    dismissReminderToday(id, storage)
    setDismissedIds((prev) => ({ ...prev, [id]: true }))
  }

  const reminderMessage = (r: ApiLicenseReminder): string => {
    const pkgKind = r.package_kind ? t(`settings.license.ui.packages.kinds.${r.package_kind}`, { defaultValue: r.package_kind }) : ''
    switch (r.kind) {
      case 'expiring':
        return t('settings.license.ui.reminders.expiring', {
          kind: pkgKind,
          days: r.days_left ?? r.threshold_days ?? 0,
          date: fmtDate(r.expires_at),
          seats: r.seats ?? 0,
          edition: r.edition ?? '',
        })
      case 'expired':
        return t('settings.license.ui.reminders.expired', {
          kind: pkgKind,
          date: fmtDate(r.expires_at),
          seats: r.seats ?? 0,
          edition: r.edition ?? '',
        })
      case 'voided':
        return t('settings.license.ui.reminders.voided', { sequence: r.sequence ?? 0 })
      case 'trial_superseded':
        return t('settings.license.ui.reminders.trialSuperseded')
      default:
        return ''
    }
  }

  return (
    <div className="mx-auto max-w-[1180px] space-y-2 px-4 pt-4 sm:px-6" data-testid="license-reminder-banners">
      {showOverCapacity && (
        <div role="alert" data-testid="license-over-capacity-banner" className="flex flex-wrap items-center gap-3 rounded-card border border-danger/30 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <ShieldAlert className="size-4 shrink-0" />
          <span className="min-w-0 flex-1 font-medium">
            {t('settings.license.ui.reminders.overCapacity', { used: license.devices_used, total: license.seats ?? license.aggregate?.seats_total ?? 0 })}
          </span>
          <Link to="/devices" className="shrink-0">
            <Button size="sm" variant="secondary">{t('settings.license.ui.reminders.retireDevicesCta')}</Button>
          </Link>
        </div>
      )}

      {showExpired && (
        <div role="alert" data-testid="license-expired-banner" className="flex flex-wrap items-center gap-3 rounded-card border border-danger/30 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <AlertTriangle className="size-4 shrink-0" />
          <span className="min-w-0 flex-1 font-medium">{t('settings.license.ui.reminders.expiredReadOnly')}</span>
        </div>
      )}

      {showStale && (
        <div role="status" data-testid="license-checkin-stale-banner" className="flex flex-wrap items-center gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink">
          <Clock className="size-4 shrink-0" />
          <span className="min-w-0 flex-1">{t('settings.license.ui.reminders.checkinStale', { count: license.checkin_stale_days })}</span>
        </div>
      )}

      {!showStale && showNever && (
        <div role="status" data-testid="license-checkin-never-banner" className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-sunken/60 px-4 py-2 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />
          <span className="min-w-0 flex-1">{t('settings.license.ui.reminders.checkinNever')}</span>
        </div>
      )}

      {visibleReminders.map((r) => {
        const tone = r.severity === 'danger'
          ? 'border-danger/30 bg-danger-soft text-danger'
          : r.severity === 'info'
            ? 'border-line bg-info-soft text-info'
            : 'border-safety/50 bg-safety-soft text-safety-ink'
        return (
          <div key={r.id} role={r.severity === 'info' ? 'status' : 'alert'} data-testid={`license-reminder-${r.kind}`} className={cx('flex flex-wrap items-center gap-3 rounded-card border px-4 py-2.5 text-[13px]', tone)}>
            {r.severity === 'info' ? <Info className="size-4 shrink-0" /> : <AlertTriangle className="size-4 shrink-0" />}
            <span className="min-w-0 flex-1">{reminderMessage(r)}</span>
            <button
              type="button"
              onClick={() => dismiss(r.id)}
              data-testid={`dismiss-reminder-${r.kind}`}
              className="inline-flex shrink-0 items-center gap-1 rounded-ctl border border-current/25 px-2.5 py-1 text-[12px] font-medium hover:bg-surface/40"
            >
              <X className="size-3.5" />
              {t('settings.license.ui.reminders.dismissToday')}
            </button>
          </div>
        )
      })}
    </div>
  )
}
