import { useTranslation } from 'react-i18next'
import { Bell, CircleArrowUp, Server, ShieldAlert } from 'lucide-react'
import { Card, CardHead, StatusBadge, notesOf, type Lang, langOf } from './shared'
import type { ApiInstanceUpdatesResponse } from '../../../lib/api'
import { fmtDate } from '../../../lib/format'

/** Docker ships no updater on purpose: the same page only informs (contract 5.5). */
export function DockerView({ data }: { data: ApiInstanceUpdatesResponse }) {
  const { t, i18n } = useTranslation()
  const lang: Lang = langOf(i18n.language)
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const offer = data.offer ?? null
  const notes = offer ? notesOf(offer, lang) : []
  const sup = data.support
  const parts = sup ? [sup.name, sup.phone].filter(Boolean) as string[] : []
  const contact = parts.length === 2 ? k('docker.contact', { name: parts[0], phone: parts[1] })
    : parts.length === 1 ? k('docker.contactOne', { v: parts[0] }) : ''
  const level = offer ? (data.supported === false || offer.security ? 'danger' : offer.level) : 'info'
  return (
    <div className="space-y-4">
      <Card>
        <CardHead icon={Server} tone="info" title={k('docker.title')} />
        <div className="space-y-3 p-4 sm:p-5">
          <p className="text-[14px]"><span className="text-ink-2">{k('docker.versionNow', { v: data.current_version || '—' })}</span></p>
          {offer && (
            <p className="text-[14px] font-semibold">{k('docker.versionNew', { v: offer.version })}</p>
          )}
          {offer?.security && (
            <div role="status" className="flex items-start gap-3 rounded-card border border-danger/30 bg-danger-soft px-4 py-3">
              <ShieldAlert className="mt-0.5 size-5 shrink-0 text-danger" aria-hidden />
              <div className="min-w-0 flex-1">
                <p className="text-[15px] font-bold text-danger">{k('new.securityTitle')}</p>
                <p className="text-[14px] text-ink">{k('new.securityText')}</p>
              </div>
            </div>
          )}
          {offer && notes.length > 0 && (
            <>
              <p className="text-[14px] text-ink-2">{k('new.yours', { from: data.current_version || '?' })}</p>
              <ul className="space-y-2 text-[14px]">
                {notes.map((n, i) => (
                  <li key={i} className="rounded-card border border-line p-3">
                    {n.title && <span className="block font-bold break-words">{n.title}</span>}
                    {n.text && <span className="block text-[13px] break-words text-ink-2">{n.text}</span>}
                  </li>
                ))}
              </ul>
            </>
          )}
          {offer?.since && (
            <p className="flex items-center gap-2 text-[13px] text-ink-2">
              <Bell className="size-4 shrink-0" aria-hidden />
              {t('instance.updates.g.banner.offerInfo', { v: offer.version })}{Number.isFinite(Date.parse(offer.since)) ? ' · ' + fmtDate(Date.parse(offer.since)) : ''}
              {offer.days >= 30 && <StatusBadge tone={level === 'danger' ? 'danger' : 'warn'}>{k('banner.offerWarn', { n: offer.days })}</StatusBadge>}
            </p>
          )}
          {!offer && (
            <>
              <p className="flex items-center gap-2 text-[14px] font-semibold"><CircleArrowUp className="size-4" aria-hidden />{k('common.upToDate')}</p>
              <p className="text-[13px] text-ink-3">{k('common.upToDateHint')}</p>
            </>
          )}
        </div>
      </Card>
      <Card>
        <div className="p-4 sm:p-5">
          <p className="text-[15px] font-bold">{k('docker.custody')}</p>
          <p className="mt-1 text-[13px] text-ink-3">{k('docker.how')}</p>
          {contact && <p className="mt-1 text-[14px] text-ink-2">{contact}</p>}
        </div>
      </Card>
    </div>
  )
}
