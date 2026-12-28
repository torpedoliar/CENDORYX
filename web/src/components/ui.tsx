import { useId, type ButtonHTMLAttributes, type HTMLAttributes, type ReactNode } from 'react'
import { motion } from 'motion/react'
import { Zap } from 'lucide-react'
import { dur, snap } from '../lib/motion'

const cx = (...c: (string | false | null | undefined)[]) => c.filter(Boolean).join(' ')
export { cx }

/* ── Button ─────────────────────────────────────────────────────────── */
type Variant = 'primary' | 'secondary' | 'safety' | 'danger' | 'ghost'
type Size = 'sm' | 'md' | 'lg'
const variants: Record<Variant, string> = {
  primary: 'bg-graphite text-on-graphite hover:bg-graphite/88',
  secondary: 'bg-surface text-ink border border-line-strong hover:bg-sunken',
  safety: 'bg-safety text-on-safety hover:brightness-[0.96]',
  danger: 'bg-danger text-on-danger hover:bg-danger/90',
  ghost: 'text-ink-2 hover:bg-sunken hover:text-ink',
}
const sizes: Record<Size, string> = {
  sm: 'h-8 px-3 text-[13px] gap-1.5',
  md: 'h-10 px-4 text-[14px] gap-2',
  lg: 'h-12 px-5 text-[15px] gap-2',
}
export function Button({
  variant = 'secondary', size = 'md', className, ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; size?: Size }) {
  return (
    <button
      className={cx(
        'inline-flex shrink-0 items-center justify-center rounded-ctl font-semibold whitespace-nowrap select-none',
        'transition-[background-color,filter,transform] duration-[120ms] ease-snap active:translate-y-px',
        'disabled:pointer-events-none disabled:opacity-40',
        variants[variant], sizes[size], className,
      )}
      {...rest}
    />
  )
}

/* ── Machine label ──────────────────────────────────────────────────── */
export function MechLabel({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cx('label-mech', className)}>{children}</span>
}

/* ── Card ───────────────────────────────────────────────────────────── */
export function Card({ children, className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cx('rounded-card border border-line bg-surface', className)} {...rest}>{children}</div>
}

/* ── Boxed icon ─────────────────────────────────────────────────────── */
export function IconTile({ tone = 'neutral', size = 'md', className, children }: { tone?: Tone; size?: 'sm' | 'md'; className?: string; children: ReactNode }) {
  return (
    <span aria-hidden className={cx('flex shrink-0 items-center justify-center', size === 'sm' ? 'size-8 rounded-tile' : 'size-10 rounded-ctl', badgeTone[tone], className)}>
      {children}
    </span>
  )
}

/* ── Segmented tabs (classes shared by link tabs and button tabs) ───── */
export const tabListCls = 'inline-flex max-w-full gap-1 overflow-x-auto rounded-card border border-line bg-sunken p-1'
export const tabCls = (on: boolean) => cx(
  'relative flex h-9 shrink-0 items-center rounded-ctl px-3.5 text-[14px] whitespace-nowrap transition-colors duration-[120ms] focus-visible:-outline-offset-2',
  on ? 'bg-surface font-semibold text-ink shadow-raised' : 'font-medium text-ink-3 hover:text-ink',
)

/* ── LED status indicator ───────────────────────────────────────────── */
export type LedTone = 'online' | 'warning' | 'danger' | 'info' | 'offline' | 'busy'
const ledFill: Record<LedTone, string> = {
  online: 'bg-ok', warning: 'bg-safety', danger: 'bg-danger', info: 'bg-info',
  offline: 'border-[1.5px] border-idle bg-transparent', busy: 'bg-safety',
}
export function Led({ tone, live, size = 8, label }: { tone: LedTone; live?: boolean; size?: number; label?: string }) {
  const animation =
    tone === 'busy' ? 'led-busy 700ms linear infinite'
    : live ? 'led-on 900ms linear 1, live-ring 2.4s ease-out 900ms infinite'
    : 'led-on 900ms linear 1'
  return (
    <span
      key={tone}
      role="img"
      aria-label={label ?? tone}
      className={cx('inline-block shrink-0 rounded-full', ledFill[tone])}
      style={{ width: size, height: size, animation }}
    />
  )
}

/* ── Asset tag (metal plate) ────────────────────────────────────────── */
function Rivet() {
  return <span aria-hidden className="size-[5px] rounded-full bg-line-strong shadow-[inset_0_1px_1px_rgba(0,0,0,.25)]" />
}
export function AssetTag({ id, className }: { id: string; className?: string }) {
  return (
    <span
      className={cx(
        'inline-flex shrink-0 items-center gap-1.5 rounded-[6px] border border-line-strong px-1.5 py-1 whitespace-nowrap',
        'bg-linear-to-b from-[var(--tag-from)] to-[var(--tag-to)] shadow-[inset_0_1px_0_rgba(255,255,255,.55)]',
        'font-mono text-[12px] leading-none font-medium tracking-[0.02em] text-ink',
        className,
      )}
    >
      <Rivet />
      {id}
      <Rivet />
    </span>
  )
}

