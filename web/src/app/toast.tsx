import { createContext, useCallback, useContext, useState, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { Check, Info, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { dur, snap } from '../lib/motion'
import { cx } from '../components/ui'

type Toast = { id: number; title: string; body?: string; tone: 'ok' | 'info' }
const Ctx = createContext<(t: Omit<Toast, 'id'>) => void>(() => {})
let seq = 0

export function ToastProvider({ children }: { children: ReactNode }) {
  const { t: tr } = useTranslation()
  const [items, setItems] = useState<Toast[]>([])
  const dismiss = (id: number) => setItems((s) => s.filter((x) => x.id !== id))
  const push = useCallback((t: Omit<Toast, 'id'>) => {
    const id = ++seq
    setItems((s) => [...s.slice(-2), { ...t, id }])
    // A multi-line title is an error with its next step: leave time to read it.
    setTimeout(() => dismiss(id), t.title.includes('\n') ? 12000 : 4500)
  }, [])
  return (
    <Ctx.Provider value={push}>
      {children}
      <div className="pointer-events-none fixed right-5 bottom-5 z-[60] flex w-[380px] flex-col gap-2" aria-live="polite">
        <AnimatePresence initial={false}>
          {items.map((t) => (
            <motion.div
              key={t.id}
              layout
              initial={{ opacity: 0, x: 24 }}
              animate={{ opacity: 1, x: 0 }}
              exit={{ opacity: 0, x: 24 }}
              transition={{ duration: dur.quick, ease: snap }}
              className="pointer-events-auto flex gap-3 rounded-card border border-line bg-surface p-3.5 shadow-[0_8px_24px_rgba(0,0,0,.12)]"
            >
              <span className={cx('mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full', t.tone === 'ok' ? 'bg-ok text-white' : 'bg-info text-white')}>
                {t.tone === 'ok' ? <Check className="size-3" strokeWidth={3.5} /> : <Info className="size-3" strokeWidth={3} />}
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-[14px] font-semibold break-words whitespace-pre-line">{t.title}</div>
                {t.body && <div className="mt-0.5 text-[13px] text-ink-3">{t.body}</div>}
              </div>
              <button onClick={() => dismiss(t.id)} aria-label={tr('common.close')} className="self-start text-ink-3 hover:text-ink"><X className="size-4" /></button>
            </motion.div>
          ))}
        </AnimatePresence>
      </div>
    </Ctx.Provider>
  )
}
export const useToast = () => useContext(Ctx)
