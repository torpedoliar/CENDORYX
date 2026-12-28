import { useCallback, useEffect, useState } from 'react'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { BellRing, Check, RefreshCw, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, IconTile, tabCls, tabListCls } from '../../components/ui'
import { acknowledgeAlert, ApiError, fetchAlertsPage, shortId, type ApiAlert } from '../../lib/api'
import { formatAlertSummary, formatAlertType, formatUserError } from '../../lib/errors'
import { fmtAgo, fmtDateTime, fmtNum } from '../../lib/format'
import { useToast } from '../../app/toast'
import { EmptyState } from '../../components/EmptyState'
import { useSession } from '../../app/AuthSession'
import { ALERTS_ACK_ROLES } from '../../lib/roles'
import { useTaxonomy } from '../../app/Taxonomy'
import { spotlight } from '../../lib/spot'

type State =
  | { k: 'loading' }
  | { k: 'error'; message: string }
  | { k: 'ready'; alerts: ApiAlert[]; next: string }

const STATUSES = ['open', 'acknowledged', 'resolved'] as const

const severityTone = (severity: ApiAlert['severity']): 'danger' | 'warning' | 'info' =>
  severity === 'critical' ? 'danger' : severity === 'warning' ? 'warning' : 'info'

/**
 * The real /v1/alerts feed. Acknowledging is the one write: it posts to the server and
 * re-reads the list. There is no snooze or reopen on the server, so those mock-only
 * actions do not appear here.
 */
