import { useEffect, useRef, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { Moon, SlidersHorizontal, Sun } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { MechLabel, Segmented } from '../components/ui'
import { usePrefs } from '../lib/prefs'
import { dur, snap } from '../lib/motion'

export function PrefsMenu() {
  const { t, i18n } = useTranslation()
  const p = usePrefs()
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => { if (!ref.current?.contains(e.target as Node)) setOpen(false) }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('mousedown', onDown); document.removeEventListener('keydown', onKey) }
  }, [open])
  return (
    <div ref={ref} className="relative">
      <button
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        aria-label={t('shell.preferences')}
        className="flex h-9 items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 text-[13px] font-medium text-ink-2 hover:text-ink"
      >
        <SlidersHorizontal className="size-4" />
        <span className="font-mono text-[12px] uppercase">{i18n.language}</span>
      </button>
      <AnimatePresence>
        {open && (
          <motion.div
            initial={{ opacity: 0, y: -4 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -4 }}
            transition={{ duration: dur.quick, ease: snap }}
            className="absolute top-11 right-0 z-40 w-[300px] space-y-4 rounded-card border border-line bg-surface p-4 shadow-[0_12px_32px_rgba(0,0,0,.14)]"
          >
            <Row label={t('shell.language')}>
              <Segmented label={t('shell.language')} value={i18n.language as 'en' | 'id'} onChange={(l) => i18n.changeLanguage(l)}
                options={[{ value: 'en', label: 'English' }, { value: 'id', label: 'Indonesia' }]} />
            </Row>
            <Row label={t('shell.theme')}>
              <Segmented label={t('shell.theme')} value={p.theme} onChange={(theme) => p.set({ theme })}
                options={[{ value: 'light', label: <><Sun className="size-3.5" />{t('shell.light')}</> }, { value: 'dark', label: <><Moon className="size-3.5" />{t('shell.dark')}</> }]} />
            </Row>
            <Row label={t('shell.density')}>
              <Segmented label={t('shell.density')} value={p.density} onChange={(density) => p.set({ density })}
                options={[{ value: 'comfortable', label: t('shell.comfortable') }, { value: 'compact', label: t('shell.compact') }]} />
            </Row>
            <Row label={t('shell.motion')}>
              <Segmented label={t('shell.motion')} value={p.motion} onChange={(motion) => p.set({ motion })}
                options={[{ value: 'full', label: t('shell.motionFull') }, { value: 'reduced', label: t('shell.motionReduced') }]} />
            </Row>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  )
}
function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <MechLabel>{label}</MechLabel>
      {children}
    </div>
  )
}
