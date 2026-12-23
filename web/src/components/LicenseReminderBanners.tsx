import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Info, X } from 'lucide-react'
import { cx } from './ui'
import { type ApiLicense, type ApiLicenseReminder } from '../lib/api'
import { dismissReminderToday, isReminderDismissedToday } from '../lib/licenseView'

function storageOrNull(): Storage | null {
  return typeof window !== 'undefined' && window.localStorage ? window.localStorage : null
}

/**
 * Package reminders above the license card (ADR 0066 §6, §7). Takes the card's license so a
 * check-in updates both; state banners (expired, capacity, check-in) live in the card itself.
 */
export function LicenseReminderBanners({ license }: { license: ApiLicense | null }) {
  const { t, i18n } = useTranslation()
  const [dismissedIds, setDismissedIds] = useState<Record<string, boolean>>({})

  if (!license) return null

  const storage = storageOrNull()
  const visibleReminders = (license.reminders ?? []).filter((r) => !dismissedIds[r.id] && !isReminderDismissedToday(r.id, storage))
  if (!visibleReminders.length) return null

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
    <div className="mb-3 space-y-2" data-testid="license-reminder-banners">
      {visibleReminders.map((r) => {
        // While another package keeps the license active, an ended one is a note, not an error.
        const severity = r.kind === 'expired' && license.state === 'valid' ? 'info' : r.severity
        const tone = severity === 'danger'
          ? 'border-danger/30 bg-danger-soft text-danger'
          : severity === 'info'
            ? 'border-line bg-info-soft text-info'
            : 'border-safety/50 bg-safety-soft text-safety-ink'
        return (
          <div key={r.id} role={severity === 'info' ? 'status' : 'alert'} data-testid={`license-reminder-${r.kind}`} className={cx('flex flex-wrap items-center gap-3 rounded-card border px-4 py-2.5 text-[13px]', tone)}>
            {severity === 'info' ? <Info className="size-4 shrink-0" /> : <AlertTriangle className="size-4 shrink-0" />}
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
