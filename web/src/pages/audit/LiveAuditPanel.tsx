import { useCallback, useEffect, useState } from 'react'
import { RefreshCw, ScrollText } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { fetchAuditEvents, shortId, type ApiAuditEvent } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { fmtDateTime } from '../../lib/format'

type State =
  | { k: 'loading' }
  | { k: 'error'; message: string }
  | { k: 'ready'; events: ApiAuditEvent[]; next: string; loadingMore: boolean }

/**
 * The real /v1/audit-events feed: newest first, append-only, read-only. Rows are only
 * created by the mutations they describe, so there is nothing to act on here.
 */
export function LiveAuditPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const [state, setState] = useState<State>({ k: 'loading' })

  const load = useCallback(async () => {
    setState({ k: 'loading' })
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    try {
      const page = await fetchAuditEvents(base, { signal: controller.signal })
      setState({ k: 'ready', events: page.events, next: page.next_page_token, loadingMore: false })
    } catch (e) {
      setState({ k: 'error', message: formatUserError(e, t, 'audit.liveError') })
    } finally {
      clearTimeout(timer)
    }
  }, [base, t])

  useEffect(() => { void load() }, [load])

  const more = async () => {
    if (state.k !== 'ready' || !state.next) return
    const { events, next } = state
    setState({ k: 'ready', events, next, loadingMore: true })
    try {
      const page = await fetchAuditEvents(base, { pageToken: next })
      setState({ k: 'ready', events: [...events, ...page.events], next: page.next_page_token, loadingMore: false })
    } catch {
      setState({ k: 'ready', events, next, loadingMore: false })
    }
  }

  return (
    <Card className="mx-6 mb-4 overflow-hidden">
      <div className="flex flex-wrap items-center gap-2 border-b border-line bg-sunken px-5 py-2.5">
        <ScrollText className="size-4 text-ink-3" aria-hidden />
        <MechLabel>{t('audit.title')}</MechLabel>
        <Badge tone="ok">{t('audit.liveAppendOnly')}</Badge>
        <span className="font-mono text-[12px] text-ink-3">{base}</span>
        <div className="ml-auto">
          <Button size="sm" onClick={() => void load()} aria-label={t('live.reload')}><RefreshCw className="size-3.5" /></Button>
        </div>
      </div>

      {state.k === 'loading' && <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2, 3].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}</div>}
      {state.k === 'error' && (
        <div className="p-5 text-[13px] text-danger" role="alert">{t('audit.liveError')} <span className="font-mono">{state.message}</span></div>
      )}
      {state.k === 'ready' && state.events.length === 0 && (
        <div className="p-10 text-center text-[13px] text-ink-3">{t('audit.liveEmpty')}</div>
      )}
      {state.k === 'ready' && state.events.length > 0 && (
        <div className="divide-y divide-line">
          {state.events.map((e) => (
            <div key={e.id} className="flex flex-wrap items-start gap-3 px-5 py-3">
              <time className="w-[132px] shrink-0 font-mono text-[12px] text-ink-3" dateTime={e.occurred_at}>{fmtDateTime(Date.parse(e.occurred_at))}</time>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono text-[13px] font-semibold">{e.action}</span>
                  <Badge tone="neutral">{e.actor_type}</Badge>
                  <span className="text-[12px] text-ink-2">{e.actor_identifier}</span>
                  {e.device_id && <span className="font-mono text-[12px] text-ink-3" title={e.device_id}>{shortId(e.device_id)}</span>}
                </div>
                {e.action === 'enrollment.refused' ? (
                  <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-ink-2" data-testid="audit-enrollment-refused">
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
                    {Boolean(e.details.token_id) && (
                      <span className="font-mono text-[11px] text-ink-3">
                        {t('audit.enrollmentRefused.tokenLabel')}: {shortId(String(e.details.token_id))}
                      </span>
                    )}
                    {Boolean(e.details.serial_hint) && (
                      <span className="font-mono text-[11px] text-ink-3">
                        {t('audit.enrollmentRefused.serialLabel')}: {String(e.details.serial_hint)}
                      </span>
                    )}
                  </div>
                ) : Object.keys(e.details).length > 0 && (
                  <div className="mt-1 flex flex-wrap gap-1.5">
                    {Object.entries(e.details).map(([k, v]) => (
                      <span key={k} className="rounded-ctl bg-sunken px-1.5 py-0.5 font-mono text-[11px] text-ink-2">{k}={String(v)}</span>
                    ))}
                  </div>
                )}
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
