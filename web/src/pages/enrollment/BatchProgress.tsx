import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Card } from '../../components/ui'
import { fetchEnrollmentBatchProgress, type ApiEnrollmentBatchProgress } from '../../lib/api'
import { fmtDateTime } from '../../lib/format'

export function BatchProgress({ base, id, close }: { base: string; id: string; close: () => void }) {
  const { t } = useTranslation()
  const [cursor, setCursor] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [result, setResult] = useState<ApiEnrollmentBatchProgress | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    let live = true
    setResult(null)
    setFailed(false)
    fetchEnrollmentBatchProgress(base, id, cursor, controller.signal)
      .then(data => { if (live) setResult(data) })
      .catch(() => { if (live) setFailed(true) })
      .finally(() => clearTimeout(timer))
    return () => { live = false; clearTimeout(timer); controller.abort() }
  }, [base, id, cursor, refresh])

  return <Card className="space-y-3 p-5" aria-label={t('enrollLive.batchProgress')}>
    <div className="flex flex-wrap items-center gap-2">
      <h3 className="mr-auto font-semibold">{t('enrollLive.batchProgress')}</h3>
      <Button size="sm" onClick={() => { setCursor(''); setRefresh(v => v + 1) }}>{t('live.reload')}</Button>
      <Button size="sm" onClick={close}>{t('common.close')}</Button>
    </div>
    {failed ? <p role="alert">{t('enrollLive.batchFailed')}</p> : !result ? <p role="status">{t('enrollLive.batchLoading')}</p> : <>
      <p>{t('enroll.status.' + result.token.status, { defaultValue: result.token.status })} · {t('enrollLive.maxUses')}: {result.token.uses_count} / {result.token.max_uses ?? '—'}</p>
      <p>{t('enrollLive.batchActive', { count: result.active_device_count })}</p>
      <ul className="max-h-64 overflow-auto divide-y divide-line">
        {result.devices.map(device => <li key={device.id} className="flex flex-wrap justify-between gap-2 py-2 font-mono text-xs">
          <span>{device.serial_number || device.id}</span>
          <span>{device.last_seen_at ? fmtDateTime(Date.parse(device.last_seen_at)) : '—'}</span>
        </li>)}
      </ul>
      <Button size="sm" disabled={!result.next_page_token} onClick={() => setCursor(result.next_page_token)}>{t('live.next')}</Button>
    </>}
  </Card>
}
