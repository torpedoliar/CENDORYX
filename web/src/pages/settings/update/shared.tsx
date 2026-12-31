import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { CircleCheck, CircleX, Clock, type LucideIcon } from 'lucide-react'
import { Badge, Button, Card, IconTile, Led, cx, type LedTone, type Tone } from '../../../components/ui'
import {
  fetchInstanceBackups, runInstanceBackup,
  type ApiInstanceUpdatesResponse, type ApiUpdateNoteItem, type ApiUpdateOffer,
} from '../../../lib/api'
import { backupOutcome } from '../../../lib/backupOutcome'
import { dayKey } from '../../../lib/notifications'
import { fmtDate, fmtTime } from '../../../lib/format'

export type Lang = 'en' | 'id'
export const langOf = (lng: string): Lang => (lng === 'en' ? 'en' : 'id')

/** A safety-yellow fill is fine; its words use the darker safety ink (DESIGN.md). */
const ledOf: Record<Tone, LedTone> = { ok: 'online', danger: 'danger', warn: 'warning', info: 'info', neutral: 'offline' }

/** Status is always a lamp plus a word, never colour alone. */
export function StatusBadge({ tone = 'neutral', busy, className, children }: { tone?: Tone; busy?: boolean; className?: string; children: ReactNode }) {
  return (
    <Badge tone={tone} className={className}>
      <Led tone={busy ? 'busy' : ledOf[tone]} size={7} />
      {children}
    </Badge>
  )
}

export function Tile({ tone = 'neutral', icon: Icon, sm }: { tone?: Tone; icon: LucideIcon; sm?: boolean }) {
  return (
    <IconTile tone={tone} size={sm ? 'sm' : 'md'}>
      <Icon className={sm ? 'size-4' : 'size-[18px]'} aria-hidden />
    </IconTile>
  )
}

export function CardHead({ tone = 'neutral', icon, title, extra, as: H = 'h3' }: { tone?: Tone; icon: LucideIcon; title: ReactNode; extra?: ReactNode; as?: 'h2' | 'h3' }) {
  return (
    <div className="card-head">
      <Tile tone={tone} icon={icon} />
      <H className="min-w-0 flex-1">{title}</H>
      {extra}
    </div>
  )
}

export type BannerTone = 'danger' | 'warn' | 'info' | 'ok'
const bannerStyle: Record<BannerTone, { box: string; text: string }> = {
  danger: { box: 'border-danger/30 bg-danger-soft', text: 'text-danger' },
  warn: { box: 'border-safety/50 bg-safety-soft', text: 'text-safety-ink' },
  info: { box: 'border-line bg-info-soft', text: 'text-info' },
  ok: { box: 'border-line bg-ok-soft', text: 'text-ok' },
}

/** One message above a card: an icon, a bold title, plain lines, optional buttons. */
export function Banner({ tone, icon: Icon, title, children, actions, role = 'status' }: {
  tone: BannerTone
  icon: LucideIcon
  title: ReactNode
  children?: ReactNode
  actions?: ReactNode
  role?: 'status' | 'alert'
}) {
  const s = bannerStyle[tone]
  return (
    <div role={role} className={cx('flex flex-wrap items-center gap-3 rounded-card border px-4 py-3', s.box)}>
      <Icon className={cx('size-5 shrink-0', s.text)} aria-hidden />
      <div className="min-w-0 flex-1 basis-[220px]">
        <p className={cx('text-[15px] font-bold', s.text)}>{title}</p>
        {children && <div className="text-[14px] text-ink">{children}</div>}
      </div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </div>
  )
}

/** What is down while the server is reinstalled (contract 1.5, sample "Yang mati"). */
export function DowntimeCard() {
  const { t } = useTranslation()
  return (
    <Card>
      <CardHead icon={Clock} tone="warn" title={t('instance.updates.g.downtime.title')} />
      <div className="space-y-3 p-4 sm:p-5">
        <p className="text-[15px] font-semibold">{t('instance.updates.g.downtime.lead')}</p>
        <ul className="space-y-2 text-[14px]">
          <li className="flex gap-2.5">
            <CircleX className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden />
            <span>{t('instance.updates.g.downtime.dash')}</span>
          </li>
          <li className="flex gap-2.5">
            <CircleX className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden />
            <span>{t('instance.updates.g.downtime.cmd')}</span>
          </li>
          <li className="flex gap-2.5">
            <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />
            <span><strong>{t('instance.updates.g.downtime.phonesBold')}</strong>{t('instance.updates.g.downtime.phones')}</span>
          </li>
          <li className="flex gap-2.5">
            <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />
            <span>{t('instance.updates.g.downtime.reconnect')}</span>
          </li>
        </ul>
      </div>
    </Card>
  )
}

