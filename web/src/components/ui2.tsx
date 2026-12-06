import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { Check, ChevronDown } from 'lucide-react'
import { MechLabel, cx } from './ui'
import { dur, snap } from '../lib/motion'

/* ── Checkbox ───────────────────────────────────────────────────────── */
export function Checkbox({ on, mixed, onClick, label }: { on: boolean; mixed?: boolean; onClick: (e: React.MouseEvent) => void; label: string }) {
  return (
    <button
      role="checkbox" aria-checked={mixed ? 'mixed' : on} aria-label={label} onClick={onClick}
      className={cx('flex size-4 shrink-0 items-center justify-center rounded-[3px] border transition-colors duration-[120ms]', on || mixed ? 'border-graphite bg-graphite text-safety' : 'border-line-strong bg-surface hover:border-ink-3')}
    >
      {on && !mixed && <Check className="size-3" strokeWidth={3.5} />}
      {mixed && <span className="h-[2px] w-2 rounded-full bg-safety" />}
    </button>
  )
}

/* ── Filter dropdown (single select) ────────────────────────────────── */
export function FilterSelect<T extends string>({
  label, value, options, onChange, allLabel,
}: { label: string; value: T | 'all'; options: { value: T; label: ReactNode; count?: number }[]; onChange: (v: T | 'all') => void; allLabel: string }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const h = (e: MouseEvent) => { if (!ref.current?.contains(e.target as Node)) setOpen(false) }
    const k = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', h); document.addEventListener('keydown', k)
    return () => { document.removeEventListener('mousedown', h); document.removeEventListener('keydown', k) }
  }, [open])
  const current = options.find((o) => o.value === value)
  const active = value !== 'all'
  return (
    <div ref={ref} className="relative">
      <button
        onClick={() => setOpen(!open)} aria-expanded={open}
        className={cx('flex h-9 items-center gap-2 rounded-ctl border px-3 text-[13px] transition-colors', active ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink-2 hover:text-ink')}
      >
        <span className={cx('label-mech', active && 'text-on-graphite/70')}>{label}</span>
        <span className="font-medium">{current ? current.label : allLabel}</span>
        <ChevronDown className="size-3.5 opacity-60" />
      </button>
      <AnimatePresence>
        {open && (
          <motion.div
            initial={{ opacity: 0, y: -4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, y: -4 }} transition={{ duration: dur.quick, ease: snap }}
            className="absolute top-11 left-0 z-30 max-h-[340px] min-w-[220px] overflow-y-auto rounded-card border border-line bg-surface p-1 shadow-[0_12px_32px_rgba(0,0,0,.14)]"
            role="listbox"
          >
            {[{ value: 'all' as const, label: allLabel, count: undefined }, ...options].map((o) => {
              const on = o.value === value
              return (
                <button
                  key={o.value} role="option" aria-selected={on}
                  onClick={() => { onChange(o.value as T | 'all'); setOpen(false) }}
                  className={cx('flex w-full items-center gap-2 rounded-[4px] px-2.5 py-1.5 text-left text-[13px] hover:bg-sunken', on && 'font-semibold')}
                >
                  <span className="flex size-4 items-center justify-center">{on && <Check className="size-3.5" strokeWidth={3} />}</span>
                  <span className="flex flex-1 items-center gap-2">{o.label}</span>
                  {o.count !== undefined && <span className="font-mono text-[11px] text-ink-3">{o.count}</span>}
                </button>
              )
            })}
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  )
}

/* ── Key / value list ───────────────────────────────────────────────── */
export function KV({ rows }: { rows: [ReactNode, ReactNode][] }) {
  return (
    <dl className="divide-y divide-line">
      {rows.map(([k, v], i) => (
        <div key={i} className="grid grid-cols-[150px_1fr] items-center gap-3 py-2.5 text-[14px]">
          <dt><MechLabel>{k}</MechLabel></dt>
          <dd className="min-w-0 truncate">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

/* ── Signal bars ────────────────────────────────────────────────────── */
export function SignalBars({ rssi }: { rssi: number }) {
  const bars = rssi > -55 ? 4 : rssi > -65 ? 3 : rssi > -72 ? 2 : 1
  return (
    <span className="inline-flex items-end gap-[2px]" aria-label={rssi + ' dBm'}>
      {[1, 2, 3, 4].map((b) => <span key={b} className={cx('w-[3px] rounded-[1px]', b <= bars ? 'bg-ink' : 'bg-line-strong')} style={{ height: 3 + b * 3 }} />)}
    </span>
  )
}

/* ── Page header ────────────────────────────────────────────────────── */
export function PageHeader({ title, subtitle, actions, eyebrow }: { title: ReactNode; subtitle?: ReactNode; actions?: ReactNode; eyebrow?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-end gap-4 px-4 pt-4 pb-3 sm:px-6 sm:pt-6 sm:pb-4">
      <div className="min-w-0">
        {eyebrow}
        <h1 className="font-display text-[28px] leading-none font-semibold tracking-[0.01em] uppercase sm:text-[34px]">{title}</h1>
        {subtitle && <p className="mt-1.5 text-[14px] text-ink-3">{subtitle}</p>}
      </div>
      {actions && <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}
