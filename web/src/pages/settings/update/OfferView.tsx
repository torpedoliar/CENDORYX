import { useTranslation } from 'react-i18next'
import {
  Bell, CircleArrowUp, DatabaseBackup, ListChecks, RefreshCw, ShieldAlert, ShieldCheck, Smartphone,
} from 'lucide-react'
import { Button, Card, CardHead, DowntimeCard, StatusBadge, Tile, notesOf, isLegacy } from './shared'
import type { ApiInstanceUpdatesResponse } from '../../../lib/api'

const FALLBACK_ICONS = [ListChecks, ShieldCheck, RefreshCw, Bell, DatabaseBackup, Smartphone] as const

/** "What is new": the offered version, its notes and what is down while installing. */
export function OfferView({ data, onUpdate, onOffline }: {
  data: ApiInstanceUpdatesResponse
  onUpdate: () => void
  onOffline: () => void
}) {
  const { t, i18n } = useTranslation()
  const lang = i18n.language === 'en' ? 'en' : 'id'
  const offer = data.offer!
  const notes = notesOf(offer, lang)
  const v = offer.version
  const from = data.current_version || '?'
  const eligible = offer.eligible !== false
  return (
    <div className="space-y-4">
      {offer.security && (
        <div role="status" className="flex items-center gap-3 rounded-card border border-danger/30 bg-danger-soft px-4 py-3">
          <ShieldAlert className="size-5 shrink-0 text-danger" aria-hidden />
          <div className="min-w-0 flex-1">
            <p className="text-[15px] font-bold text-danger">{t('instance.updates.g.new.securityTitle')}</p>
            <p className="text-[14px] text-ink">{t('instance.updates.g.new.securityText')}</p>
          </div>
        </div>
      )}
      <Card>
        <CardHead
          icon={CircleArrowUp} tone="info"
          title={t('instance.updates.g.new.version', { v })}
          extra={<StatusBadge tone={eligible ? 'info' : 'warn'}>{t(eligible ? 'instance.updates.g.new.ready' : 'instance.updates.g.words.blocked')}</StatusBadge>}
        />
        <div className="p-4 sm:p-5">
          <p className="mb-3 text-[14px] text-ink-2">{t('instance.updates.g.new.yours', { from })}</p>
          {notes.length > 0 ? (
            <ul className="grid gap-2.5 sm:grid-cols-2">
              {notes.map((n, i) => {
                const Icon = FALLBACK_ICONS[i % FALLBACK_ICONS.length]
                return (
                  <li key={i} className="flex items-start gap-3 rounded-card border border-line p-3">
                    <Tile icon={Icon} sm />
                    <span className="min-w-0">
                      {n.title && <span className="block text-[14px] font-bold break-words">{n.title}</span>}
                      {n.text && <span className="block text-[13px] break-words text-ink-2">{n.text}</span>}
                    </span>
                  </li>
                )
              })}
            </ul>
          ) : (
            <p className="text-[14px] text-ink-2">{t('instance.updates.g.new.noNotes', { v })}</p>
          )}
          {!eligible && (
            <p className="mt-3 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[14px] text-safety-ink">
              {t('instance.updates.g.new.notEligible', { v })}
            </p>
          )}
          {data.supported === false && <p className="mt-3 text-[14px] text-safety-ink">{t('instance.updates.g.new.unsupported', { v })}</p>}
          {isLegacy(from) && <p className="mt-3 text-[14px] text-safety-ink">{t('instance.updates.g.new.legacy', { from, v })}</p>}
        </div>
      </Card>
      <DowntimeCard />
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" variant="safety" size="lg" disabled={!eligible} onClick={onUpdate}>
          <CircleArrowUp className="size-4" aria-hidden />{t('instance.updates.g.new.update')}
        </Button>
        <Button type="button" variant="ghost" size="lg" onClick={onOffline}>{t('instance.updates.g.new.noInternet')}</Button>
      </div>
      <p className="text-[13px] text-ink-3">{t('instance.updates.g.new.changesNothing')}</p>
    </div>
  )
}
