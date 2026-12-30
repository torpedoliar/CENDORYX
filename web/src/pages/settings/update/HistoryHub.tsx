import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { History, RefreshCw } from 'lucide-react'
import { Button, Card, CardHead, StatusBadge, contactText } from './shared'
import { useConfirmDialog } from '../../../components/ConfirmDialog'
import { rollbackInstanceUpdate, type ApiInstanceUpdatesResponse, type ApiUpdateRun } from '../../../lib/api'
import { fmtDateTime } from '../../../lib/format'
import { updateAdvice, updateKind } from '../../../lib/updateAdvice'
import type { Tone } from '../../../components/ui'

const KIND_TONE: Record<string, Tone> = { ok: 'ok', not_started: 'warn', restored: 'warn', check: 'warn', help: 'danger' }

/** The run history below the guided flow; every row is judged by updateAdvice (K1). */
export function HistoryHub({ base, data, onRedone, onReload }: {
  base: string
  data: ApiInstanceUpdatesResponse
  onRedone: (version: string) => void
  onReload: () => void
}) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const { ask, dialog } = useConfirmDialog()
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const history = data.history || []
  const upd = data.updater
  const canRollback = Boolean(upd?.reachable && upd.rollback_available && upd.rollback_to_version)
  const rollback = async () => {
    const v = (upd.rollback_to_version || '').replace(/^v/, '')
    if (!v || busy) return
    const ok = await ask(k('history.rollbackConfirm', { version: v }), { danger: true, title: k('history.rollbackTo', { version: v }), confirmLabel: k('history.rollbackTo', { version: v }) })
    if (!ok) return
    setBusy(true); setErr('')
    try {
      await rollbackInstanceUpdate(base, 'include')
      onReload()
    } catch {
      setErr(k('history.rollbackFailed'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card>
      {dialog}
      <CardHead
        icon={History} tone="neutral" title={k('history.title')}
        extra={canRollback ? (
          <Button type="button" variant="secondary" size="sm" disabled={busy} onClick={() => void rollback()}>
            <RefreshCw className="size-4" aria-hidden />{k('history.rollbackTo', { version: (upd.rollback_to_version || '').replace(/^v/, '') })}
          </Button>
        ) : undefined}
      />
      {err && <p role="alert" className="mx-4 mt-3 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[14px] text-danger">{err}</p>}
      {history.length === 0
        ? <p className="p-4 text-[14px] text-ink-2 sm:p-5">{k('history.empty')}</p>
        : (
          <ul className="divide-y divide-line">
            {history.map((run: ApiUpdateRun, i: number) => {
              const kind = updateKind(run)
              const advice = updateAdvice(history, i)
              const backup = (run.backup_path || '').split(/[\\/]/).pop() || ''
              const adviceKey = advice === 'manual_recovery_required' ? 'advise_manual_recovery_required'
                : advice === 'manual_check_required' ? 'advise_manual_check_required'
                  : advice === 'restored' ? 'advise_restored'
                    : advice === 'rollback_cancelled' ? 'advise_rollback_cancelled'
                      : advice === 'superseded' ? (backup ? 'advise_supersededBackup' : 'advise_superseded') : ''
              const trig = ['manual', 'upload', 'scheduled', 'rollback'].includes(run.trigger) ? run.trigger : 'other'
              const stamp = run.finished_at || run.started_at
              const redo = kind !== 'ok' && data.offer && run.to_version === data.offer.version && run.to_version
              return (
                <li key={run.id} className="flex flex-wrap items-start gap-x-3 gap-y-1 px-4 py-3 text-[14px] sm:px-5" data-kind={kind}>
                  <div className="min-w-0 flex-1 basis-[260px]">
                    <p className="font-semibold">
                      {run.from_version || '?'} → {run.to_version || '?'}
                      <span className="ml-2 text-[13px] font-normal text-ink-3">{k('history.t_' + trig)}</span>
                    </p>
                    {adviceKey && <p className="mt-0.5 text-[13px] text-ink-2">{k('history.' + adviceKey, { backup })}</p>}
                    {advice === 'manual_recovery_required' && contactText(data.support, t) && <p className="mt-0.5 text-[13px] text-ink-2">{contactText(data.support, t)}</p>}
                    {redo && (
                      <button type="button" className="mt-1 text-[13px] font-semibold text-info hover:underline" onClick={() => onRedone(run.to_version)}>
                        {k('history.redo', { v: run.to_version })}
                      </button>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <time dateTime={stamp} className="text-[13px] whitespace-nowrap text-ink-3 tnum">{fmtDateTime(Date.parse(stamp))}</time>
                    <StatusBadge tone={KIND_TONE[kind] || 'neutral'}>{k('history.s_' + kind)}</StatusBadge>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
    </Card>
  )
}