export function LiveAlertsPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { type, site } = useSearch({ from: '/alerts' })
  const navigate = useNavigate()
  const { siteName } = useTaxonomy()
  const [status, setStatus] = useState<string>('all')
  const [state, setState] = useState<State>({ k: 'loading' })
  const [busy, setBusy] = useState<string | null>(null)
  // Counted over every status, so picking a tab never changes the summary.
  const [all, setAll] = useState<ApiAlert[]>([])
  const { mode, admin } = useSession()
  const canAck = mode !== 'api' || (admin != null && ALERTS_ACK_ROLES.has(admin.role))

  // Filtered here too, so a server that ignores the parameters cannot show other kinds.
  const match = useCallback((list: ApiAlert[]) => list.filter((a) => (!type || a.type === type) && (!site || !a.site_id || a.site_id === site)), [type, site])

  const load = useCallback(async (wantStatus: string) => {
    setState({ k: 'loading' })
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    try {
      const [everything, filtered] = await Promise.all([
        fetchAlertsPage(base, { type, siteId: site, signal: controller.signal }),
        wantStatus === 'all' ? null : fetchAlertsPage(base, { status: wantStatus, type, siteId: site, signal: controller.signal }),
      ])
      const shown = filtered ?? everything
      setAll(match(everything.alerts))
      setState({ k: 'ready', alerts: match(shown.alerts), next: shown.next_page_token })
    } catch (e) {
      const message = formatUserError(e, t, 'alerts.liveError')
      setState({ k: 'error', message })
    } finally {
      clearTimeout(timer)
    }
  }, [base, t, type, site, match])

  useEffect(() => { void load(status) }, [load, status])

  // A bell link can stand for more phones than one page holds.
  const loadMore = async (token: string) => {
    setBusy('more')
    try {
      const page = await fetchAlertsPage(base, { status: status === 'all' ? undefined : status, type, siteId: site, pageToken: token })
      if (status === 'all') setAll((list) => [...list, ...match(page.alerts)])
      setState((s) => (s.k === 'ready' ? { k: 'ready', alerts: [...s.alerts, ...match(page.alerts)], next: page.next_page_token } : s))
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'alerts.liveError') })
    } finally {
      setBusy(null)
    }
  }

  const acknowledge = async (id: string) => {
    setBusy(id)
    try {
      await acknowledgeAlert(base, id)
      toast({ tone: 'ok', title: t('alerts.acked') })
      await load(status)
    } catch (e) {
      const message = e instanceof ApiError && e.status === 409 ? t('alerts.alreadyResolved') : formatUserError(e, t, 'alerts.ackError')
      toast({ tone: 'info', title: message })
      if (e instanceof ApiError && e.status === 409) await load(status)
    } finally {
      setBusy(null)
    }
  }

  const alerts = state.k === 'ready' ? state.alerts : []
  const openCount = all.filter((a) => a.status === 'open').length

  return (
    <Card className="mx-4 mb-4 overflow-hidden sm:mx-6">
      <div className="card-head">
        <IconTile size="sm" tone="warn"><BellRing className="size-4" /></IconTile>
        <h2>{t('alerts.queue')}</h2>
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          <div className={tabListCls}>
          {STATUSES.map((s) => {
            const on = status === s
            return (
              <button key={s} onClick={() => setStatus(on ? 'all' : s)} aria-pressed={on}
                className={tabCls(on)}>
                {t('alerts.status.' + s)}
              </button>
            )
          })}
          </div>
          <Button size="sm" onClick={() => void load(status)} aria-label={t('live.reload')}><RefreshCw className="size-3.5" /></Button>
        </div>
      </div>

      {(type || site) && (
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-2.5 text-[13px]" data-testid="alerts-filter">
          <span className="font-semibold">
            {[type ? formatAlertType(type, t) : null, site ? (all.find((a) => a.site_name)?.site_name ?? siteName(site)) : null].filter(Boolean).join(' · ')}
          </span>
          <Button size="sm" variant="ghost" onClick={() => void navigate({ to: '/alerts', search: {} })}><X className="size-3.5" />{t('alerts.clear')}</Button>
        </div>
      )}

      <div className="grid gap-3 p-5 sm:grid-cols-3">
        {STATUSES.map((s) => (
          <div key={s} className="flex items-center gap-3 rounded-card border border-line bg-surface p-4">
            <IconTile tone={s === 'open' ? 'danger' : s === 'acknowledged' ? 'info' : 'neutral'}><Led tone={s === 'open' ? 'danger' : s === 'acknowledged' ? 'info' : 'offline'} size={10} label={t('alerts.status.' + s)} /></IconTile>
            <div>
              <span className="label-mech block">{t('alerts.status.' + s)}</span>
              <span className="font-display text-[28px] leading-none font-semibold tnum">{fmtNum(all.filter((a) => a.status === s).length)}</span>
            </div>
          </div>
        ))}
      </div>

      {state.k === 'loading' && <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-10 animate-pulse rounded-ctl bg-sunken" />)}</div>}
      {state.k === 'error' && (
        <div className="flex items-start gap-2 p-5 text-[13px] text-danger" role="alert">
          <BellRing className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>{state.message}</span>
        </div>
      )}
      {state.k === 'ready' && alerts.length === 0 && (
        (status === 'all' && !type && !site
        ? <EmptyState kind="alerts" to="/devices" />
        : <div className="p-10 text-center text-[13px] text-ink-3">{t('alerts.liveEmpty')}</div>)
      )}
      {state.k === 'ready' && alerts.length > 0 && (
        <div className="divide-y divide-line" data-spot="alerts">
          {alerts.map((a) => (
            <div key={a.id} className="flex flex-wrap items-center gap-3 px-5 py-3.5">
              <Led tone={severityTone(a.severity)} size={9} label={t('severity.' + a.severity, { defaultValue: a.severity })} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[12px] font-semibold tracking-[0.04em] text-ink-2 uppercase">{t('severity.' + a.severity, { defaultValue: a.severity })}</span>
                  <span className="text-[14px] font-semibold">{formatAlertType(a.type, t)}</span>
                  <Badge tone={a.status === 'open' ? 'warn' : a.status === 'acknowledged' ? 'ok' : 'neutral'}>{t('alerts.status.' + a.status)}</Badge>
                </div>
                {a.summary && <div className="mt-0.5 text-[13px] text-ink-2">{formatAlertSummary(a, t)}</div>}
                <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-ink-3">
                  {a.device_id && (
                    <Link to="/devices/$deviceId" params={{ deviceId: a.device_id }} onClick={() => spotlight(['device'])} className="font-semibold text-ink-2 hover:underline">
                      {a.device_name && a.device_name !== a.device_id ? a.device_name : shortId(a.device_id)}
                    </Link>
                  )}
                  {(a.site_name || a.site_id) && <span>{a.site_name || siteName(a.site_id!)}</span>}
                  <time dateTime={a.raised_at} title={fmtDateTime(Date.parse(a.raised_at))}>{fmtAgo(Date.parse(a.raised_at))}</time>
                </div>
              </div>
              {a.status === 'open' && canAck && (
                <Button size="sm" disabled={busy === a.id} onClick={() => void acknowledge(a.id)}>
                  <Check className="size-3.5" />{busy === a.id ? t('alerts.acknowledging') : t('alerts.acknowledge')}
                </Button>
              )}
            </div>
          ))}
        </div>
      )}
      {state.k === 'ready' && state.next && (
        <div className="flex justify-center border-t border-line px-5 py-3">
          <Button size="sm" disabled={busy === 'more'} onClick={() => void loadMore(state.next)}>{t('alerts.loadMore')}</Button>
        </div>
      )}
      {state.k === 'ready' && <div className="border-t border-line px-5 py-2.5 text-[12px] text-ink-3"><span className="tnum">{t('alerts.openCount', { n: fmtNum(openCount) })}</span></div>}
    </Card>
  )
}
