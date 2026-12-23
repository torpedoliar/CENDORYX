import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card } from '../../components/ui'
import { fetchEnrollmentBatchProgress, type ApiEnrollmentBatchProgress } from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'

export function BatchProgress({ base, id, close }: { base: string; id: string; close: () => void }) {
  const { t } = useTranslation()
  const [cursor, setCursor] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [result, setResult] = useState<ApiEnrollmentBatchProgress | null>(null)
  const [failed, setFailed] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    let live = true
    setResult(null)
    setFailed('')
    fetchEnrollmentBatchProgress(base, id, cursor, controller.signal)
      .then(data => { if (live) setResult(data) })
      .catch((e: unknown) => { if (live) setFailed(formatUserError(e, t, 'enrollLive.batchFailed')) })
      .finally(() => clearTimeout(timer))
    return () => { live = false; clearTimeout(timer); controller.abort() }
  }, [base, id, cursor, refresh, t])

  return <Card className="space-y-3 p-5" aria-label={t('enrollLive.batchProgress')}>
    <div className="flex flex-wrap items-center gap-2">
      <h3 className="mr-auto font-semibold">{t('enrollLive.batchProgress')}</h3>
      <Button size="sm" onClick={() => { setCursor(''); setRefresh(v => v + 1) }}>{t('live.reload')}</Button>
      <Button size="sm" onClick={close}>{t('common.close')}</Button>
    </div>
    {failed ? <p role="alert">{failed}</p> : !result ? <p role="status">{t('enrollLive.batchLoading')}</p> : <>
      <p>{t('enroll.status.' + result.token.status, { defaultValue: result.token.status })} · {t('enrollLive.maxUses')}: {result.token.uses_count} / {result.token.max_uses ?? '—'}</p>
      <p>{t('enrollLive.batchActive', { count: result.active_device_count })}</p>
      <ul className="max-h-64 overflow-auto divide-y divide-line">
        {result.devices.map(device => <li key={device.id} className="flex flex-wrap justify-between gap-2 py-2 font-mono text-xs">
          <span>{device.serial_number || device.id}</span>
          <span>{device.last_seen_at ? fmtDateTime(Date.parse(device.last_seen_at)) : '—'}</span>
        </li>)}
      </ul>
      <Button size="sm" disabled={!result.next_page_token} onClick={() => setCursor(result.next_page_token)}>{t('live.next')}</Button>
      <div className="space-y-2 border-t border-line pt-3" data-testid="batch-rejections">
        <h4 className="text-xs font-semibold uppercase tracking-wide text-ink-2">{t('enrollLive.batchRejectionsTitle')}</h4>
        {!result.rejections || result.rejections.length === 0 ? (
          <p className="text-xs text-ink-3">{t('enrollLive.batchRejectionsEmpty')}</p>
        ) : (
          <ul className="max-h-56 divide-y divide-line overflow-auto">
            {result.rejections.map((rej) => (
              <li key={rej.id} className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone="warn">{t('enrollLive.rejectionCategories.' + rej.category, { defaultValue: rej.category })}</Badge>
                  <span className="font-medium text-ink">{t('enrollLive.rejectionReasons.' + rej.reason_code, { defaultValue: rej.reason_code })}</span>
                  {rej.serial_number && <span className="font-mono text-ink-2">{rej.serial_number}</span>}
                  {(rej.attempt_count ?? 1) > 1 && <span className="font-mono text-ink-3">({rej.attempt_count}×)</span>}
                </div>
                <time className="font-mono text-ink-3" dateTime={rej.last_seen_at ?? rej.occurred_at}>{fmtDateTime(Date.parse(rej.last_seen_at ?? rej.occurred_at))}</time>
              </li>
            ))}
          </ul>
        )}
      </div>
    </>}
  </Card>
}
