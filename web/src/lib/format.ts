import i18n from '../i18n'

export const locale = () => (i18n.language === 'id' ? 'id-ID' : 'en-US')

export const fmtNum = (n: number) => n.toLocaleString(locale())

export function fmtAgo(ts: number, now = Date.now()) {
  const s = Math.round((ts - now) / 1000)
  if (Math.abs(s) < 60) return i18n.t('time.now')
  const rtf = new Intl.RelativeTimeFormat(locale(), { numeric: 'auto', style: 'short' })
  const m = Math.round(s / 60)
  if (Math.abs(m) < 60) return rtf.format(m, 'minute')
  const h = Math.round(m / 60)
  if (Math.abs(h) < 24) return rtf.format(h, 'hour')
  return rtf.format(Math.round(h / 24), 'day')
}

const tz = { timeZone: 'Asia/Jakarta' } as const
export const fmtTime = (ts: number, withSeconds = false) =>
  new Intl.DateTimeFormat('en-GB', { ...tz, hour: '2-digit', minute: '2-digit', ...(withSeconds ? { second: '2-digit' } : {}), hour12: false }).format(ts)
export const fmtDate = (ts: number) =>
  new Intl.DateTimeFormat(locale(), { ...tz, day: 'numeric', month: 'short', year: 'numeric' }).format(ts)
export const fmtDay = (ts: number) =>
  new Intl.DateTimeFormat(locale(), { ...tz, weekday: 'short', day: 'numeric', month: 'short' }).format(ts)
export const fmtDateTime = (ts: number) => fmtDate(ts) + ' · ' + fmtTime(ts) + ' WIB'

/** The server sends platform ids in lower case. */
/** Seconds for a CSV cell: one decimal; unknown stays empty. */
export const csvSeconds = (v: number | null | undefined) => (v == null ? '' : Math.round(v * 10) / 10)

export const platformLabel = (p: string) => (p === 'android' ? 'Android' : p === 'windows' ? 'Windows' : p)
