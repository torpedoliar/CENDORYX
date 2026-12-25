import { useEffect, useId, useRef, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { dur, snap } from '../lib/motion'
import { cx } from './ui'

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'textarea:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

export function getFocusable(root: HTMLElement | null): HTMLElement[] {
  if (!root) return []
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => el.getAttribute('aria-hidden') !== 'true' && (el.offsetParent !== null || el.getClientRects().length > 0),
  )
}

export function Modal({ open, onClose, closeDisabled = false, title, children, footer, width = 520 }: { open: boolean; onClose: () => void; closeDisabled?: boolean; title: ReactNode; children: ReactNode; footer?: ReactNode; width?: number }) {
  const { t } = useTranslation()
  const titleId = useId()
  const dialogRef = useRef<HTMLDivElement>(null)
  const prevFocusRef = useRef<HTMLElement | null>(null)
  const wasOpenRef = useRef(false)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const closeDisabledRef = useRef(closeDisabled)
  closeDisabledRef.current = closeDisabled

  useEffect(() => {
    if (open) {
      if (!wasOpenRef.current) {
        prevFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
        wasOpenRef.current = true
      }
      const dialog = dialogRef.current
      if (dialog && !dialog.contains(document.activeElement)) {
        const items = getFocusable(dialog)
        ;(items[0] ?? dialog).focus()
      }
      return
    }
    if (wasOpenRef.current) {
      wasOpenRef.current = false
      const prev = prevFocusRef.current
      prevFocusRef.current = null
      if (prev && prev.isConnected) prev.focus()
    }
  }, [open])

  useEffect(() => () => {
    if (wasOpenRef.current) {
      wasOpenRef.current = false
      const prev = prevFocusRef.current
      prevFocusRef.current = null
      if (prev && prev.isConnected) prev.focus()
    }
  }, [])

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      // With a confirmation stacked on a form dialog, only the top one answers Tab and Esc.
      const open = document.querySelectorAll('[role="dialog"][aria-modal="true"]')
      if (open.length > 1 && open[open.length - 1] !== dialogRef.current) return
      if (e.key === 'Escape') {
        if (!closeDisabledRef.current) onCloseRef.current()
        return
      }
      if (e.key !== 'Tab') return
      const dialog = dialogRef.current
      if (!dialog) return
      const items = getFocusable(dialog)
      if (items.length === 0) {
        e.preventDefault()
        dialog.focus()
        return
      }
      const first = items[0]
      const last = items[items.length - 1]
      const active = document.activeElement
      if (e.shiftKey) {
        if (active === first || !dialog.contains(active)) {
          e.preventDefault()
          last.focus()
        }
      } else if (active === last || !dialog.contains(active)) {
        e.preventDefault()
        first.focus()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open])

  return (
    <AnimatePresence>
      {open && (
        <motion.div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim p-4" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick }} onMouseDown={() => { if (!closeDisabled) onClose() }}>
          <motion.div ref={dialogRef} tabIndex={-1} role="dialog" aria-modal="true" aria-labelledby={titleId} onMouseDown={(e) => e.stopPropagation()}
            initial={{ opacity: 0, y: 10 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: 10 }} transition={{ duration: dur.quick, ease: snap }}
            className={cx('flex max-h-[calc(100vh-32px)] w-full flex-col overflow-hidden rounded-card border border-line bg-surface shadow-[0_24px_60px_rgba(0,0,0,.25)] outline-none')} style={{ maxWidth: width }}>
            <div className="flex items-center border-b border-line px-5 py-3.5">
              <h2 id={titleId} className="text-[16px] font-semibold">{title}</h2>
              <button type="button" aria-label={t('common.close')} disabled={closeDisabled} onClick={() => { if (!closeDisabled) onClose() }} className="ml-auto flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-ink disabled:pointer-events-none disabled:opacity-40"><X className="size-4" /></button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto p-5">{children}</div>
            {footer && <div className="flex items-center justify-end gap-2 border-t border-line bg-sunken px-5 py-3">{footer}</div>}
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  )
}

export function FormRow({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <label className="flex flex-col gap-1.5">
      <span className="label-mech">{label}</span>
      {children}
      {hint && <span className="text-[12px] text-ink-3">{hint}</span>}
    </label>
  )
}
export const inputCls = 'h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink'