/** The disk names the API sends for a full disk (K1 038eeae); anything else is the general sentence. */
export const DISK_PLACES = ['data', 'program', 'temp', 'database'] as const
export type DiskPlace = (typeof DISK_PLACES)[number]
export const diskPlace = (v: unknown): DiskPlace | null => (DISK_PLACES.includes(v as DiskPlace) ? (v as DiskPlace) : null)
const PLACE_WORD: Record<DiskPlace, string> = { data: 'data', program: 'program', temp: 'temp', database: 'database' }
export const diskPlaceWord = (p: DiskPlace): string => PLACE_WORD[p]

/** Size for people: "0,4 GB", "5,8 GB", "512 MB". */
export function fmtBytes(n: unknown, lang: Lang): string {
  const v = Number(n)
  if (!Number.isFinite(v) || v < 0) return '—'
  const units: [number, string][] = [[1e9, 'GB'], [1e6, 'MB'], [1e3, 'KB']]
  const hit = units.find(([u]) => v >= u)
  const num = new Intl.NumberFormat(lang === 'id' ? 'id-ID' : 'en-US', { maximumFractionDigits: 1 })
  return hit ? `${num.format(v / hit[0])} ${hit[1]}` : `${num.format(v)} B`
}

export function safeTz(tz?: string): string {
  const z = tz || 'Asia/Jakarta'
  try { new Intl.DateTimeFormat('en', { timeZone: z }).format(0); return z } catch { return 'Asia/Jakarta' }
}

/** "01.00" in Indonesian, "01:00" in English, in the given zone. */
export function hhmm(iso: string, tz: string | undefined, lang: Lang): string {
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return '—'
  const s = new Intl.DateTimeFormat('en-GB', { timeZone: safeTz(tz), hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(ts)
  return lang === 'id' ? s.replace(':', '.') : s
}

const ZONES: Record<string, string> = { 'Asia/Jakarta': 'WIB', 'Asia/Makassar': 'WITA', 'Asia/Jayapura': 'WIT' }
export const tzLabel = (tz?: string): string => ZONES[tz ?? ''] ?? (tz ? tz.replace(/_/g, ' ') : 'WIB')

/** The window end: the approval deadline sits 30 minutes before the end (contract 1.3). */
export const windowEnd = (deadlineAt: string): string => {
  const ts = Date.parse(deadlineAt)
  return Number.isFinite(ts) ? new Date(ts + 30 * 60_000).toISOString() : ''
}

export function windowFrom(startAt: string, deadlineAt: string, tz: string | undefined, lang: Lang): { from: string; to: string; tz: string } {
  return { from: hhmm(startAt, tz, lang), to: hhmm(windowEnd(deadlineAt), tz, lang), tz: tzLabel(tz) }
}

/** Tonight's window from GET /v1/instance/updates: {start_at, deadline_at, timezone}. */
export function windowHours(u: ApiInstanceUpdatesResponse, lang: Lang): { from: string; to: string; tz: string } {
  const w = u.window
  const start = w?.start_at || new Date().toISOString()
  const end = w?.deadline_at ? windowEnd(w.deadline_at) : start
  const tz = w?.timezone || 'Asia/Jakarta'
  return { from: hhmm(start, tz, lang), to: hhmm(end, tz, lang), tz: tzLabel(tz) }
}

/** Release notes in the reader's language, with the other language as the fallback. */
export function notesOf(offer: Pick<ApiUpdateOffer, 'notes'>, lang: Lang): ApiUpdateNoteItem[] {
  const n = offer.notes
  if (!n) return []
  const first = lang === 'en' ? n.en : n.id
  const second = lang === 'en' ? n.id : n.en
  const list = first && first.length ? first : second && second.length ? second : []
  return list.filter((x) => x && (x.title || x.text))
}

/** Uppercase the first letter of a sentence glued after another one ("diperiksa sehat. hari ini"). */
export const capFirst = (s: string): string => (s ? s[0].toUpperCase() + s.slice(1) : s)

/** The restored screen names the data as restored only when the updater proved it never moved. */
export const restoredDataProven = (facts: { data_unchanged?: boolean } | null | undefined): boolean => facts?.data_unchanged === true

/** "today at 01.09" or "on 30 Dec 2026 at 01.09" in the dashboard's WIB clock. */
export function whenText(iso: string | null | undefined, t: (k: string, o?: Record<string, unknown>) => string): string {
  const ts = iso ? Date.parse(iso) : NaN
  if (!Number.isFinite(ts)) return ''
  return dayKey(ts) === dayKey(Date.now())
    ? t('instance.updates.g.common.today', { time: fmtTime(ts) })
    : t('instance.updates.g.common.onDate', { date: fmtDate(ts), time: fmtTime(ts) })
}

/** From a version older than 0.5.0 the older updater steps run (contract 3). */
export function isLegacy(from: string): boolean {
  const m = /^(\d+)\.(\d+)/.exec(from || '')
  return !!m && Number(m[1]) === 0 && Number(m[2]) < 5
}

const wait = (ms: number, signal?: AbortSignal) => new Promise<void>((resolve, reject) => {
  if (signal?.aborted) { reject(signal.reason ?? new DOMException('aborted', 'AbortError')); return }
  const t = setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve() }, ms)
  const onAbort = () => { clearTimeout(t); reject(signal?.reason ?? new DOMException('aborted', 'AbortError')) }
  signal?.addEventListener('abort', onAbort, { once: true })
})

