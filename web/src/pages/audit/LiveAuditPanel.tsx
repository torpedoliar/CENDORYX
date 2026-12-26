import { useCallback, useEffect, useState } from 'react'
import { RefreshCw, ScrollText } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { fetchAdmins, fetchAuditEvents, shortId, type ApiAuditEvent, type ApiAuditFilter } from '../../lib/api'
import { formatAlertType, formatUserError } from '../../lib/errors'
import { locale } from '../../lib/format'
import { useSession } from '../../app/AuthSession'
import { EmptyState } from '../../components/EmptyState'
import { PhoneSelect } from '../../components/PhoneSelect'
import { auditSentence } from './auditSentence'

type State =
  | { k: 'loading' }
  | { k: 'error'; message: string }
  | { k: 'ready'; events: ApiAuditEvent[]; next: string; loadingMore: boolean }

const field = 'h-9 rounded-ctl border border-line-strong bg-surface px-2 text-[13px] text-ink outline-none focus:border-ink'

// The viewer's own time zone, the same one the date filter counts days in.
const when = (iso: string) => new Intl.DateTimeFormat(locale(), {
  day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', timeZoneName: 'short',
}).format(Date.parse(iso))

/** Midnight that starts the given yyyy-mm-dd here, plus whole days. */
const dayStart = (day: string, plus = 0) => {
  const d = new Date(day + 'T00:00:00')
  d.setDate(d.getDate() + plus)
  return d.toISOString()
}

/**
 * The real /v1/audit-events feed: newest first, append-only, read-only. Rows are only
 * created by the mutations they describe, so there is nothing to act on here.
 */