/* ── Battery gauge (10 segments) ────────────────────────────────────── */
export function BatteryGauge({ level, charging }: { level: number; charging?: boolean }) {
  const filled = Math.max(1, Math.ceil(level / 10))
  const tone = level <= 15 ? 'bg-danger' : level <= 35 ? 'bg-safety' : 'bg-ok'
  return (
    <span className="inline-flex items-center gap-2" aria-label={`Battery ${level}%${charging ? ', charging' : ''}`}>
      <span className="flex gap-[2px] rounded-[3px] border border-line-strong p-[2px]" aria-hidden>
        {Array.from({ length: 10 }, (_, i) => (
          <span key={i} className={cx('h-2.5 w-[4px] rounded-[1px] transition-colors duration-[160ms]', i < filled ? tone : 'bg-sunken')} />
        ))}
      </span>
      <span className={cx('w-9 font-mono text-[12px] tnum', level <= 15 ? 'text-danger' : 'text-ink-2')}>{level}%</span>
      {charging && <Zap aria-hidden className="-ml-1.5 size-3.5 fill-safety text-safety-ink" />}
    </span>
  )
}

/* ── Rolling counter (mechanical digits) ────────────────────────────── */
const DIGITS = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
const H = 1.08
function Digit({ d }: { d: number }) {
  return (
    <span aria-hidden className="relative inline-block overflow-hidden" style={{ height: `${H}em` }}>
      <motion.span
        className="flex flex-col"
        initial={false}
        animate={{ y: `${-d * H}em` }}
        transition={{ duration: dur.counter, ease: snap }}
      >
        {DIGITS.map((n) => (
          <span key={n} className="block text-center" style={{ height: `${H}em`, lineHeight: `${H}em` }}>{n}</span>
        ))}
      </motion.span>
    </span>
  )
}
export function RollingCounter({ value, className }: { value: number; className?: string }) {
  const chars = value.toLocaleString('en-US').split('')
  return (
    <span className={cx('inline-flex tnum', className)} style={{ lineHeight: `${H}em` }} aria-label={value.toLocaleString('en-US')} role="text">
      {chars.map((c, i) => {
        const pos = chars.length - i
        return /\d/.test(c) ? <Digit key={`d${pos}`} d={Number(c)} /> : <span key={`s${pos}`} aria-hidden>{c}</span>
      })}
    </span>
  )
}

/* ── Segmented control ──────────────────────────────────────────────── */
export function Segmented<T extends string>({
  value, options, onChange, label, size = 'sm', disabled = false,
}: {
  value: T
  options: { value: T; label: ReactNode }[]
  onChange: (v: T) => void
  label: string
  size?: 'sm' | 'md'
  disabled?: boolean
}) {
  const id = useId()
  return (
    <div role="radiogroup" aria-label={label} aria-disabled={disabled || undefined} className={cx('inline-flex max-w-full flex-wrap rounded-ctl border border-line bg-sunken p-[3px]', disabled && 'opacity-60')}>
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            role="radio"
            aria-checked={on}
            disabled={disabled}
            onClick={() => { if (!disabled) onChange(o.value) }}
            className={cx(
              'relative inline-flex shrink-0 items-center gap-1.5 rounded-tile whitespace-nowrap font-medium transition-colors duration-[120ms]',
              size === 'sm' ? 'h-7 px-2.5 text-[13px]' : 'h-9 px-3.5 text-[14px]',
              disabled && 'cursor-not-allowed',
              on ? 'text-ink' : 'text-ink-3 hover:text-ink',
            )}
          >
            {on && (
              <motion.span
                layoutId={`seg-${id}`}
                className="absolute inset-0 rounded-tile bg-surface shadow-raised"
                transition={{ duration: dur.quick, ease: snap }}
              />
            )}
            <span className="relative inline-flex items-center gap-1.5">{o.label}</span>
          </button>
        )
      })}
    </div>
  )
}

/* ── Badge ──────────────────────────────────────────────────────────── */
export type Tone = 'ok' | 'danger' | 'warn' | 'info' | 'neutral'
const badgeTone: Record<Tone, string> = {
  ok: 'bg-ok-soft text-ok',
  danger: 'bg-danger-soft text-danger',
  warn: 'bg-safety-soft text-safety-ink',
  info: 'bg-info-soft text-info',
  neutral: 'bg-sunken text-ink-2',
}
export function Badge({ tone = 'neutral', className, children, ...rest }: HTMLAttributes<HTMLSpanElement> & { tone?: Tone; children: ReactNode }) {
  return (
    <span className={cx('inline-flex h-6 items-center gap-1.5 rounded-tile border border-current/15 px-2 text-[12px] font-semibold whitespace-nowrap', badgeTone[tone], className)} {...rest}>
      {children}
    </span>
  )
}

/* ── Logo ───────────────────────────────────────────────────────────── */
export function LogoMark({ size = 28 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden className="shrink-0">
      <path d="M3 11V3h8M21 3h8v8M29 21v8h-8M11 29H3v-8" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="square" />
      <rect x="11" y="11" width="10" height="10" fill="var(--safety)" />
    </svg>
  )
}
export function Wordmark() {
  return (
    <span className="inline-flex items-center gap-2.5">
      <LogoMark />
      <span className="font-display text-[22px] leading-none font-semibold tracking-[0.12em]">CENDORYX</span>
    </span>
  )
}
