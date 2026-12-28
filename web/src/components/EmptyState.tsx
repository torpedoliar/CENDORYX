import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Inbox } from 'lucide-react'
import { Button, IconTile } from './ui'

/**
 * An empty page says what it is for and offers the first step. Without the permission
 * (`allowed={false}`) it says who to ask instead of showing a button that would be refused.
 */
export function EmptyState({ kind, allowed = true, to, onClick }: {
  /** i18n block under `empty.`: title, text, cta and (when a permission applies) ask. */
  kind: string
  allowed?: boolean
  to?: '/devices' | '/enrollment' | '/operators' | '/organization' | '/groups'
  onClick?: () => void
}) {
  const { t } = useTranslation()
  const button = <Button variant="primary" size="sm" type="button" tabIndex={to ? -1 : undefined} onClick={onClick}>{t(`empty.${kind}.cta`)}</Button>
  return (
    <div className="px-5 py-10 text-center" data-testid={`empty-${kind}`}>
      <IconTile className="mx-auto mb-3"><Inbox className="size-5" /></IconTile>
      <p className="text-[15px] font-semibold text-ink">{t(`empty.${kind}.title`)}</p>
      <p className="mx-auto mt-1 max-w-[460px] text-[13px] text-ink-2">{t(`empty.${kind}.text`)}</p>
      <div className="mt-4 flex justify-center">
        {!allowed
          ? <p className="text-[13px] text-ink-3">{t(`empty.${kind}.ask`)}</p>
          : to ? <Link to={to} className="inline-flex">{button}</Link> : button}
      </div>
    </div>
  )
}