export function LiveAuditPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const { admin } = useSession()
  const [state, setState] = useState<State>({ k: 'loading' })
  const [actor, setActor] = useState('')
  const [target, setTarget] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [reload, setReload] = useState(0)
  // Clearing the filters also empties the phone picker's search box.
  const [cleared, setCleared] = useState(0)
  // Who can be picked: every admin (owner only may list them) and whoever shows up in the trail.
  const [people, setPeople] = useState<Record<string, string>>({})
  const filtered = Boolean(actor || target || from || to)

  const query = useCallback((): ApiAuditFilter => ({
    actor: actor || undefined,
    target: target || undefined,
    from: from ? dayStart(from) : undefined,
    to: to ? dayStart(to, 1) : undefined,
  }), [actor, target, from, to])

  const remember = useCallback((events: ApiAuditEvent[]) => setPeople((known) => {
    const next = { ...known }
    for (const e of events) if (e.actor_type === 'admin') next[e.actor_identifier] = e.actor_name ?? next[e.actor_identifier] ?? e.actor_identifier
    return next
  }), [])

  useEffect(() => {
    if (admin?.role !== 'owner') return
    const controller = new AbortController()
    fetchAdmins(base, controller.signal).then(
      (admins) => setPeople((known) => ({ ...known, ...Object.fromEntries(admins.map((a) => [a.email, a.display_name || a.email])) })),
      () => { /* The people already seen in the trail stay pickable. */ },
    )
    return () => controller.abort()
  }, [base, admin?.role])

  useEffect(() => {
    let stale = false
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setState({ k: 'loading' })
    fetchAuditEvents(base, { ...query(), signal: controller.signal }).then(
      (page) => {
        if (stale) return
        remember(page.events)
        setState({ k: 'ready', events: page.events, next: page.next_page_token, loadingMore: false })
      },
      (e: unknown) => { if (!stale) setState({ k: 'error', message: formatUserError(e, t, 'audit.liveError') }) },
    ).finally(() => clearTimeout(timer))
    return () => { stale = true; clearTimeout(timer); controller.abort() }
  }, [base, query, reload, remember, t])

  const more = async () => {
    if (state.k !== 'ready' || !state.next) return
    const current = state
    setState({ ...current, loadingMore: true })
    try {
      const page = await fetchAuditEvents(base, { ...query(), pageToken: current.next })
      remember(page.events)
      // A filter changed while this page was on its way: it belongs to the old list.
      setState((now) => now.k === 'ready' && now.events === current.events
        ? { k: 'ready', events: [...current.events, ...page.events], next: page.next_page_token, loadingMore: false }
        : now)
    } catch {
      setState((now) => now.k === 'ready' && now.events === current.events ? current : now)
    }
  }

  return (
    <Card className="mx-4 mb-4 overflow-hidden sm:mx-6">
      <div className="flex flex-wrap items-center gap-2 border-b border-line bg-sunken px-4 py-2.5 sm:px-5">
        <ScrollText className="size-4 text-ink-3" aria-hidden />
        <MechLabel>{t('audit.title')}</MechLabel>
        <Badge tone="neutral">{t('audit.liveAppendOnly')}</Badge>
        <div className="ml-auto">
          <Button size="sm" onClick={() => setReload((n) => n + 1)} aria-label={t('live.reload')}><RefreshCw className="size-3.5" /></Button>
        </div>
      </div>

      <div className="flex flex-wrap items-start gap-3 border-b border-line px-4 py-3 text-[12px] text-ink-3 sm:px-5">
        <label className="grid gap-1">
          {t('audit.filter.person')}
          <select value={actor} onChange={(e) => setActor(e.target.value)} className={field}>
            <option value="">{t('audit.filter.everyone')}</option>
            {Object.entries(people).sort((a, b) => a[1].localeCompare(b[1])).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
          </select>
        </label>
        <div className="w-64">
          {t('audit.filter.phone')}
          <PhoneSelect key={cleared} base={base} value={target} onChange={setTarget} label={t('audit.filter.phone')} />
        </div>
        <label className="grid gap-1">
          {t('audit.filter.from')}
          <input type="date" value={from} max={to || undefined} onChange={(e) => setFrom(e.target.value)} className={field} />
        </label>
        <label className="grid gap-1">
          {t('audit.filter.to')}
          <input type="date" value={to} min={from || undefined} onChange={(e) => setTo(e.target.value)} className={field} />
        </label>
        {filtered && <Button size="sm" className="self-end" onClick={() => { setActor(''); setTarget(''); setFrom(''); setTo(''); setCleared((n) => n + 1) }}>{t('audit.filter.clear')}</Button>}
      </div>

      {state.k === 'loading' && <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2, 3].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}</div>}
      {state.k === 'error' && (
        <div className="p-5 text-[13px] text-danger" role="alert">{state.message}</div>
      )}
      {state.k === 'ready' && state.events.length === 0 && (
        filtered
          ? <div className="p-10 text-center text-[13px] text-ink-3">{t('audit.filter.nothing')}</div>
          : <EmptyState kind="audit" to="/devices" />
      )}
      {state.k === 'ready' && state.events.length > 0 && (
        <div className="divide-y divide-line">
          {state.events.map((e) => (
            <div key={e.id} data-testid="audit-row" className="flex flex-wrap items-start gap-3 px-5 py-3">
              <time className="w-[180px] shrink-0 font-mono text-[12px] text-ink-3" dateTime={e.occurred_at}>{when(e.occurred_at)}</time>
              <div className="min-w-0 flex-1">
                {e.action === 'enrollment.refused' ? (
                  <div className="flex flex-wrap items-center gap-2 text-[13px] text-ink-2" data-testid="audit-enrollment-refused">
                    <span className="font-medium text-ink">
                      {t('audit.enrollmentRefused.title')}:{' '}
                      {t('enrollLive.rejectionReasons.' + String(e.details.reason_code ?? ''), {
                        defaultValue: String(e.details.reason_code ?? ''),
                      })}
                    </span>
                    {Boolean(e.details.category) && (
                      <Badge tone="warn">
                        {t('enrollLive.rejectionCategories.' + String(e.details.category), {
                          defaultValue: String(e.details.category),
                        })}
                      </Badge>
                    )}
                    {Boolean(e.details.serial_hint) && (
                      <span className="font-mono text-[11px] text-ink-3">
                        {t('audit.enrollmentRefused.serialLabel')}: {String(e.details.serial_hint)}
                      </span>
                    )}
                  </div>
                ) : (
                  <p className="text-[14px] break-words text-ink">{auditSentence(e, t, formatAlertType)}</p>
                )}
                <details className="mt-1 text-[12px] text-ink-3">
                  <summary className="w-fit cursor-pointer">{t('audit.details')}</summary>
                  <div className="mt-1 flex flex-wrap gap-1.5 font-mono text-[11px] text-ink-2">
                    {[
                      e.action,
                      `${e.actor_type} ${e.actor_identifier}`,
                      ...(e.device_id ? [`device ${shortId(e.device_id)}`] : []),
                      ...Object.entries(e.details).map(([k, v]) => `${k}=${String(v)}`),
                    ].map((line) => <span key={line} className="rounded-ctl bg-sunken px-1.5 py-0.5 break-all">{line}</span>)}
                  </div>
                </details>
              </div>
            </div>
          ))}
        </div>
      )}
      {state.k === 'ready' && state.next && (
        <div className="border-t border-line px-5 py-2.5">
          <Button size="sm" disabled={state.loadingMore} onClick={() => void more()}>{t('audit.loadMore')}</Button>
        </div>
      )}
    </Card>
  )
}
