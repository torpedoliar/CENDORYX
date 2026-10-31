import { Link } from '@tanstack/react-router'
import { ArrowRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, MechLabel } from '../components/ui'

export function Soon({ navKey }: { navKey: string }) {
  const { t } = useTranslation()
  return (
    <div className="blueprint flex h-full items-center justify-center">
      <div className="max-w-[460px] rounded-card border border-line bg-surface p-8 text-center">
        <MechLabel className="text-safety-ink">{t('nav.' + navKey)}</MechLabel>
        <h1 className="mt-2 font-display text-[30px] leading-tight font-semibold uppercase">{t('soon.title')}</h1>
        <p className="mt-2 text-[14px] text-ink-2">{t('soon.body')}</p>
        <Link to="/devices"><Button variant="primary" className="mt-6">{t('soon.back')}<ArrowRight className="size-4" /></Button></Link>
      </div>
    </div>
  )
}