/** Runs one manual backup and reads the outcome from the backup list (the POST may answer 202). */
export async function runBackupAndWait(base: string, signal?: AbortSignal): Promise<'ok' | 'fail'> {
  signal?.throwIfAborted()
  const before = await fetchInstanceBackups(base, { credentials: 'include', signal })
  const known = new Set(before.runs.map((r) => r.id))
  const res = await runInstanceBackup(base, 'include', signal)
  if (res.run) return res.run.status === 'succeeded' ? 'ok' : 'fail'
  for (let i = 0; i < 150; i++) {
    await wait(2000, signal)
    const list = await fetchInstanceBackups(base, { credentials: 'include', signal })
    const out = backupOutcome(list, known)
    if (out.state === 'succeeded') return 'ok'
    if (out.state === 'failed') return 'fail'
  }
  return 'fail'
}

/** Copies text; false when the browser refuses (clipboard needs a secure origin). */
export async function copyText(s: string): Promise<boolean> {
  try {
    if (!navigator.clipboard) return false
    await navigator.clipboard.writeText(s)
    return true
  } catch {
    return false
  }
}

/** KONTRAK 1.9: the provider contact as one line, or '' when the License Server sent none (generic text stays). */
export function contactText(sup: { name?: string; phone?: string } | null | undefined, t: (k: string, o?: Record<string, unknown>) => string): string {
  const parts = sup ? [sup.name, sup.phone].map((x) => (x || '').trim()).filter(Boolean) : []
  return parts.length === 2 ? t('instance.updates.g.common.contact', { name: parts[0], phone: parts[1] })
    : parts.length === 1 ? t('instance.updates.g.common.contactOne', { v: parts[0] }) : ''
}

/** Provider contact and installation number wherever the screen asks the admin to get help. */
export function HelpContact({ support, installCode, copy, className }: {
  support?: { name?: string; phone?: string } | null
  installCode?: string
  copy?: boolean
  className?: string
}) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const [msg, setMsg] = useState('')
  const contact = contactText(support, t)
  const code = installCode || k('common.noCode')
  const doCopy = async () => {
    const ok = await copyText(installCode || '')
    setMsg(ok ? k('common.copied') : k('common.copyFailed', { code }))
  }
  return (
    <div className={cx('rounded-ctl bg-sunken p-3 text-[14px]', className)}>
      {contact && <p className="font-semibold">{contact}</p>}
      <p className={contact ? 'mt-0.5 text-ink-2' : 'text-ink-2'}>{k('common.installCode', { code })}</p>
      {copy && (
        <div className="mt-2">
          <Button type="button" size="sm" onClick={() => void doCopy()}>{k('common.copyCode')}</Button>
        </div>
      )}
      {msg && <p role="status" className="mt-2 text-[13px] text-ink-2">{msg}</p>}
    </div>
  )
}

export { Button, Card, cx }
