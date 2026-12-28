import type { ReactNode } from 'react'
import type { LucideIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { IconTile, LogoMark, MechLabel, cx } from './ui'
import { LanguageToggle } from './LanguageToggle'

/** The frame of the pages outside the shell: sign in, first setup, set a password. */
export function AuthFrame({ icon: Icon, kicker, title, wide, after, children }: {
  icon: LucideIcon
  kicker: string
  title: string
  wide?: boolean
  /** Notes under the card. */
  after?: ReactNode
  children: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div className="flex min-h-screen items-center justify-center bg-paper px-4 py-10">
      <div className={cx('w-full', wide ? 'max-w-[560px]' : 'max-w-[450px]')}>
        <div className="mb-7 flex items-center gap-3">
          <LogoMark size={34} />
          <span>
            <span className="block font-display text-[26px] leading-none font-semibold tracking-[0.12em]">CENDORYX</span>
            <span className="mt-1 block text-[12px] tracking-[0.02em] text-ink-3">{t('app.tagline')}</span>
          </span>
          <div className="ml-auto"><LanguageToggle /></div>
        </div>
        <div className="overflow-hidden rounded-dialog border border-line bg-surface shadow-raised">
          <div className="h-1 bg-safety" aria-hidden="true" />
          <div className="p-6 sm:p-8">
            <div className="flex items-center gap-3">
              <IconTile tone="warn"><Icon className="size-5" /></IconTile>
              <div className="min-w-0">
                <MechLabel>{kicker}</MechLabel>
                <h1 className="title-page">{title}</h1>
              </div>
            </div>
            {children}
          </div>
        </div>
        {after}
      </div>
    </div>
  )
}
